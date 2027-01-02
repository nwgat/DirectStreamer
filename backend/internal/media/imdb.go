package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	defaultIMDbBaseURL     = "https://v3.sg.media-imdb.com"
	defaultWikidataURL     = "https://query.wikidata.org/sparql"
	titleLookupUserAgent   = "DirectStreamer/1.0 (https://github.com/nwgat/DirectStreamer)"
	negativeCacheRetention = 10 * time.Minute
	maxPosterDownloadBytes = 15 << 20 // 15 MiB
)

var (
	validIMDbIDPattern  = regexp.MustCompile(`^tt\d{5,}$`)
	digitsIMDbIDPattern = regexp.MustCompile(`^\d{5,}$`)
	inlineIMDbIDPattern = regexp.MustCompile(`(?i)\b(tt\d{5,})\b`)
)

// IMDbInfo holds title metadata and poster URL retrieved from IMDb.
type IMDbInfo struct {
	IMDbID    string `json:"imdb_id"`
	Title     string `json:"title"`
	Year      int    `json:"year,omitempty"`
	PosterURL string `json:"poster_url,omitempty"`
}

// IMDbSearchResult represents a single title match from an IMDb search query.
type IMDbSearchResult struct {
	IMDbID    string `json:"imdb_id"`
	Title     string `json:"title"`
	Year      int    `json:"year,omitempty"`
	Type      string `json:"type,omitempty"`
	Cast      string `json:"cast,omitempty"`
	PosterURL string `json:"poster_url,omitempty"`
}

// NormalizeIMDbID normalizes an IMDb identifier from "tt0133093", "0133093",
// or an IMDb URL into lowercase "tt<digits>". Returns "" if invalid.
func NormalizeIMDbID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if validIMDbIDPattern.MatchString(lower) {
		return lower
	}
	if digitsIMDbIDPattern.MatchString(lower) {
		return "tt" + lower
	}
	if match := inlineIMDbIDPattern.FindStringSubmatch(s); len(match) >= 2 {
		return strings.ToLower(match[1])
	}
	return ""
}

// TitleResolver resolves IMDb IDs to English titles and posters via IMDb and Wikidata,
// persisting resolved titles to an optional on-disk JSON cache.
type TitleResolver struct {
	cachePath   string
	httpClient  *http.Client
	imdbBaseURL string
	wikidataURL string

	mu        sync.RWMutex
	cache     map[string]string
	yearCache map[string]int
	infoCache map[string]IMDbInfo
	failed    map[string]time.Time
}

// NewTitleResolver creates a TitleResolver backed by an optional JSON cache file.
func NewTitleResolver(cachePath string) *TitleResolver {
	r := &TitleResolver{
		cachePath: cachePath,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
		imdbBaseURL: defaultIMDbBaseURL,
		wikidataURL: defaultWikidataURL,
		cache:       make(map[string]string),
		yearCache:   make(map[string]int),
		infoCache:   make(map[string]IMDbInfo),
		failed:      make(map[string]time.Time),
	}
	r.loadCache()
	return r
}

// SetEndpoints overrides the IMDb and Wikidata endpoint URLs (useful for tests).
func (r *TitleResolver) SetEndpoints(imdbBaseURL, wikidataURL string) {
	r.imdbBaseURL = imdbBaseURL
	r.wikidataURL = wikidataURL
}

// Resolve returns the English title for imdbID, or "" if unavailable.
func (r *TitleResolver) Resolve(ctx context.Context, imdbID string) string {
	id := NormalizeIMDbID(imdbID)
	if id == "" {
		return ""
	}

	r.mu.RLock()
	if title, ok := r.cache[id]; ok && title != "" {
		r.mu.RUnlock()
		return title
	}
	if failedAt, ok := r.failed[id]; ok && time.Since(failedAt) < negativeCacheRetention {
		r.mu.RUnlock()
		return ""
	}
	r.mu.RUnlock()

	info, err := r.lookupIMDbInfo(ctx, id)
	title := info.Title
	if err != nil || title == "" {
		if err != nil {
			log.Printf("⚠️ IMDb lookup failed for %s: %v; trying Wikidata", id, err)
		}
		wikiTitle, wikiErr := r.lookupWikidata(ctx, id)
		if wikiErr != nil {
			log.Printf("⚠️ Wikidata lookup failed for %s: %v", id, wikiErr)
		}
		title = wikiTitle
		info.Title = strings.TrimSpace(title)
		info.IMDbID = id
	}

	title = strings.TrimSpace(title)
	if title == "" {
		r.mu.Lock()
		r.failed[id] = time.Now()
		r.mu.Unlock()
		return ""
	}

	r.recordResolved(id, info)
	log.Printf("🎬 Resolved IMDb %s -> %q", id, title)
	return title
}

// ResolveYear returns the release year for imdbID from cache or IMDb, or 0 if unavailable.
func (r *TitleResolver) ResolveYear(ctx context.Context, imdbID string) int {
	id := NormalizeIMDbID(imdbID)
	if id == "" {
		return 0
	}

	r.mu.RLock()
	if year, ok := r.yearCache[id]; ok && year > 0 {
		r.mu.RUnlock()
		return year
	}
	if info, ok := r.infoCache[id]; ok && info.Year > 0 {
		r.mu.RUnlock()
		return info.Year
	}
	if failedAt, ok := r.failed[id]; ok && time.Since(failedAt) < negativeCacheRetention {
		r.mu.RUnlock()
		return 0
	}
	r.mu.RUnlock()

	info, err := r.lookupIMDbInfo(ctx, id)
	if err != nil {
		log.Printf("⚠️ IMDb year lookup failed for %s: %v", id, err)
		return 0
	}
	if info.Year > 0 || info.Title != "" || info.PosterURL != "" {
		r.recordResolved(id, info)
	}
	return info.Year
}

// LookupInfo resolves an IMDb ID to its English title, release year, and poster URL.
func (r *TitleResolver) LookupInfo(ctx context.Context, rawIMDbID string) (IMDbInfo, error) {
	id := NormalizeIMDbID(rawIMDbID)
	if id == "" {
		return IMDbInfo{}, fmt.Errorf("invalid IMDb ID %q", rawIMDbID)
	}

	r.mu.RLock()
	cachedInfo, hasInfo := r.infoCache[id]
	cachedTitle := r.cache[id]
	r.mu.RUnlock()
	if hasInfo && cachedInfo.Title != "" && cachedInfo.PosterURL != "" {
		return cachedInfo, nil
	}

	info, err := r.lookupIMDbInfo(ctx, id)
	if err != nil || info.Title == "" {
		if err != nil {
			log.Printf("⚠️ IMDb lookup failed for %s: %v", id, err)
		}
		if cachedTitle != "" {
			info.IMDbID = id
			info.Title = cachedTitle
		} else {
			wikiTitle, wikiErr := r.lookupWikidata(ctx, id)
			if wikiErr != nil {
				log.Printf("⚠️ Wikidata lookup failed for %s: %v", id, wikiErr)
			}
			info.IMDbID = id
			info.Title = strings.TrimSpace(wikiTitle)
		}
	}

	if info.Title == "" && info.PosterURL == "" {
		if err != nil {
			return IMDbInfo{}, fmt.Errorf("could not resolve IMDb %s: %w", id, err)
		}
		return IMDbInfo{}, fmt.Errorf("no IMDb entry found for %s", id)
	}

	info.IMDbID = id
	r.recordResolved(id, info)
	return info, nil
}

// DownloadPoster fetches the poster image for the given IMDb ID.
func (r *TitleResolver) DownloadPoster(ctx context.Context, rawIMDbID string) ([]byte, string, IMDbInfo, error) {
	info, err := r.LookupInfo(ctx, rawIMDbID)
	if err != nil {
		return nil, "", IMDbInfo{}, err
	}
	if info.PosterURL == "" {
		return nil, "", info, fmt.Errorf("no poster available on IMDb for %s", info.IMDbID)
	}
	parsed, err := url.Parse(info.PosterURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, "", info, errors.New("invalid poster URL from IMDb")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, info.PosterURL, nil)
	if err != nil {
		return nil, "", info, err
	}
	req.Header.Set("User-Agent", titleLookupUserAgent)

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, "", info, fmt.Errorf("failed to download IMDb poster: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, "", info, fmt.Errorf("IMDb poster download returned HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPosterDownloadBytes+1))
	if err != nil {
		return nil, "", info, fmt.Errorf("failed to read IMDb poster: %w", err)
	}
	if len(data) == 0 {
		return nil, "", info, errors.New("downloaded IMDb poster is empty")
	}
	if len(data) > maxPosterDownloadBytes {
		return nil, "", info, errors.New("downloaded IMDb poster exceeds 15MB limit")
	}

	mimeType := DetectImageMIME(data, resp.Header.Get("Content-Type"))
	if mimeType == "" {
		return nil, "", info, errors.New("IMDb poster is not a supported image format")
	}
	return data, mimeType, info, nil
}

// Search queries IMDb for titles matching query and returns movie/series matches with posters.
func (r *TitleResolver) Search(ctx context.Context, query string) ([]IMDbSearchResult, error) {
	cleaned := strings.TrimSpace(strings.ReplaceAll(query, "/", " "))
	cleaned = strings.NewReplacer("\u2018", "'", "\u2019", "'", "\u02bc", "'").Replace(cleaned)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if cleaned == "" {
		return nil, errors.New("search query is empty")
	}

	if id := NormalizeIMDbID(cleaned); id != "" {
		cleaned = id
	}

	lower := strings.ToLower(cleaned)
	results, err := r.searchSuggestion(ctx, lower)
	if strings.Contains(lower, "'") && (err != nil || len(results) == 0) {
		noQuotes := strings.Join(strings.Fields(strings.ReplaceAll(lower, "'", "")), " ")
		if noQuotes != "" {
			if fallbackResults, fallbackErr := r.searchSuggestion(ctx, noQuotes); fallbackErr == nil && len(fallbackResults) > 0 {
				return fallbackResults, nil
			}
		}
	}
	return results, err
}

func (r *TitleResolver) searchSuggestion(ctx context.Context, lower string) ([]IMDbSearchResult, error) {
	bucket := "_"
	for i := 0; i < len(lower); i++ {
		c := lower[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			bucket = string(c)
			break
		}
	}

	escaped := strings.ReplaceAll(url.PathEscape(lower), "'", "%27")
	endpoint := fmt.Sprintf("%s/suggestion/%s/%s.json", strings.TrimRight(r.imdbBaseURL, "/"), bucket, escaped)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("User-Agent", titleLookupUserAgent)

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("IMDb search failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("IMDb search returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		D []struct {
			ID string `json:"id"`
			L  string `json:"l"`
			Y  int    `json:"y"`
			Q  string `json:"q"`
			S  string `json:"s"`
			I  *struct {
				ImageURL string `json:"imageUrl"`
			} `json:"i"`
		} `json:"d"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("invalid IMDb search response: %w", err)
	}

	results := make([]IMDbSearchResult, 0, len(payload.D))
	for _, entry := range payload.D {
		id := strings.ToLower(strings.TrimSpace(entry.ID))
		title := strings.TrimSpace(entry.L)
		if !validIMDbIDPattern.MatchString(id) || title == "" {
			continue
		}
		res := IMDbSearchResult{
			IMDbID: id,
			Title:  title,
			Year:   entry.Y,
			Type:   strings.TrimSpace(entry.Q),
			Cast:   strings.TrimSpace(entry.S),
		}
		if entry.I != nil {
			res.PosterURL = strings.TrimSpace(entry.I.ImageURL)
		}
		results = append(results, res)

		// Pre-warm in-memory infoCache so selecting a result downloads its poster without an extra lookup.
		r.mu.Lock()
		if _, exists := r.infoCache[id]; !exists {
			r.infoCache[id] = IMDbInfo{
				IMDbID:    id,
				Title:     res.Title,
				Year:      res.Year,
				PosterURL: res.PosterURL,
			}
		}
		r.mu.Unlock()
	}

	return results, nil
}

func (r *TitleResolver) recordResolved(id string, info IMDbInfo) {
	info.IMDbID = id
	info.Title = strings.TrimSpace(info.Title)
	info.PosterURL = strings.TrimSpace(info.PosterURL)

	r.mu.Lock()
	var snapshot map[string]string
	var yearSnapshot map[string]int
	if info.Title != "" {
		if r.cache[id] != info.Title {
			r.cache[id] = info.Title
			snapshot = make(map[string]string, len(r.cache))
			for k, v := range r.cache {
				snapshot[k] = v
			}
		}
		delete(r.failed, id)
	}
	if info.Year > 0 && r.yearCache[id] != info.Year {
		r.yearCache[id] = info.Year
		yearSnapshot = make(map[string]int, len(r.yearCache))
		for k, v := range r.yearCache {
			yearSnapshot[k] = v
		}
	}
	if info.Title != "" || info.PosterURL != "" || info.Year > 0 {
		r.infoCache[id] = info
	}
	r.mu.Unlock()

	if snapshot != nil {
		r.saveCache(snapshot)
	}
	if yearSnapshot != nil {
		r.saveYearCache(yearSnapshot)
	}
}

func (r *TitleResolver) lookupIMDbInfo(ctx context.Context, imdbID string) (IMDbInfo, error) {
	endpoint := fmt.Sprintf("%s/suggestion/t/%s.json", strings.TrimRight(r.imdbBaseURL, "/"), url.PathEscape(imdbID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return IMDbInfo{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("User-Agent", titleLookupUserAgent)

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return IMDbInfo{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return IMDbInfo{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var payload struct {
		D []struct {
			ID string `json:"id"`
			L  string `json:"l"`
			Y  int    `json:"y"`
			I  *struct {
				ImageURL string `json:"imageUrl"`
			} `json:"i"`
		} `json:"d"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return IMDbInfo{}, err
	}
	for _, entry := range payload.D {
		if strings.EqualFold(entry.ID, imdbID) {
			info := IMDbInfo{
				IMDbID: imdbID,
				Title:  strings.TrimSpace(entry.L),
				Year:   entry.Y,
			}
			if entry.I != nil {
				info.PosterURL = strings.TrimSpace(entry.I.ImageURL)
			}
			return info, nil
		}
	}
	return IMDbInfo{}, nil
}

func (r *TitleResolver) lookupWikidata(ctx context.Context, imdbID string) (string, error) {
	sparql := fmt.Sprintf(
		`SELECT ?label WHERE { ?item wdt:P345 "%s" . ?item rdfs:label ?label . FILTER(LANG(?label) = "en") } LIMIT 1`,
		imdbID,
	)
	endpoint := fmt.Sprintf("%s?format=json&query=%s", r.wikidataURL, url.QueryEscape(sparql))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/sparql-results+json")
	req.Header.Set("User-Agent", titleLookupUserAgent)

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Results struct {
			Bindings []struct {
				Label struct {
					Value string `json:"value"`
				} `json:"label"`
			} `json:"bindings"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	for _, binding := range payload.Results.Bindings {
		if title := strings.TrimSpace(binding.Label.Value); title != "" {
			return title, nil
		}
	}
	return "", nil
}

func (r *TitleResolver) yearCachePath() string {
	if r.cachePath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(r.cachePath), "imdb-years.json")
}

func (r *TitleResolver) loadCache() {
	if r.cachePath == "" {
		return
	}
	if data, err := os.ReadFile(r.cachePath); err == nil {
		var loaded map[string]string
		if err := json.Unmarshal(data, &loaded); err != nil {
			log.Printf("⚠️ Could not parse IMDb cache %s: %v", r.cachePath, err)
		} else {
			r.mu.Lock()
			for k, v := range loaded {
				id := strings.ToLower(strings.TrimSpace(k))
				title := strings.TrimSpace(v)
				if validIMDbIDPattern.MatchString(id) && title != "" {
					r.cache[id] = title
				}
			}
			r.mu.Unlock()
		}
	}

	if yPath := r.yearCachePath(); yPath != "" {
		if data, err := os.ReadFile(yPath); err == nil {
			var loaded map[string]int
			if err := json.Unmarshal(data, &loaded); err != nil {
				log.Printf("⚠️ Could not parse IMDb year cache %s: %v", yPath, err)
			} else {
				r.mu.Lock()
				for k, v := range loaded {
					id := strings.ToLower(strings.TrimSpace(k))
					if validIMDbIDPattern.MatchString(id) && v > 0 {
						r.yearCache[id] = v
					}
				}
				r.mu.Unlock()
			}
		}
	}
}

func (r *TitleResolver) saveCache(snapshot map[string]string) {
	if r.cachePath == "" {
		return
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return
	}
	if dir := filepath.Dir(r.cachePath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			log.Printf("⚠️ Could not create IMDb cache directory: %v", err)
			return
		}
	}
	if err := os.WriteFile(r.cachePath, data, 0644); err != nil {
		log.Printf("⚠️ Could not write IMDb cache %s: %v", r.cachePath, err)
	}
}

func (r *TitleResolver) saveYearCache(snapshot map[string]int) {
	yPath := r.yearCachePath()
	if yPath == "" {
		return
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return
	}
	if dir := filepath.Dir(yPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			log.Printf("⚠️ Could not create IMDb year cache directory: %v", err)
			return
		}
	}
	if err := os.WriteFile(yPath, data, 0644); err != nil {
		log.Printf("⚠️ Could not write IMDb year cache %s: %v", yPath, err)
	}
}
