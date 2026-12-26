package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoutes(t *testing.T) {
	t.Parallel()
	cfg := config{Listen: "private", Go2RTC: "http://example.test:1984/", Mode: "auto", Cameras: []camera{{"Вход", "front"}}}
	h := routes(cfg)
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
