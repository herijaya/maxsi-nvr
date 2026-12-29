package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var hlsSegmentName = regexp.MustCompile(`^seg-[0-9]+\.m4s$`)

type streamLinks struct {
	RTSP                string `json:"rtsp"`
	WebRTC              string `json:"webrtc"`
	MSE                 string `json:"mse"`
	HLS                 string `json:"hls"`
	Auto                string `json:"auto,omitempty"`
	HomeAssistantStream string `json:"home_assistant_stream,omitempty"`
}

func (r *streamRelay) shareLinks(host, id, source, key string) streamLinks {
	query := webStreamQuery(key, source)
	return streamLinks{
		RTSP:   r.address(host, id+"-"+source),
		WebRTC: "/watch/" + id + "/webrtc" + query,
		MSE:    "/watch/" + id + "/mse" + query,
		HLS:    "/stream/" + id + "/index.m3u8" + query,
	}
}

func webStreamQuery(key, source string) string {
	query := url.Values{"key": {key}}
	if source == "record" {
		query.Set("source", source)
	}
	return "?" + query.Encode()
}

type hlsOutput struct {
	dir     string
	done    chan struct{}
	cancel  context.CancelFunc
	touched time.Time
}

type webStreams struct {
	ctx           context.Context
	rtc           *webRTCServer
	mu            sync.Mutex
	hls           map[string]*hlsOutput
	mp4           map[string]*liveMP4
	keys          map[string]webShareGrant
	homeAssistant homeAssistantSettings
	haGrant       webShareGrant
}

type webShareGrant struct {
	key    string
	ctx    context.Context
	cancel context.CancelFunc
}

func newWebStreams(ctx context.Context, rtc *webRTCServer, store *cameraStore) (*webStreams, error) {
	streams := &webStreams{ctx: ctx, rtc: rtc, hls: make(map[string]*hlsOutput), mp4: make(map[string]*liveMP4), keys: make(map[string]webShareGrant)}
	cfg, err := store.loadHomeAssistant(ctx)
	if err != nil {
		return nil, err
	}
	streams.homeAssistant = cfg
	key, err := store.loadHomeAssistantKey(ctx)
	if err != nil {
		return nil, err
	}
	if key != "" {
		streams.haGrant = streams.newGrant(key)
	}
	rows, err := store.db.QueryContext(ctx, "SELECT route, share_key FROM web_share_keys")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var route, key string
		if err := rows.Scan(&route, &key); err != nil {
			return nil, err
		}
		streams.assignGrant(route, key)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	go streams.expireHLS()
	return streams, nil
}

// assignGrant is called with the lock held or before the service starts.
func (s *webStreams) assignGrant(route, key string) webShareGrant {
	if s.keys == nil {
		s.keys = make(map[string]webShareGrant)
	}
	if old, ok := s.keys[route]; ok {
		old.cancel()
	}
	grant := s.newGrant(key)
	s.keys[route] = grant
	return grant
}

func (s *webStreams) newGrant(key string) webShareGrant {
	ctx, cancel := context.WithCancel(s.ctx)
	return webShareGrant{key, ctx, cancel}
}

func (s *webStreams) grant(route, fallback string) webShareGrant {
	s.mu.Lock()
	defer s.mu.Unlock()
	if grant, ok := s.keys[route]; ok {
		return grant
	}
	return s.assignGrant(route, fallback)
}

func (s *webStreams) rotateKey(ctx context.Context, store *cameraStore, route string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := randomToken(16)
	if _, err := store.db.ExecContext(ctx, `INSERT INTO web_share_keys(route, share_key) VALUES (?, ?)
		ON CONFLICT(route) DO UPDATE SET share_key = excluded.share_key`, route, key); err != nil {
		return err
	}
	s.assignGrant(route, key)
	return nil
}

func (a *application) rotateShareKey(w http.ResponseWriter, r *http.Request, id string, access userAccess) {
	if !access.Superadmin {
		sendJSON(w, 403, map[string]string{"error": "Kunci Bagikan hanya dapat diganti oleh superadmin"})
		return
	}
	var input struct {
		Source string `json:"source"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF ||
		(input.Source != "record" && input.Source != "live") {
		sendJSON(w, 400, map[string]string{"error": "Pilih sumber Live atau Rekam"})
		return
	}
	if a.web == nil || a.rec.relay == nil {
		sendJSON(w, 503, map[string]string{"error": "Relay web belum tersedia"})
		return
	}
	a.rec.mu.Lock()
	if a.rec.byID[id] == nil {
		a.rec.mu.Unlock()
		sendJSON(w, 404, map[string]string{"error": "Kamera tidak ditemukan"})
		return
	}
	err := a.web.rotateKey(r.Context(), a.store, id+"-"+input.Source)
	a.rec.mu.Unlock()
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Kunci web tidak dapat disimpan"})
		return
	}
	a.shareCamera(w, id, access)
}

func (s *webStreams) expireHLS() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case now := <-ticker.C:
			s.mu.Lock()
			for _, output := range s.hls {
				if now.Sub(output.touched) >= 25*time.Second {
					output.cancel()
				}
			}
			for _, output := range s.mp4 {
				if output.viewers == 0 && now.Sub(output.touched) >= 25*time.Second {
					output.cancel()
				}
			}
			s.mu.Unlock()
		case <-s.ctx.Done():
			return
		}
	}
}

func (s *webStreams) hlsOutput(relay *streamRelay, id, source string, playlist bool) (*hlsOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current := s.hls[id]; current != nil {
		current.touched = time.Now()
		return current, nil
	}
	if !playlist {
		return nil, os.ErrNotExist
	}
	dir, err := os.MkdirTemp("", "maxsi-hls-")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	output := &hlsOutput{dir: dir, done: make(chan struct{}), cancel: cancel, touched: time.Now()}
	s.hls[id] = output
	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.hls, id)
			s.mu.Unlock()
			close(output.done)
			_ = os.RemoveAll(dir)
		}()
		probe, stopProbe := context.WithTimeout(ctx, 9*time.Second)
		hevc, copyAudio, err := relay.prepareHLS(probe, id)
		stopProbe()
		if err != nil || ctx.Err() != nil {
			return
		}
		args := append([]string{"-i", source}, webMP4Tracks(hevc, copyAudio)...)
		args = append(args, "-f", "hls", "-hls_segment_type", "fmp4", "-hls_time", "2", "-hls_list_size", "5",
			"-hls_flags", "delete_segments+omit_endlist+independent_segments+temp_file",
			"-hls_fmp4_init_filename", "init.mp4", "-hls_segment_filename", filepath.Join(dir, "seg-%d.m4s"),
			filepath.Join(dir, "index.m3u8"))
		_ = ffmpeg(ctx, args...).Run()
	}()
	return output, nil
}

func (s *webStreams) stop(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if output := s.hls[id]; output != nil {
		output.cancel()
	}
	if output := s.mp4[id]; output != nil {
		output.cancel()
	}
}

func (a *application) handleWebStream(w http.ResponseWriter, r *http.Request, sessionID string, current session, integration context.Context) bool {
	if r.Method == http.MethodGet && r.URL.Path == "/watch.js" {
		sendFile(w, 200, "text/javascript; charset=utf-8", watchJS)
		return true
	}
	kind, tail, found := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !found || (kind != "watch" && kind != "stream") {
		return false
	}
	id, mode, found := strings.Cut(tail, "/")
	query := r.URL.Query()
	key, selected := query.Get("key"), query.Get("source")
	if selected == "" {
		selected = "live"
	}
	if !found || !identifier.MatchString(id) || a.rec.relay == nil || a.web == nil ||
		(selected != "live" && selected != "record") {
		sendJSON(w, 404, map[string]string{"error": "Tautan siaran tidak ditemukan"})
		return true
	}
	embedded := (kind == "watch" && mode == "auto") || (kind == "stream" && query.Get("embed") == "1")
	var homeAssistant homeAssistantSettings
	if embedded {
		homeAssistant = a.web.homeAssistantConfig()
		if !homeAssistant.Enabled || selected != "live" || key == "" {
			sendJSON(w, 404, map[string]string{"error": "Tautan siaran tidak ditemukan"})
			return true
		}
	}
	a.rec.mu.Lock()
	camera := a.rec.byID[id]
	allowed := camera != nil && (sessionID == "" || (current.access.allows(camera.Group) && (selected == "live" || current.access.Superadmin)))
	active := false
	if allowed && !camera.unavailable {
		if selected == "record" {
			active = camera.enabled && !camera.isScheduledOff(time.Now().In(a.rec.tz))
		} else {
			active = camera.liveEnabled
		}
	}
	a.rec.mu.Unlock()
	route := id + "-" + selected
	if !allowed {
		sendJSON(w, 404, map[string]string{"error": "Tautan siaran tidak ditemukan"})
		return true
	}
	ctx, streamQuery := a.web.ctx, ""
	var authorize func() bool
	if integration != nil {
		ctx = integration
		authorize = func() bool { return integration.Err() == nil }
	} else if kind == "stream" && selected == "live" && !query.Has("key") && sessionID != "" {
		if mode == "whep" && r.Method == http.MethodPost && (current.token == "" || !sessionTokenMatches(r, current)) {
			sendJSON(w, 403, map[string]string{"error": "Muat ulang dashboard lalu coba lagi"})
			return true
		}
		if mode == "whep" || mode == "live.mp4" {
			authorize = func() bool {
				idNow, sessionNow := a.session(r)
				if idNow != sessionID {
					return false
				}
				a.rec.mu.Lock()
				defer a.rec.mu.Unlock()
				camera := a.rec.byID[id]
				return camera != nil && sessionNow.access.allows(camera.Group) &&
					camera.liveEnabled && !camera.unavailable
			}
		}
	} else {
		grant := a.web.grant(route, a.rec.relay.webKey(id, selected))
		if subtle.ConstantTimeCompare([]byte(key), []byte(grant.key)) != 1 || grant.ctx.Err() != nil {
			sendJSON(w, 404, map[string]string{"error": "Tautan siaran tidak ditemukan"})
			return true
		}
		ctx, streamQuery = grant.ctx, webStreamQuery(key, selected)
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	if kind == "watch" && r.Method == http.MethodGet && (mode == "webrtc" || mode == "mse" || mode == "auto") {
		if embedded {
			w.Header().Del("X-Frame-Options")
			w.Header().Set("Content-Security-Policy", "frame-ancestors "+homeAssistant.Origin)
		}
		sendFile(w, 200, "text/html; charset=utf-8", watchPage)
		return true
	}
	if !active {
		message := "Live OFF atau kamera tidak tersedia"
		if selected == "record" {
			message = "Rekam OFF, di luar jadwal, atau kamera tidak tersedia"
		}
		sendJSON(w, 409, map[string]string{"error": message})
		return true
	}
	if selected == "live" && sendLiveRetry(w, a.rec.relay, route) {
		return true
	}
	source := a.rec.relay.localAddress(route)
	if embedded {
		streamQuery += "&embed=1"
		authorize = func() bool { return homeAssistant == a.web.homeAssistantConfig() }
	}
	switch {
	case (embedded || integration != nil) && selected == "live" && mode == "frame.jpg" && r.Method == http.MethodGet:
		a.serveEmbeddedJPEG(w, id, source)
	case kind == "stream" && mode == "whep" && r.Method == http.MethodPost:
		a.web.rtc.offer(ctx, w, r, source, authorize)
	case kind == "stream" && !embedded && mode == "live.mp4" && r.Method == http.MethodGet:
		a.web.serveLiveMP4(ctx, w, r, a.rec.relay, route, source, authorize)
	case kind == "stream" && (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		(mode == "index.m3u8" || mode == "init.mp4" || hlsSegmentName.MatchString(mode)):
		a.web.serveHLS(ctx, w, r, a.rec.relay, route, source, mode, streamQuery)
	default:
		sendJSON(w, 404, map[string]string{"error": "Keluaran siaran tidak tersedia"})
	}
	return true
}

func (a *application) serveEmbeddedJPEG(w http.ResponseWriter, id, source string) {
	a.rec.mu.Lock()
	defer a.rec.mu.Unlock()
	camera := a.rec.byID[id]
	if camera == nil || !camera.liveEnabled || camera.unavailable {
		sendJSON(w, 409, map[string]string{"error": "Live OFF atau kamera tidak tersedia"})
		return
	}
	image, code := a.live.frame(id, source)
	sendFile(w, code, "image/jpeg", image)
}

func rewritePlaylist(playlist []byte, query string) []byte {
	lines := strings.Split(string(playlist), "\n")
	for index, line := range lines {
		switch {
		case hlsSegmentName.MatchString(line):
			lines[index] = line + query
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			lines[index] = strings.Replace(line, `URI="init.mp4"`, `URI="init.mp4`+query+`"`, 1)
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

func (s *webStreams) serveHLS(grant context.Context, w http.ResponseWriter, r *http.Request, relay *streamRelay, route, source, name, query string) {
	playlist := name == "index.m3u8"
	output, err := s.hlsOutput(relay, route, source, playlist)
	if err != nil {
		if sendLiveRetry(w, relay, route) {
			return
		}
		sendJSON(w, 503, map[string]string{"error": "HLS belum tersedia"})
		return
	}
	w = playbackResponse(w)
	path := filepath.Join(output.dir, name)
	if playlist {
		timer := time.NewTimer(12 * time.Second)
		defer timer.Stop()
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			if grant.Err() != nil {
				sendJSON(w, 404, map[string]string{"error": "Tautan siaran tidak ditemukan"})
				return
			}
			if data, err := os.ReadFile(path); err == nil {
				sendFile(w, 200, "application/vnd.apple.mpegurl", rewritePlaylist(data, query))
				return
			}
			select {
			case <-output.done:
			case <-grant.Done():
				continue
			case <-timer.C:
			case <-r.Context().Done():
			case <-ticker.C:
				continue
			}
			if sendLiveRetry(w, relay, route) {
				return
			}
			w.Header().Set("Retry-After", "2")
			sendJSON(w, 503, map[string]string{"error": "Menunggu segmen HLS"})
			return
		}
	}
	if grant.Err() != nil {
		sendJSON(w, 404, map[string]string{"error": "Tautan siaran tidak ditemukan"})
		return
	}
	file, err := os.Open(path)
	if err != nil {
		sendJSON(w, 404, map[string]string{"error": "Segmen sudah kedaluwarsa"})
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, name, time.Time{}, file)
}
