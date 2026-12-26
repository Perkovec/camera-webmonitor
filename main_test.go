package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoutes(t *testing.T) {
	t.Parallel()
	cfg := config{
		Listen: "private", Go2RTC: "http://example.test:1984/", Mode: "auto",
		Cameras: []camera{{Name: "Вход", Stream: "front"}},
	}
	h, closeRelay, err := newHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeRelay)
	for _, tt := range []struct {
		name     string
		path     string
		code     int
		contains string
	}{
		{"page", "/", 200, "/app.js"},
		{"script", "/app.js", 200, "api/stream.mp4"},
		{"style", "/style.css", 200, ".camera"},
		{"icon", "/favicon.svg", 200, "<svg"},
		{"config", "/api/cameras", 200, `"stream":"front"`},
		{"health", "/healthz", 200, "ok"},
		{"no relay", "/api/stream.mp4?src=front", 404, ""},
		{"no raw config", "/config.json", 404, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", tt.path, nil))
			if w.Code != tt.code || !strings.Contains(w.Body.String(), tt.contains) {
				t.Fatalf("unexpected response %d: %s", w.Code, w.Body)
			}
			if strings.Contains(w.Body.String(), "private") {
				t.Fatal("server config leaked")
			}
		})
	}
}

func TestRTSPConfigIsPrivate(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.json")
	const data = `{"cameras":[{"name":"Lobby","rtsp":"rtsp://user:secret@private.example:8554/camera"}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebRTCPort != 8189 {
		t.Fatal("unexpected default UDP port")
	}
	cfg.WebRTCPort = 0 // let the OS reserve a free test port
	h, stop, err := newHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/cameras", nil))
	body := w.Body.String()
	if !strings.Contains(body, `"webrtc":"/api/webrtc/0"`) {
		t.Fatalf("missing signalling path: %s", body)
	}
	for _, private := range []string{"private.example", "secret", "rtsp:"} {
		if strings.Contains(body, private) {
			t.Fatal("camera credentials or address exposed")
		}
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/webrtc/1", nil))
	if w.Code != 404 {
		t.Fatal("unknown camera accepted")
	}
}
