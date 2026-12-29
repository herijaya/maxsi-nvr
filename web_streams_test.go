package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHomeAssistantKeyResolvesNamedStreamsAndRevokesAccess(t *testing.T) {
	store, err := openCameraStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	web, err := newWebStreams(ctx, nil, store)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := newRecorder([]byte(`{"cameras":[{"id":"front","label":"Home Garasi","url":"rtsp://192.0.2.10/cam"}]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec.relay = &streamRelay{}
	app := &application{
		rec: rec, web: web, store: store,
		sessions: map[string]session{
			"admin":  {expires: time.Now().Add(time.Hour), token: "admin-token", access: userAccess{Superadmin: true}},
			"viewer": {expires: time.Now().Add(time.Hour), token: "viewer-token"},
		},
	}
	const settings = "/api/settings/home-assistant/key"
	call := func(method, path, account, token, key string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, nil)
		if account != "" {
			req.AddCookie(&http.Cookie{Name: "cctv_session", Value: account})
		}
		req.Header.Set("X-CCTV-Token", token)
		req.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, status)
		}
		return w.Body.String()
	}
	call("GET", haStreamPath, "", "", "", 401)
	call("POST", settings, "viewer", "viewer-token", "", 403)
	call("POST", settings, "admin", "", "", 403)
	var data struct{ Key string }
	create := func() {
		t.Helper()
		if err := json.Unmarshal([]byte(call("POST", settings, "admin", "admin-token", "", 200)), &data); err != nil || len(data.Key) != 64 {
			t.Fatal("Expected an integration key")
		}
	}
	create()
	body := call("GET", haStreamPath, "", "", data.Key, 200)
	if strings.Contains(body, data.Key) || !strings.Contains(body, "home_garasi_live") || !strings.Contains(body, "home_garasi_record") {
		t.Fatal("Expected Live and Record aliases without credentials")
	}
	var share struct {
		Sources map[string]streamLinks
	}
	body = call("GET", "/api/share/front", "admin", "admin-token", "", 200)
	if err := json.Unmarshal([]byte(body), &share); err != nil ||
		share.Sources["live"].HomeAssistantStream != "home_garasi_live" ||
		share.Sources["record"].HomeAssistantStream != "home_garasi_record" {
		t.Fatal("Card YAML must use the same aliases as the relay")
	}
	body = call("GET", "/api/settings/home-assistant/integration", "admin", "", "", 200)
	archive, err := zip.NewReader(strings.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"manifest.json", "frontend/maxsi-nvr-card.js"} {
		file, err := archive.Open("custom_components/maxsi_nvr/" + name)
		if err != nil {
			t.Fatal(err)
		}
		_ = file.Close()
	}
	call("GET", haStreamPath+"/home_garasi_live/index.m3u8", "", "", data.Key, 409)
	call("GET", haStreamPath+"/home_garasi_live/live.mp4", "", "", "", 401)
	call("GET", haStreamPath+"/home_garasi_live/live.mp4", "", "", data.Key, 409)
	call("GET", haStreamPath+"/front_record/live.mp4", "", "", data.Key, 409)
	call("GET", haStreamPath+"/front_record/index.m3u8", "", "", data.Key, 409)
	call("GET", haStreamPath+"/home_garasi_live/watch.js", "", "", data.Key, 404)
	old := data.Key
	create()
	call("GET", haStreamPath, "", "", old, 401)
	call("DELETE", settings, "admin", "admin-token", "", 200)
	call("GET", haStreamPath, "", "", data.Key, 401)
}

func TestShareKeepsRecordAndLiveSeparate(t *testing.T) {
	rec, err := newRecorder([]byte(`{"cameras":[{"id":"garasi","group":"gudang","url":"rtsp://192.0.2.1/main",
		"live_url":"rtsp://192.0.2.1/sub","auto_start":true,"live_auto_start":true}]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec.relay = &streamRelay{secret: []byte("test secret"), local: "localhost:8554"}
	const playlist = "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:2.0,\nseg-1.m4s\n"
	outputs := make(map[string]*hlsOutput)
	for _, source := range []string{"record", "live"} {
		dir := t.TempDir()
		for file, data := range map[string]string{"index.m3u8": playlist, "seg-1.m4s": source} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		outputs["garasi-"+source] = &hlsOutput{dir: dir}
	}
	app := &application{rec: rec, web: &webStreams{ctx: context.Background(), hls: outputs},
		sessions: map[string]session{"viewer": {expires: time.Now().Add(time.Hour),
			access: userAccess{Groups: []cameraGroup{{ID: "gudang"}}}}}}
	call := func(path, account string, code int) string {
		t.Helper()
		request := httptest.NewRequest("GET", "http://localhost"+path, nil)
		if account != "" {
			request.AddCookie(sessionCookie(account, 3600))
		}
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != code {
			t.Fatalf("got HTTP %d, want %d", response.Code, code)
		}
		return response.Body.String()
	}
	for _, source := range []string{"record", "live"} {
		links := rec.relay.shareLinks("localhost:49181", "garasi", source, rec.relay.webKey("garasi", source))
		if !strings.HasSuffix(links.RTSP, "/garasi-"+source) {
			t.Fatalf("RTSP path did not select %s", source)
		}
		parts, err := url.Parse(links.HLS)
		if err != nil {
			t.Fatal(err)
		}
		query := "?" + parts.RawQuery
		body := call(links.HLS, "", 200)
		if !strings.Contains(body, `URI="init.mp4`+query+`"`) || !strings.Contains(body, "seg-1.m4s"+query) {
			t.Fatal("playlist media lost the signed source selection")
		}
		if got := call("/stream/garasi/seg-1.m4s"+query, "", 200); got != source {
			t.Fatalf("got %q from %s source", got, source)
		}
		if source == "record" {
			call(links.WebRTC, "viewer", 404)
			call(strings.Replace(links.HLS, "source=record", "source=live", 1), "", 404)
			rec.byID["garasi"].enabled = false
			call(links.HLS, "", 409)
		} else {
			call(links.WebRTC, "viewer", 200)
		}
	}
}

func TestRotateShareKeyRevokesOnlySelectedSource(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	state := t.TempDir()
	store, err := openCameraStore(state)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	rec, err := newRecorder([]byte(`{"cameras":[{"id":"garasi","group":"gudang","url":"rtsp://192.0.2.1/main"}]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec.relay = &streamRelay{secret: []byte("test secret"), local: "localhost:8554", port: "49181"}
	web, err := newWebStreams(ctx, nil, store)
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	app := &application{rec: rec, store: store, web: web, sessions: map[string]session{
		"admin": {expires: expires, token: "admin-token", access: userAccess{Superadmin: true}},
		"group": {expires: expires, token: "group-token", access: userAccess{Groups: []cameraGroup{{ID: "gudang"}}}},
	}}
	call := func(method, url, body, who, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+url, strings.NewReader(body))
		if who != "" {
			req.AddCookie(sessionCookie(who, 3600))
		}
		req.Header.Set("X-CCTV-Token", token)
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s: status %d, want %d", method, res.Code, want)
		}
		return res
	}
	read := func(res *httptest.ResponseRecorder) map[string]streamLinks {
		t.Helper()
		var data struct{ Sources map[string]streamLinks }
		if err := json.Unmarshal(res.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data.Sources
	}
	before := read(call("GET", "/api/share/garasi", "", "admin", "admin-token", 200))
	previous := app.web.grant("garasi-live", rec.relay.webKey("garasi", "live"))
	const route = "/api/share/garasi/rotate"
	const body = `{"source":"live"}`
	call("POST", route, body, "group", "group-token", 403)
	call("POST", route, body, "admin", "", 403)
	call("POST", "/api/share/does-not-exist/rotate", body, "admin", "admin-token", 404)
	after := read(call("POST", route, body, "admin", "admin-token", 200))
	if after["live"].WebRTC == before["live"].WebRTC || after["live"].MSE == before["live"].MSE ||
		after["live"].HLS == before["live"].HLS || after["live"].RTSP != before["live"].RTSP ||
		after["record"] != before["record"] || previous.ctx.Err() == nil {
		t.Fatal("Live key rotation did not revoke only Live web links and sessions")
	}
	call("GET", before["live"].WebRTC, "", "", "", 404)
	call("GET", before["live"].MSE, "", "", "", 404)
	call("GET", before["live"].HLS, "", "", "", 404)
	call("GET", after["live"].WebRTC, "", "", "", 200)
	call("GET", before["record"].WebRTC, "", "", "", 200)
	reopened, err := openCameraStore(state)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.db.Close()
	app.web, err = newWebStreams(ctx, nil, reopened)
	if err != nil {
		t.Fatal(err)
	}
	persisted := read(call("GET", "/api/share/garasi", "", "admin", "admin-token", 200))
	if persisted["live"] != after["live"] || persisted["record"] != before["record"] {
		t.Fatal("rotated key did not persist")
	}
	call("GET", before["live"].WebRTC, "", "", "", 404)
}

func TestDashboardStreamRequiresCameraAccessAndSessionToken(t *testing.T) {
	rec, err := newRecorder([]byte(`{"cameras":[{"id":"garasi","group":"gudang",
		"url":"rtsp://192.0.2.1/main","live_auto_start":true,"auto_start":true}]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec.relay = &streamRelay{secret: []byte("test secret"), local: "localhost:8554"}
	dir := t.TempDir()
	playlist := "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\nseg-1.m4s\n"
	if err := os.WriteFile(filepath.Join(dir, "index.m3u8"), []byte(playlist), 0600); err != nil {
		t.Fatal(err)
	}
	app := &application{rec: rec, web: &webStreams{ctx: context.Background(),
		hls: map[string]*hlsOutput{"garasi-live": {dir: dir}}}, sessions: map[string]session{
		"allowed": {expires: time.Now().Add(time.Hour), token: "test-session-token",
			access: userAccess{Groups: []cameraGroup{{ID: "gudang"}}}},
		"other": {expires: time.Now().Add(time.Hour), access: userAccess{Groups: []cameraGroup{{ID: "kantor"}}}},
		"admin": {expires: time.Now().Add(time.Hour), access: userAccess{Superadmin: true}},
	}}
	call := func(method, path, sessionID, token string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, nil)
		if sessionID != "" {
			req.AddCookie(sessionCookie(sessionID, 60))
		}
		req.Header.Set("X-CCTV-Token", token)
		result := httptest.NewRecorder()
		app.ServeHTTP(result, req)
		if result.Code != status {
			t.Fatalf("%s %s returned %d, expected %d", method, path, result.Code, status)
		}
		return result
	}
	const path = "/stream/garasi/index.m3u8"
	call("GET", path, "", "", 404)
	call("GET", path, "other", "", 404)
	call("GET", path+"?source=record", "admin", "", 404)
	if got := call("GET", path, "allowed", "", 200).Body.String(); got != playlist {
		t.Fatalf("dashboard playlist exposed or changed its paths: %q", got)
	}
	call("POST", "/stream/garasi/whep", "allowed", "", 403)
	call("POST", "/stream/garasi/whep", "allowed", "test-session-token", 503)
	rec.byID["garasi"].liveEnabled = false
	call("GET", path, "allowed", "", 409)
}
