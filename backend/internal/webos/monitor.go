package webos

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"directstreamer/internal/config"
	"github.com/gorilla/websocket"
)

type message struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	URI     string          `json:"uri,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type settingsPayload struct {
	Settings struct {
		PictureMode string `json:"pictureMode"`
	} `json:"settings"`
}

// Monitor tracks HDMI HDR picture mode changes on an LG WebOS TV.
type Monitor struct {
	cfgStore *config.Store
	keyFile  string
}

// NewMonitor creates a WebOS HDMI Monitor storing pairing keys at keyFile.
func NewMonitor(cfgStore *config.Store, keyFile string) *Monitor {
	return &Monitor{
		cfgStore: cfgStore,
		keyFile:  keyFile,
	}
}

// Run polls configuration and maintains a WebOS WebSocket connection while enabled.
func (m *Monitor) Run(ctx context.Context) {
	for {
		cfg := m.cfgStore.Get()
		if cfg.HdmiCheck == "yes" && cfg.HdmiCheckIp != "" {
			m.connectAndWatch(ctx, cfg.HdmiCheckIp)
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

func (m *Monitor) connectAndWatch(parentCtx context.Context, tvIP string) {
	u := url.URL{Scheme: "wss", Host: fmt.Sprintf("%s:3001", tvIP), Path: "/"}

	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 10 * time.Second
	dialer.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	conn, _, err := dialer.DialContext(parentCtx, u.String(), nil)
	if err != nil {
		return
	}

	ctx, cancel := context.WithCancel(parentCtx)
	defer func() {
		cancel()
		conn.Close()
	}()

	var writeMu sync.Mutex
	writeJSON := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return conn.WriteJSON(v)
	}

	readTimeout := 60 * time.Second

	registerPayload := map[string]any{
		"forcePairing": false,
		"pairingType":  "PROMPT",
		"manifest": map[string]any{
			"manifestVersion": 1,
			"permissions":     []string{"READ_SETTINGS"},
		},
	}
	if savedKey, err := os.ReadFile(m.keyFile); err == nil && len(savedKey) > 0 {
		registerPayload["client-key"] = string(savedKey)
	}

	payloadBytes, _ := json.Marshal(registerPayload)
	registerMsg := message{Type: "register", ID: "register_0", Payload: payloadBytes}
	if err := writeJSON(registerMsg); err != nil {
		return
	}

	pictureModeReq := message{
		Type:    "request",
		ID:      "req_settings",
		URI:     "ssap://settings/getSystemSettings",
		Payload: json.RawMessage(`{"category": "picture", "keys": ["pictureMode"]}`),
	}

	var lastFormat string
	for {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		var msg message
		if err := conn.ReadJSON(&msg); err != nil {
			return
		}

		if msg.ID == "register_0" && msg.Type == "registered" {
			readTimeout = 15 * time.Second
			var responsePayload map[string]any
			if err := json.Unmarshal(msg.Payload, &responsePayload); err == nil {
				if key, ok := responsePayload["client-key"].(string); ok && key != "" {
					_ = os.WriteFile(m.keyFile, []byte(key), 0644)
				}
			}

			go func() {
				ticker := time.NewTicker(3 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						if err := writeJSON(pictureModeReq); err != nil {
							_ = conn.Close()
							return
						}
					}
				}
			}()

			if err := writeJSON(pictureModeReq); err != nil {
				return
			}
		} else if msg.ID == "register_0" && msg.Type == "error" {
			return
		}

		if msg.ID == "req_settings" {
			var sp settingsPayload
			if err := json.Unmarshal(msg.Payload, &sp); err == nil {
				rawMode := sp.Settings.PictureMode
				hdmiFormat := classifyPictureMode(rawMode)
				if hdmiFormat != lastFormat && rawMode != "" {
					log.Printf("📺 LG OLED WebOS HDMI Format: %s (%s)", hdmiFormat, rawMode)
					lastFormat = hdmiFormat
				}
			}
		}
	}
}

func classifyPictureMode(rawMode string) string {
	lower := strings.ToLower(rawMode)
	switch {
	case strings.HasPrefix(lower, "dolby"):
		return "Dolby Vision"
	case strings.HasPrefix(lower, "hdr"):
		return "HDR10"
	case rawMode != "":
		return "SDR"
	default:
		return "Unknown / No Signal"
	}
}
