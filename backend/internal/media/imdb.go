package media

import (
	"context"
	"encoding/json"
	"fmt"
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
)

var validIMDbIDPattern = regexp.MustCompile(`^tt\d{5,}$`)

// TitleResolver resolves IMDb IDs to English titles via IMDb and Wikidata,
// persisting resolved entries to an optional on-disk JSON cache.
type TitleResolver struct {
	cachePath   string
	httpClient  *http.Client
	imdbBaseURL string
	wikidataURL string

	mu     sync.RWMutex
	cache  map[string]string
	failed map[string]time.Time
}

// NewTitleResolver creates a TitleResolver backed by an optional JSON cache file.
func NewTitleResolver(cachePath string) *TitleResolver {
	r := &TitleResolver{
		cachePath: cachePath,
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		imdbBaseURL: defaultIMDbBaseURL,
		wikidataURL: defaultWikidataURL,
		cache:       make(map[string]string),
		failed:      make(map[string]time.Time),
	}
	r.loadCache()
	return r
}

// Resolve returns the English title for imdbID, or "" if unavailable.
func (r *TitleResolver) Resolve(ctx context.Context, imdbID string) string {
	id := strings.ToLower(strings.TrimSpace(imdbID))
	if !validIMDbIDPattern.MatchString(id) {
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

	title, err := r.lookupIMDb(ctx, id)
	if err != nil || title == "" {
		if err != nil {
			log.Printf("⚠️ IMDb lookup failed for %s: %v; trying Wikidata", id, err)
		} else {
			log.Printf("ℹ️ IMDb ID %s not found on IMDb; trying Wikidata", id)
		}
		wikiTitle, wikiErr := r.lookupWikidata(ctx, id)
		if wikiErr != nil {
			log.Printf("⚠️ Wikidata lookup failed for %s: %v", id, wikiErr)
		}
		title = wikiTitle
	}

	title = strings.TrimSpace(title)
	if title == "" {
		log.Printf("⚠️ IMDb ID %s not found on IMDb or Wikidata", id)
		r.mu.Lock()
		r.failed[id] = time.Now()
		r.mu.Unlock()
		return ""
	}

	r.mu.Lock()
	r.cache[id] = title
	delete(r.failed, id)
	snapshot := make(map[string]string, len(r.cache))
	for k, v := range r.cache {
		snapshot[k] = v
	}
	r.mu.Unlock()

	r.saveCache(snapshot)
	log.Printf("🎬 Resolved IMDb %s -> %q", id, title)
	return title
}

func (r *TitleResolver) lookupIMDb(ctx context.Context, imdbID string) (string, error) {
	endpoint := fmt.Sprintf("%s/suggestion/t/%s.json", strings.TrimRight(r.imdbBaseURL, "/"), url.PathEscape(imdbID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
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
		D []struct {
			ID string `json:"id"`
			L  string `json:"l"`
		} `json:"d"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	for _, entry := range payload.D {
		if strings.EqualFold(entry.ID, imdbID) {
			if title := strings.TrimSpace(entry.L); title != "" {
				return title, nil
			}
		}
	}
	return "", nil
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

func (r *TitleResolver) loadCache() {
	if r.cachePath == "" {
		return
	}
	data, err := os.ReadFile(r.cachePath)
	if err != nil {
		return
	}
	var loaded map[string]string
	if err := json.Unmarshal(data, &loaded); err != nil {
		log.Printf("⚠️ Could not parse IMDb cache %s: %v", r.cachePath, err)
		return
	}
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
