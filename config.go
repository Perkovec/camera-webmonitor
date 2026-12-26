package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"strings"

	"github.com/bluenviron/gortsplib/v5/pkg/base"
)

type config struct {
	Listen     string   `json:"listen"`
	Go2RTC     string   `json:"go2rtc"`
	Mode       string   `json:"mode"`
	WebRTCIP   string   `json:"webrtcIP"`
	WebRTCPort uint16   `json:"webrtcPort"`
	Cameras    []camera `json:"cameras"`
}

type camera struct {
	Name   string `json:"name"`
	Stream string `json:"stream"`
	RTSP   string `json:"rtsp"`
}

func loadConfig(path string) (config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return config{}, err
	}
	cfg := config{Listen: ":8080", Mode: "auto", WebRTCPort: 8189}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return config{}, fmt.Errorf("decode config: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return config{}, errors.New("unexpected data after configuration")
	}
	if cfg.Listen == "" || len(cfg.Cameras) == 0 {
		return config{}, errors.New("listen and at least one camera required")
	}
	switch cfg.Mode {
	case "auto", "mp4", "mse":
	default:
		return config{}, errors.New("mode must be auto, mse or mp4")
	}
	if cfg.WebRTCIP != "" {
		ip, err := netip.ParseAddr(cfg.WebRTCIP)
		if err != nil || !ip.Is4() || ip.IsUnspecified() || ip.IsMulticast() {
			return config{}, errors.New("webrtcIP must be the server's IPv4 address")
		}
	}
	if cfg.WebRTCPort == 0 {
		return config{}, errors.New("webrtcPort must be nonzero")
	}
	for i, c := range cfg.Cameras {
		if err := c.validate(); err != nil {
			return config{}, fmt.Errorf("camera %d: %w", i+1, err)
		}
		if c.Stream != "" && cfg.Go2RTC == "" {
			return config{}, fmt.Errorf("camera %d: stream requires go2rtc", i+1)
		}
	}
	if cfg.Go2RTC == "" {
		return cfg, nil
	}
	u, err := url.Parse(cfg.Go2RTC)
	if err != nil || u.Hostname() == "" {
		return config{}, errors.New("invalid go2rtc base URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return config{}, errors.New("expected http or https go2rtc base URL")
	}
	if u.User != nil || strings.ContainsAny(cfg.Go2RTC, "?#\\") {
		return config{}, errors.New("go2rtc URL cannot include credentials, query, backslash or fragment")
	}
	cfg.Go2RTC = strings.TrimRight(cfg.Go2RTC, "/") + "/"
	return cfg, nil
}

func (c camera) validate() error {
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("name is required")
	}
	if c.RTSP != "" {
		if c.Stream != "" {
			return errors.New("choose either rtsp or stream")
		}
		if _, err := base.ParseURL(c.RTSP); err != nil {
			return errors.New("invalid RTSP URL")
		}
		return nil
	}
	if strings.TrimSpace(c.Stream) == "" || strings.ContainsAny(c.Stream, ":?#@") {
		return errors.New("stream must be a go2rtc stream name, not a URL")
	}
	return nil
}
