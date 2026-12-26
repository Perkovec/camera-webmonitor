package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"
)

//go:embed web/*
var assets embed.FS

func main() {
	path := flag.String("config", "config.json", "path to JSON configuration")
	flag.Parse()
	if err := run(*path); err != nil {
		log.Fatal(err)
	}
}

func run(path string) error {
	cfg, err := loadConfig(path)
	if err != nil {
		return err
	}
	handler, closeRelay, err := newHandler(cfg)
	if err != nil {
		return err
	}
	defer closeRelay()
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	log.Printf("listening on %s, cameras: %d", cfg.Listen, len(cfg.Cameras))
	return srv.ListenAndServe()
}

type publicCamera struct {
	Name   string `json:"name"`
	Stream string `json:"stream,omitempty"`
	WebRTC string `json:"webrtc,omitempty"`
}

func newHandler(cfg config) (http.Handler, func(), error) {
	mux := http.NewServeMux()
	cameras := make([]publicCamera, len(cfg.Cameras))
	var relay *rtcServer
	for i, c := range cfg.Cameras {
		cameras[i] = publicCamera{Name: c.Name, Stream: c.Stream}
		if c.RTSP == "" {
			continue
		}
		if relay == nil {
			var err error
			relay, err = newRTCServer(cfg)
			if err != nil {
				return nil, nil, err
			}
		}
		path := "/api/webrtc/" + strconv.Itoa(i)
		cameras[i].WebRTC = path
		src := &source{url: c.RTSP}
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			relay.serve(w, r, src)
		})
	}
	for path, file := range map[string]string{
		"/{$}":         "index.html",
		"/favicon.svg": "favicon.svg",
		"/app.js":      "app.js",
		"/style.css":   "style.css",
	} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, assets, "web/"+file)
		})
	}
	mux.HandleFunc("GET /api/cameras", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		// Only public playback parameters belong in the browser.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"go2rtc": cfg.Go2RTC, "mode": cfg.Mode, "cameras": cameras,
		})
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy",
				"default-src 'self'; connect-src 'self' ws: wss:; media-src blob: http: https:; "+
					"frame-ancestors 'none'; base-uri 'none'")
			mux.ServeHTTP(w, r)
		}), func() {
			if relay != nil {
				relay.close()
			}
		}, nil
}
