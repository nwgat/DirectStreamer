package relay

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func TestRelayRangeStreaming(t *testing.T) {
	fileData := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	hub := NewHub("127.0.0.1", "8282")

	mux := http.NewServeMux()
	mux.HandleFunc("/api/local-stream/ws", hub.HandleWS)
	mux.HandleFunc("/api/local-stream/push/", hub.HandlePush)
	mux.HandleFunc("/stream-local/", hub.HandleStream)

	ts := httptest.NewServer(mux)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/local-stream/ws?name=sample.mkv&size=36"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	defer conn.Close()

	var ready wsMessage
	if err := conn.ReadJSON(&ready); err != nil {
		t.Fatalf("read ready msg failed: %v", err)
	}
	if ready.Type != "ready" || ready.ID == "" {
		t.Fatalf("unexpected ready message: %+v", ready)
	}

	// Simulate browser responding to fetch commands over HTTP POST.
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg wsMessage
			if err := json.Unmarshal(raw, &msg); err != nil {
				return
			}
			if msg.Type == "fetch" {
				slice := fileData[msg.Start : msg.End+1]
				pushURL := ts.URL + "/api/local-stream/push/" + url.PathEscape(msg.ReqID)
				resp, err := http.Post(pushURL, "application/octet-stream", bytes.NewReader(slice))
				if err == nil {
					resp.Body.Close()
				}
			}
		}
	}()

	// Request a byte range as the TV would.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/stream-local/"+ready.ID+"/sample.mkv", nil)
	req.Header.Set("Range", "bytes=10-19")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET stream-local failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206, got %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "abcdefghij" {
		t.Fatalf("expected abcdefghij, got %q", string(body))
	}
	if got := resp.Header.Get("Content-Range"); got != "bytes 10-19/36" {
		t.Fatalf("unexpected Content-Range: %q", got)
	}
}
