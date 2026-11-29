package relay

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"directstreamer/internal/stream"
	"github.com/gorilla/websocket"
)

const (
	pushWaitTimeout = 15 * time.Second
	copyBufSize     = 64 * 1024
)

type wsMessage struct {
	Type  string `json:"type"`
	ID    string `json:"id,omitempty"`
	URL   string `json:"url,omitempty"`
	ReqID string `json:"req_id,omitempty"`
	Start int64  `json:"start,omitempty"`
	End   int64  `json:"end,omitempty"`
}

type session struct {
	id       string
	name     string
	size     int64
	conn     *websocket.Conn
	writeMu  sync.Mutex
	done     chan struct{}
	closeRun sync.Once
}

func (s *session) sendJSON(v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.conn.WriteJSON(v)
}

func (s *session) close() {
	s.closeRun.Do(func() {
		close(s.done)
		_ = s.conn.Close()
	})
}

type pendingTransfer struct {
	bodyCh chan io.ReadCloser
	doneCh chan struct{}
}

// Hub coordinates zero-disk browser-to-TV streaming sessions over WebSocket control
// channels paired with on-demand HTTP byte-range pushes.
type Hub struct {
	hostIP   string
	hostPort string
	upgrader websocket.Upgrader

	mu       sync.RWMutex
	sessions map[string]*session
	pending  map[string]*pendingTransfer
}

// NewHub constructs a Hub that advertises stream URLs using hostIP and hostPort.
func NewHub(hostIP, hostPort string) *Hub {
	return &Hub{
		hostIP:   hostIP,
		hostPort: hostPort,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
		sessions: make(map[string]*session),
		pending:  make(map[string]*pendingTransfer),
	}
}

// HandleWS registers a browser's local file over WebSocket and keeps the session alive
// until the browser tab closes or disconnects.
func (h *Hub) HandleWS(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(strings.TrimSpace(r.URL.Query().Get("name")))
	sizeStr := r.URL.Query().Get("size")
	size, err := strconv.ParseInt(sizeStr, 10, 64)
	if name == "" || name == "." || name == "/" || err != nil || size <= 0 {
		http.Error(w, "Invalid file name or size", http.StatusBadRequest)
		return
	}

	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	id := randomID()
	sess := &session{
		id:   id,
		name: name,
		size: size,
		conn: conn,
		done: make(chan struct{}),
	}

	h.mu.Lock()
	h.sessions[id] = sess
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.sessions, id)
		h.mu.Unlock()
		sess.close()
		log.Printf("⏹️ Local relay ended: %s", name)
	}()

	streamURL := url.URL{
		Scheme: "http",
		Host:   h.hostIP + ":" + h.hostPort,
		Path:   "/stream-local/" + id + "/" + name,
	}

	if err := sess.sendJSON(wsMessage{
		Type: "ready",
		ID:   id,
		URL:  streamURL.String(),
	}); err != nil {
		return
	}

	log.Printf("📡 Local relay ready: %s (%d bytes)", name, size)

	// Keep reading until the browser closes the WebSocket.
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

// HandleStream serves GET/HEAD /stream-local/<id>/<filename> to the TV (or browser)
// by requesting the exact byte range from the browser session on demand.
func (h *Hub) HandleStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Range, Content-Type")
	w.Header().Set("Access-Control-Expose-Headers", "Content-Range, Content-Length, Accept-Ranges")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	trimmed := strings.TrimPrefix(r.URL.Path, "/stream-local/")
	id := strings.SplitN(trimmed, "/", 2)[0]

	h.mu.RLock()
	sess, ok := h.sessions[id]
	h.mu.RUnlock()
	if !ok {
		http.Error(w, "Local stream not found (browser tab may have closed)", http.StatusNotFound)
		return
	}

	rangeHeader := r.Header.Get("Range")
	start, end, isPartial, err := stream.ParseRange(rangeHeader, sess.size)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", sess.size))
		http.Error(w, "Range Not Satisfiable", http.StatusRequestedRangeNotSatisfiable)
		return
	}

	limit := end - start + 1
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", stream.ContentTypeForPath(sess.name))

	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.FormatInt(sess.size, 10))
		w.WriteHeader(http.StatusOK)
		return
	}

	reqID := randomID()
	transfer := &pendingTransfer{
		bodyCh: make(chan io.ReadCloser, 1),
		doneCh: make(chan struct{}),
	}

	h.mu.Lock()
	h.pending[reqID] = transfer
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.pending, reqID)
		h.mu.Unlock()
		close(transfer.doneCh)
		_ = sess.sendJSON(wsMessage{Type: "cancel", ReqID: reqID})
	}()

	if err := sess.sendJSON(wsMessage{
		Type:  "fetch",
		ReqID: reqID,
		Start: start,
		End:   end,
	}); err != nil {
		http.Error(w, "Browser relay disconnected", http.StatusBadGateway)
		return
	}

	var body io.ReadCloser
	select {
	case body = <-transfer.bodyCh:
	case <-r.Context().Done():
		return
	case <-sess.done:
		http.Error(w, "Browser relay closed", http.StatusBadGateway)
		return
	case <-time.After(pushWaitTimeout):
		http.Error(w, "Timed out waiting for browser data", http.StatusGatewayTimeout)
		return
	}

	if rangeHeader == "" || strings.HasPrefix(rangeHeader, "bytes=0-") {
		log.Printf("▶️ NOW PLAYING (Local Relay): %s | (%s)", sess.name, r.RemoteAddr)
	}

	if isPartial {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, sess.size))
		w.Header().Set("Content-Length", strconv.FormatInt(limit, 10))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.FormatInt(sess.size, 10))
		w.WriteHeader(http.StatusOK)
	}

	buf := make([]byte, copyBufSize)
	_, _ = io.CopyBuffer(w, io.LimitReader(body, limit), buf)
}

// HandlePush accepts POST /api/local-stream/push/<reqID> from the browser and pipes
// the request body directly into the waiting TV GET response.
func (h *Hub) HandlePush(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	reqID := strings.TrimPrefix(r.URL.Path, "/api/local-stream/push/")
	h.mu.RLock()
	transfer, ok := h.pending[reqID]
	h.mu.RUnlock()
	if !ok {
		http.Error(w, "Transfer expired or canceled", http.StatusGone)
		return
	}

	select {
	case transfer.bodyCh <- r.Body:
	case <-transfer.doneCh:
		w.WriteHeader(http.StatusGone)
		return
	case <-r.Context().Done():
		return
	}

	// Hold the POST open until the GET handler finishes copying from r.Body.
	select {
	case <-transfer.doneCh:
	case <-r.Context().Done():
	}
	w.WriteHeader(http.StatusOK)
}

func randomID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
