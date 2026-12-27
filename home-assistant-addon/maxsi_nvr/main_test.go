package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testPanel(t *testing.T, backend string) *panel {
	t.Helper()
	cfg := options{NVRURL: backend}
	for _, entry := range [][2]string{
		{"Garasi", "http://maxsi.local/watch/front/webrtc?key=12345678901234567890123456789012"},
		{"Garasi rekam", "http://maxsi.local/watch/front/mse?source=record&key=0123456789abcdef0123456789abcdef"},
	} {
		cfg.Streams = append(cfg.Streams, streamOption{Name: entry[0], URL: entry[1]})
	}
	p, err := newPanel(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func servePanel(p *panel, method, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.RemoteAddr = "172.30.32.2:60000"
	r.Header.Set("X-Ingress-Path", "/api/hassio_ingress/example")
	recorder := httptest.NewRecorder()
	p.ServeHTTP(recorder, r)
	return recorder
}

func TestIngressKeepsRelayKeysOnServer(t *testing.T) {
	const expectKey = "12345678901234567890123456789012"
	var requests int
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Query().Get("key") != expectKey {
			t.Error("proxy did not use the configured key")
		}
		switch r.URL.Path {
		case "/stream/front/index.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4?key="+expectKey+"\"\nseg-1.m4s?key="+expectKey+"\n")
		case "/stream/front/whep":
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/sdp" {
				t.Error("unexpected WHEP request")
			}
			_, _ = io.WriteString(w, "answer")
		case "/stream/front/frame.jpg":
			if r.URL.Query().Get("embed") != "1" {
				t.Error("JPEG request missing the embed mode")
			}
			http.Error(w, "something with key="+expectKey, http.StatusServiceUnavailable)
		default:
			t.Error("unexpected URL")
		}
	}))
	defer backend.Close()
	p := testPanel(t, backend.URL)
	res := servePanel(p, http.MethodGet, "/")
	if res.Code != 200 || !strings.Contains(res.Body.String(), "<base href=\"/api/hassio_ingress/example/\">") ||
		strings.Contains(res.Body.String(), expectKey) {
		t.Fatalf("unexpected Ingress page: %d %s", res.Code, res.Body)
	}
	res = servePanel(p, http.MethodGet, "/media/0/index.m3u8")
	if res.Code != 200 || strings.Contains(res.Body.String(), expectKey) ||
		!strings.Contains(res.Body.String(), "seg-1.m4s\n") {
		t.Fatalf("unexpected playlist: %d %s", res.Code, res.Body)
	}
	if res := servePanel(p, http.MethodPost, "/media/0/whep"); res.Code != 200 || res.Body.String() != "answer" {
		t.Fatal("expected WHEP answer")
	}
	if res := servePanel(p, http.MethodGet, "/media/0/frame.jpg"); res.Code != 503 || strings.Contains(res.Body.String(), expectKey) {
		t.Fatal("expected a sanitized JPEG response")
	}
	if res := servePanel(p, http.MethodGet, "/media/1/frame.jpg"); res.Code != 404 {
		t.Fatal("record JPEG should be unavailable")
	}
	if res := servePanel(p, http.MethodGet, "/media/0/api/status"); res.Code != 404 || requests != 3 {
		t.Fatal("non-media endpoint reached MAXsi NVR")
	}
	r := httptest.NewRequest(http.MethodGet, "/media/0/index.m3u8", nil)
	res = httptest.NewRecorder()
	p.ServeHTTP(res, r)
	if res.Code != http.StatusForbidden {
		t.Fatal("direct peer bypassed Supervisor Ingress")
	}
}
