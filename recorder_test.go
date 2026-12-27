package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecordRetryCycle(t *testing.T) {
	var camera camera
	now := time.Now()
	checkDelay := func(want time.Duration) {
		t.Helper()
		if delay := camera.retry.Sub(now); delay != want {
			t.Fatalf("retry after %v, want %v", delay, want)
		}
	}
	for _, minutes := range []int{1, 2, 3, 5, 10, 15, 30, 45, 60, 1, 2} {
		camera.scheduleRecordRetry(now, 10*time.Second)
		checkDelay(time.Duration(minutes) * time.Minute)
	}
	camera.scheduleRecordRetry(now, time.Minute)
	checkDelay(time.Minute)
	camera.scheduleRecordRetry(now, 0)
	camera.resetRecordRetry()
	if !camera.retry.IsZero() {
		t.Fatal("reset left a pending retry")
	}
	camera.scheduleRecordRetry(now, 0)
	checkDelay(time.Minute)
}

func TestWeeklyRecordingScheduleGatesTheRecordRelay(t *testing.T) {
	rec, err := newRecorder([]byte(`{"timezone":"Asia/Jakarta","cameras":[
		{"id":"pintu","url":"rtsp://192.0.2.1/main","auto_start":true,"live_auto_start":true,
		 "record_schedule":{"enabled":true,"windows":[{"day":1,"from":"22:00","to":"06:00"}]}}]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec.relay = &streamRelay{routes: make(map[string]string)}
	camera := rec.byID["pintu"]
	ctx, stop := context.WithCancel(context.Background())
	stop() // The test checks scheduling and relay state without launching FFmpeg.
	check := func(value string, wantRecord bool) {
		t.Helper()
		at, err := time.Parse(time.RFC3339, value)
		if err != nil {
			t.Fatal(err)
		}
		rec.tick(ctx, at)
		if (rec.relay.routes["pintu-record"] != "") != wantRecord || rec.relay.routes["pintu-live"] == "" {
			t.Fatalf("unexpected recording or live route at %s", value)
		}
	}
	check("2026-01-05T14:59:00Z", false) // Monday 21:59 WIB.
	camera.retry = time.Now().Add(time.Hour)
	check("2026-01-05T15:00:00Z", true)
	if !camera.retry.IsZero() {
		t.Fatal("the next recording window did not clear the previous retry")
	}
	check("2026-01-05T22:59:00Z", true) // Tuesday 05:59 WIB.
	canceled := false
	camera.cancel = func() { canceled = true }
	check("2026-01-05T23:00:00Z", false)
	if !canceled {
		t.Fatal("recording was not stopped at the end of the window")
	}
	camera.enabled = false
	check("2026-01-12T15:00:00Z", false)
}

func TestRetentionScopeAndDiskLimit(t *testing.T) {
	r, err := newRecorder([]byte(`{"prune_start_percent":85,"prune_stop_percent":80,"cameras":[
		{"id":"pintu","url":"rtsp://192.0.2.1/main","retention_days":7},
		{"id":"garasi","url":"rtsp://192.0.2.1/main","retention_days":7},
		{"id":"taman","url":"rtsp://192.0.2.1/main"}
	]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r.byID["garasi"].process = &exec.Cmd{}
	old, recent := time.Now().Add(-8*24*time.Hour), time.Now().Add(-24*time.Hour)
	makeRecording := func(id, name string, timestamp time.Time) string {
		t.Helper()
		directory := r.byID[id].output
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, timestamp, timestamp); err != nil {
			t.Fatal(err)
		}
		return path
	}
	expired := makeRecording("pintu", "cctv-2026-12-18_12-00-00-12345678.mkv", old)
	kept := []string{
		makeRecording("pintu", "cctv-2026-12-25_12-00-00-23456789.mkv", recent),
		makeRecording("pintu", "pintu_2026-12-18_12-00-00.mkv", old),
		makeRecording("pintu", "dokumen.txt", old),
		makeRecording("garasi", "cctv-2026-12-18_12-00-00-34567890.mkv", old),
		makeRecording("taman", "cctv-2026-12-18_12-00-00-45678901.mkv", old),
	}
	if err := r.prune(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(expired); err != nil {
		t.Fatal("dry-run touched a recording")
	}
	if err := r.prune(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatal("expired recording was not removed")
	}
	for _, path := range kept {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("out-of-scope recording changed: %v", err)
		}
	}
	disk := diskUsage{Name: "default", Total: 1000, Limit: 85, Target: 80}
	for _, tc := range []struct {
		used     uint64
		readOnly bool
		active   bool
	}{
		{849, false, false},
		{850, true, true},
		{849, false, false},
		{850, false, true},
		{830, false, true},
		{800, false, false},
		{830, false, false},
	} {
		disk.Used = tc.used
		if r.storagePruning(disk, tc.readOnly) != tc.active {
			t.Fatalf("unexpected pruning state at %d/1000 (dry run: %t)", tc.used, tc.readOnly)
		}
	}
}

func TestRecordingStatusIncludesLegacyCameraName(t *testing.T) {
	c := &camera{cameraConfig: cameraConfig{ID: "kamera-1234567890abcdef", Label: "kamera contoh"}, output: t.TempDir()}
	const legacy = "kamera contoh_2026-12-27_11-44-26.mkv"
	const native = "cctv-2026-12-27_12-00-00-12345678.mkv"
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(c.output, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(legacy)
	write("another-camera_2026-12-28_11-44-26.mkv")
	write(c.ID + "_2026-12-27_11-43-00.mkv")
	if err := os.Symlink(legacy, filepath.Join(c.output, "kamera contoh_2026-12-28_12-00-00.mkv")); err != nil {
		t.Fatal(err)
	}
	if last, recording := c.recordingStatus(); last != legacy || recording {
		t.Fatalf("recordingStatus() = (%q, %t), want legacy recording", last, recording)
	}
	if files := recordings(c, false); len(files) != 0 {
		t.Fatalf("legacy files unexpectedly eligible: %v", files)
	}
	legacyNames := map[string]bool{legacy: true, c.ID + "_2026-12-27_11-43-00.mkv": true}
	files := recordings(c, true)
	if len(files) != len(legacyNames) {
		t.Fatalf("expected both legacy naming formats: %v", files)
	}
	for _, file := range files {
		if !legacyNames[file.name] || file.own {
			t.Fatalf("unexpected legacy candidate: %v", file)
		}
	}
	write(native)
	c.suffix, c.process = "12345678", &exec.Cmd{}
	if last, recording := c.recordingStatus(); last != native || !recording {
		t.Fatalf("recordingStatus() = (%q, %t), want active native recording", last, recording)
	}
}

func TestCameraConnectionUsesObservedStreamHealth(t *testing.T) {
	rec, err := newRecorder([]byte(`{"cameras":[
		{"id":"off","url":"rtsp://192.0.2.1/main"},
		{"id":"scheduled","url":"rtsp://192.0.2.1/main","auto_start":true},
		{"id":"failed-record","url":"rtsp://192.0.2.1/main","auto_start":true},
		{"id":"failed-live","url":"rtsp://192.0.2.1/main","live_auto_start":true},
		{"id":"live-working","url":"rtsp://192.0.2.1/main","auto_start":true,"live_auto_start":true},
		{"id":"removed-source","url":"rtsp://192.0.2.1/main"},
		{"id":"live-idle","url":"rtsp://192.0.2.1/main","live_auto_start":true}
	]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec.byID["off"].recordFailed = true
	rec.byID["scheduled"].scheduled, rec.byID["scheduled"].recordFailed = true, true
	rec.byID["failed-record"].recordFailed = true
	rec.byID["live-working"].recordFailed = true
	rec.byID["removed-source"].unavailable = true
	now := time.Now()
	app := &application{rec: rec, live: &liveViews{views: map[string]*view{
		"failed-live":  {requested: now, failed: true},
		"live-working": {requested: now, frame: []byte{0xff, 0xd8}},
		"live-idle":    {requested: now.Add(-time.Minute), failed: true},
	}}}
	response := httptest.NewRecorder()
	app.status(response, "token", userAccess{Superadmin: true})
	var state struct{ Cameras []cameraStatus }
	if err := json.Unmarshal(response.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"off": "stopped", "scheduled": "stopped", "failed-record": "offline", "failed-live": "offline",
		"live-working": "online", "removed-source": "offline", "live-idle": "pending",
	}
	for _, camera := range state.Cameras {
		connection := want[camera.ID]
		if camera.Connection != connection || camera.Offline != (connection == "offline") {
			t.Errorf("%s: connection=%s, offline=%t, want connection=%s", camera.ID, camera.Connection, camera.Offline, connection)
		}
	}
}

func TestConfigureStoragePolicy(t *testing.T) {
	const fixture = `{"storage":[{"name":"default","prune_start_percent":85,"prune_stop_percent":80}]}`
	root, state := t.TempDir(), t.TempDir()
	rec, err := newRecorder([]byte(fixture), root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := openCameraStore(state)
	if err != nil {
		t.Fatal(err)
	}
	app := &application{rec: rec, store: store,
		sessions: map[string]session{"test": {expires: time.Now().Add(time.Hour), token: "token", access: userAccess{Superadmin: true}}}}
	t.Cleanup(func() { _ = app.store.db.Close() })
	request := func(path, body, token string, status int) {
		t.Helper()
		req := httptest.NewRequest("PATCH", "http://localhost"+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "cctv_session", Value: "test"})
		req.Header.Set("X-CCTV-Token", token)
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s: got %d, want %d", path, response.Code, status)
		}
	}
	const endpoint = "/api/storage/default/policy"
	request(endpoint, `{"start":90,"stop":82}`, "", 403)
	request(endpoint, `{"start":85,"stop":85}`, "token", 400)
	request(endpoint, `{"start":100,"stop":85}`, "token", 400)
	request("/api/storage/missing/policy", `{"start":90,"stop":82}`, "token", 404)
	request(endpoint, `{"start":90,"stop":82}`, "token", 200)
	if disk := rec.storageConfigs()[0]; disk.Start != 90 || disk.Stop != 82 {
		t.Fatal("new policy did not apply immediately")
	}
	if rec.storagePruning(diskUsage{Name: "default", Used: 86, Total: 100, Limit: 85, Target: 80}, false) {
		t.Fatal("obsolete pruning policy can still start pruning")
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	app.store, err = openCameraStore(state)
	if err != nil {
		t.Fatal(err)
	}
	app.rec, err = newRecorder([]byte(fixture), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.rec.restoreState(app.store, "default"); err != nil {
		t.Fatal(err)
	}
	if disk := app.rec.storageConfigs()[0]; disk.Start != 90 || disk.Stop != 82 {
		t.Fatal("storage policy was not restored")
	}
	request(endpoint, `{"start":0,"stop":82}`, "token", 200)
	if disk := app.rec.storageConfigs()[0]; disk.Start != 0 || disk.Stop != 0 {
		t.Fatal("capacity pruning did not turn off")
	}
}

const testConfig = `{
  "timezone":"Asia/Jakarta",
  "storage":[{"name":"default"},{"name":"arsip","prune_start_percent":85,"prune_stop_percent":80}],
  "cameras":[{"id":"pintu","group":"toko","storage":"arsip","folder":"depan",
    "url":"rtsp://user:secret@192.0.2.10/main","live_url":"rtsp://user:secret@192.0.2.10/sub",
    "off_hours":[{"from":"18:30","to":"07:00"},{"from":"12:00","to":"13:00"}]}]
}`

func TestScheduleAndStorageMapping(t *testing.T) {
	root := t.TempDir()
	rec, err := newRecorder([]byte(testConfig), root)
	if err != nil {
		t.Fatal(err)
	}
	camera := rec.byID["pintu"]
	if camera.enabled {
		t.Fatal("camera without auto_start should stay off")
	}
	if camera.output != root+"/arsip/depan/pintu" || rec.storageMounted("arsip") {
		t.Fatalf("unexpected disk mapping: %s", camera.output)
	}
	for _, tc := range []struct {
		clock string
		off   bool
	}{{"00:00", true}, {"06:59", true}, {"07:00", false}, {"12:00", true}, {"13:00", false}, {"18:29", false}, {"18:30", true}} {
		now, _ := time.ParseInLocation("15:04", tc.clock, rec.tz)
		if camera.isScheduledOff(now) != tc.off {
			t.Errorf("unexpected schedule at %s", tc.clock)
		}
	}
}

func TestAuthenticatedCameraControl(t *testing.T) {
	rec, err := newRecorder([]byte(testConfig), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := openCameraStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	users, err := loadUsers(store, "admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	rec.relay = &streamRelay{local: "127.0.0.1:8554", routes: make(map[string]string)}
	app := &application{rec: rec, live: &liveViews{ctx: context.Background(), views: make(map[string]*view)},
		sessions: make(map[string]session), users: users}
	var cookie *http.Cookie
	call := func(method, path, body, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		if cookie != nil {
			request.AddCookie(cookie)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-CCTV-Token", token)
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, response.Code, want)
		}
		return response
	}
	call("GET", "/api/live/pintu", "", "", 401)
	call("POST", "/api/login", `{"username":"admin","password":"wrong"}`, "", 401)
	login := call("POST", "/api/login", `{"username":"admin","password":"admin"}`, "", 200)
	cookie = login.Result().Cookies()[0]
	status := call("GET", "/api/status", "", "", 200)
	if strings.Contains(status.Body.String(), "rtsp://") || strings.Contains(status.Body.String(), "secret") {
		t.Fatal("status exposed credentials")
	}
	var result struct{ Token string }
	if err := json.Unmarshal(status.Body.Bytes(), &result); err != nil || result.Token == "" {
		t.Fatal("missing session token")
	}
	call("POST", "/api/cameras/pintu/stop", "", "", 403)
	call("DELETE", "/api/cameras/pintu", "", result.Token, 403)
	call("PATCH", "/api/cameras/pintu", `{"name":"Pintu baru"}`, result.Token, 403)
	call("GET", "/api/cameras/pintu", "", result.Token, 403)
	call("POST", "/api/groups/all/start", "", result.Token, 404)
	call("POST", "/api/groups/toko/start", "", result.Token, 404)
	if rec.byID["pintu"].enabled {
		t.Fatal("bulk action changed recording state")
	}
	call("POST", "/api/cameras/pintu/start", "", result.Token, 200)
	if !rec.byID["pintu"].enabled || rec.byID["pintu"].liveEnabled {
		t.Fatal("record start changed the wrong power state")
	}
	call("GET", "/api/live/pintu", "", "", 409)
	call("POST", "/api/cameras/pintu/live-on", "", result.Token, 200)
	liveContext, cancelLive := context.WithCancel(context.Background())
	defer cancelLive()
	recordingContext, cancelRecording := context.WithCancel(context.Background())
	defer cancelRecording()
	activeView := &view{ctx: liveContext, cancel: cancelLive}
	app.live.views["pintu"] = activeView
	rec.byID["pintu"].cancel = cancelRecording
	call("GET", "/api/live/pintu", "", "", 204)
	call("POST", "/api/groups/all/stop", "", result.Token, 404)
	call("POST", "/api/groups/all/restart", "", result.Token, 404)
	if !rec.byID["pintu"].enabled || recordingContext.Err() != nil {
		t.Fatal("bulk stop or restart affected an active recording")
	}
	call("POST", "/api/cameras/pintu/stop", "", result.Token, 200)
	if rec.byID["pintu"].enabled {
		t.Fatal("stop left camera enabled")
	}
	if liveContext.Err() != nil || recordingContext.Err() == nil {
		t.Fatal("record OFF must stop recording and leave Live running")
	}
	call("GET", "/api/live/pintu", "", "", 204)
	call("POST", "/api/cameras/pintu/restart", "", result.Token, 200)
	if rec.byID["pintu"].enabled {
		t.Fatal("OFF recording became active again without ON")
	}
	call("POST", "/api/cameras/pintu/start", "", result.Token, 200)
	resumedRecording, cancelResumed := context.WithCancel(context.Background())
	defer cancelResumed()
	rec.byID["pintu"].cancel = cancelResumed
	call("POST", "/api/cameras/pintu/live-off", "", result.Token, 200)
	if liveContext.Err() == nil || resumedRecording.Err() != nil || !rec.byID["pintu"].enabled {
		t.Fatal("Live OFF must stop Live and leave recording running")
	}
	call("GET", "/api/live/pintu", "", "", 409)
	call("POST", "/api/logout", "", result.Token, 200)
	call("GET", "/api/status", "", "", 401)
}

func TestLANProxyTrustsPeerAddress(t *testing.T) {
	const bind = "192.0.2.8:49180"
	handler := restrictLAN(bind, netip.MustParseAddr("192.0.2.10"),
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	for _, tc := range []struct {
		peer string
		host string
		code int
	}{
		{"192.0.2.10:50000", bind, 200},
		{"192.0.2.9:50000", bind, 403},
		{"192.0.2.10:50000", "other.example", 403},
	} {
		request := httptest.NewRequest("GET", "http://"+tc.host+"/", nil)
		request.RemoteAddr = tc.peer
		request.Header.Set("X-Forwarded-For", "192.0.2.10")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.code {
			t.Errorf("peer %s and host %s: got %d, want %d", tc.peer, tc.host, response.Code, tc.code)
		}
	}
}
