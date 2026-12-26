package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	t.Parallel()
	const input = `{"go2rtc":"http://camera:1984/rtc","cameras":[{"name":"Вход","stream":"front + side"}]}`
	for _, tt := range []struct {
		name    string
		data    string
		wantErr bool
	}{
		{"defaults", input, false},
		{"windows BOM", "\ufeff" + input, false},
		{"bad mode", strings.Replace(input, "{", `{"mode":"bad",`, 1), true},
		{"unknown option", strings.Replace(input, "stream", "source", 1), true},
		{"trailing JSON", input + "{}", true},
		{"empty cameras", `{"go2rtc":"http://camera","cameras":[]}`, true},
		{"password", strings.Replace(input, "//camera", "//admin:secret@camera", 1), true},
		{"raw RTSP", strings.Replace(input, "front + side", "rtsp://user:secret@host", 1), true},
		{"invalid scheme", strings.Replace(input, "http", "rtsp", 1), true},
		{"missing name", strings.Replace(input, "Вход", " ", 1), true},
		{"missing stream", strings.Replace(input, "front + side", "", 1), true},
		{"wrong transport", `{"cameras":[{"name":"C","rtsp":"http://user:secret@camera"}]}`, true},
		{"two sources", `{"cameras":[{"name":"C","stream":"c","rtsp":"rtsp://camera"}]}`, true},
		{"missing server", `{"cameras":[{"name":"C","stream":"c"}]}`, true},
		{"invalid IP", `{"webrtcIP":"0.0.0.0","cameras":[{"name":"C","rtsp":"rtsp://camera"}]}`, true},
		{"invalid port", `{"webrtcPort":0,"cameras":[{"name":"C","rtsp":"rtsp://camera"}]}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(tt.data), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := loadConfig(path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("loadConfig error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				if strings.Contains(err.Error(), "secret") {
					t.Fatal("credentials in error")
				}
				return
			}
			if got.Go2RTC != "http://camera:1984/rtc/" || got.Mode != "auto" {
				t.Fatalf("invalid playback config: %+v", got)
			}
			if got.Listen != ":8080" || got.Cameras[0].Name != "Вход" {
				t.Fatalf("invalid config: %+v", got)
			}
		})
	}
}
