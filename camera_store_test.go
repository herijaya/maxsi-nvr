package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAddCameraAndRememberPowerAcrossRestart(t *testing.T) {
	state, recordings := t.TempDir(), t.TempDir()
	store, err := openCameraStore(state)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(state, "cameras.sqlite"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("database should be readable only by its owner: %v", err)
	}
	rec, err := newRecorder([]byte("{}"), recordings)
	if err != nil {
		t.Fatal(err)
	}
	app := &application{
		rec: rec, store: store, defaultStorage: "default",
		live:     &liveViews{views: make(map[string]*view)},
		sessions: map[string]session{"test": {expires: time.Now().Add(time.Hour), token: "test-token", access: userAccess{Superadmin: true}}},
	}
	request := func(method, path, body, token string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "cctv_session", Value: "test"})
		req.Header.Set("X-CCTV-Token", token)
		result := httptest.NewRecorder()
		app.ServeHTTP(result, req)
		if result.Code != code {
			t.Fatalf("%s %s: got %d, want %d; %s", method, path, result.Code, code, result.Body.String())
		}
		return result
	}
	const recordURL = "rtsp://user:record-test-password@192.0.2.10:8554/main"
	const liveURL = "rtsps://user:live-test-password@192.0.2.10:8554/sub"
	const body = `{"name":"Pintu","url":"` + recordURL + `","live_url":"` + liveURL + `","storage":"default","folder":"rumah/depan","retention_days":7,"group":"Rumah Utama","live_order":3,
		"record_schedule":{"enabled":false,"windows":[{"day":1,"from":"22:00","to":"06:00"}]}}`
	request("POST", "/api/cameras", body, "", 403)
	request("POST", "/api/cameras", strings.Replace(body, `"retention_days":7`, `"retention_days":-1`, 1), "test-token", 400)
	request("POST", "/api/cameras", strings.Replace(body, "Rumah Utama", "all", 1), "test-token", 400)
	request("POST", "/api/cameras", strings.Replace(body, `"live_order":3`, `"live_order":-1`, 1), "test-token", 400)
	request("POST", "/api/cameras", strings.Replace(body, `"day":1`, `"day":8`, 1), "test-token", 400)
	request("POST", "/api/cameras", `{"name":"Pintu","url":"http://192.0.2.10"}`, "test-token", 400)
	request("POST", "/api/cameras", `{"name":"Pintu","url":"`+recordURL+`"}`, "test-token", 400)
	request("POST", "/api/cameras", `{"name":"Pintu","url":"`+recordURL+`","live_url":"`+recordURL+`"}`, "test-token", 400)
	added := request("POST", "/api/cameras", body, "test-token", 201)
	var camera struct{ ID string }
	if json.Unmarshal(added.Body.Bytes(), &camera) != nil || camera.ID == "" {
		t.Fatal("registered camera ID missing")
	}
	expectedDirectory := filepath.Join(recordings, "rumah", "depan", "Pintu")
	if stat, err := os.Stat(expectedDirectory); err != nil || !stat.IsDir() {
		t.Fatalf("parent and camera folder were not created: %v", err)
	}
	folders := request("GET", "/api/storage/default/folders?parent=rumah", "", "test-token", 200)
	if !strings.Contains(folders.Body.String(), "rumah/depan") {
		t.Fatalf("folder picker did not list created folder: %s", folders.Body.String())
	}
	request("GET", "/api/storage/default/folders?parent=../outside", "", "test-token", 400)
	request("GET", "/api/storage/default/folders?parent=belum-ada", "", "test-token", 404)
	if err := os.Symlink(t.TempDir(), filepath.Join(recordings, "tautan")); err != nil {
		t.Fatal(err)
	}
	request("GET", "/api/storage/default/folders?parent=tautan", "", "test-token", 403)
	request("POST", "/api/cameras", body, "test-token", 409)
	request("GET", "/api/live/"+camera.ID, "", "", 409)
	status := request("GET", "/api/status", "", "", 200).Body.String()
	if strings.Contains(added.Body.String()+status, "test-password") {
		t.Fatal("response exposed RTSP credentials")
	}
	if !strings.Contains(status, "Pintu-record") || !strings.Contains(status, "Pintu-live") ||
		!strings.Contains(status, `"live_order":3`) {
		t.Fatal("separate stream names or Live order are missing")
	}
	request("GET", "/api/cameras/"+camera.ID, "", "", 403)
	details := request("GET", "/api/cameras/"+camera.ID, "", "test-token", 200)
	var loaded cameraInput
	if details.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(details.Body.Bytes(), &loaded) != nil ||
		loaded.Name != "Pintu" || loaded.URL != recordURL || loaded.LiveURL != liveURL ||
		loaded.Storage != "default" || loaded.Folder == nil || *loaded.Folder != "rumah/depan" ||
		loaded.RetentionDays == nil || *loaded.RetentionDays != 7 ||
		loaded.Group == nil || *loaded.Group != "Rumah Utama" || loaded.LiveOrder == nil || *loaded.LiveOrder != 3 {
		t.Fatal("edit form did not receive the stored details through its protected endpoint")
	}

	restart := func(recording, live bool) {
		t.Helper()
		if err := app.store.db.Close(); err != nil {
			t.Fatal(err)
		}
		app.store, err = openCameraStore(state)
		if err != nil {
			t.Fatal(err)
		}
		app.rec, err = newRecorder([]byte("{}"), recordings)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.rec.restoreCameras(app.store, "default"); err != nil {
			t.Fatal(err)
		}
		saved := app.rec.byID[camera.ID]
		group, _ := cameraGroupID("rumah utama")
		if saved == nil || saved.enabled != recording || saved.liveEnabled != live ||
			saved.Group != group || saved.groupLabel != "Rumah Utama" {
			t.Fatalf("camera did not restore with recording=%t and live=%t", recording, live)
		}
		if saved.URL != recordURL || saved.LiveURL != liveURL || saved.output != expectedDirectory ||
			saved.RetentionDays != 7 || saved.liveOrder != 3 || len(saved.RecordSchedule.Windows) != 1 ||
			saved.RecordSchedule.Windows[0].From != "22:00" || saved.RecordSchedule.Enabled {
			t.Fatal("camera settings did not restore after restart")
		}
	}
	t.Cleanup(func() { _ = app.store.db.Close() })
	restart(false, false)
	request("POST", "/api/cameras/"+camera.ID+"/start", "", "test-token", 200)
	restart(true, false)
	request("POST", "/api/cameras/"+camera.ID+"/live-on", "", "test-token", 200)
	request("POST", "/api/cameras/"+camera.ID+"/stop", "", "test-token", 200)
	restart(false, true)
	request("POST", "/api/cameras/"+camera.ID+"/live-off", "", "test-token", 200)
	restart(false, false)

	saved := app.rec.byID[camera.ID]
	if err := os.MkdirAll(saved.output, 0700); err != nil {
		t.Fatal(err)
	}
	recording := filepath.Join(saved.output, "cctv-2026-12-26_12-00-00.mkv")
	if err := os.WriteFile(recording, []byte("rekaman lama"), 0600); err != nil {
		t.Fatal(err)
	}
	recordContext, cancelRecording := context.WithCancel(context.Background())
	defer cancelRecording()
	liveContext, cancelLive := context.WithCancel(context.Background())
	defer cancelLive()
	saved.cancel = cancelRecording
	app.live.views[camera.ID] = &view{ctx: liveContext, cancel: cancelLive}
	resource := "/api/cameras/" + camera.ID
	request("PATCH", resource, `{"name":"Pintu baru"}`, "", 403)
	request("PATCH", resource, `{"name":"Pintu baru","folder":"arsip/rumah","retention_days":14,"live_order":1}`, "test-token", 200)
	if saved.Label != "Pintu baru" || saved.URL != recordURL || saved.LiveURL != liveURL ||
		saved.output != filepath.Join(recordings, "arsip", "rumah", "Pintu baru") ||
		recordContext.Err() == nil || liveContext.Err() != nil {
		t.Fatal("renaming and changing folders should restart only recording")
	}
	recordContext, cancelNewRecording := context.WithCancel(context.Background())
	defer cancelNewRecording()
	saved.cancel = cancelNewRecording
	const editedLiveURL = "rtsp://192.0.2.10:8554/new-sub"
	request("PATCH", resource, `{"name":"Pintu baru","live_url":"`+editedLiveURL+`"}`, "test-token", 200)
	if saved.LiveURL != editedLiveURL || recordContext.Err() != nil || liveContext.Err() == nil {
		t.Fatal("changing Live must stop only the previous Live process")
	}
	details = request("GET", resource, "", "test-token", 200)
	if err := json.Unmarshal(details.Body.Bytes(), &loaded); err != nil ||
		loaded.Name != "Pintu baru" || loaded.URL != recordURL || loaded.LiveURL != editedLiveURL ||
		loaded.Folder == nil || *loaded.Folder != "arsip/rumah" ||
		loaded.RetentionDays == nil || *loaded.RetentionDays != 14 ||
		loaded.Group == nil || *loaded.Group != "Rumah Utama" || loaded.LiveOrder == nil || *loaded.LiveOrder != 1 ||
		loaded.RecordSchedule == nil || len(loaded.RecordSchedule.Windows) != 1 || loaded.RecordSchedule.Windows[0].To != "06:00" {
		t.Fatal("reopening edit did not return the latest saved details")
	}
	entries, err := app.store.list()
	if err != nil || len(entries) != 1 || entries[0].id != saved.ID ||
		entries[0].label != "Pintu baru" || entries[0].url != recordURL || entries[0].liveURL != editedLiveURL ||
		entries[0].storage != "default" || entries[0].folder != "arsip/rumah" || entries[0].retentionDays != 14 ||
		entries[0].groupLabel != "Rumah Utama" || entries[0].liveOrder != 1 {
		t.Fatalf("camera edit did not persist: %v", err)
	}
	request("PATCH", resource, `{"name":"Pintu baru","group":"","live_order":0}`, "test-token", 200)
	if saved.Group != "" || saved.groupLabel != "" || saved.liveOrder != 0 {
		t.Fatal("camera did not leave its group or return to automatic order")
	}
	nextLive, cancelNextLive := context.WithCancel(context.Background())
	defer cancelNextLive()
	app.live.views[camera.ID] = &view{ctx: nextLive, cancel: cancelNextLive}
	request("DELETE", "/api/cameras/"+camera.ID, "", "", 403)
	request("DELETE", "/api/cameras/"+camera.ID, "", "test-token", 200)
	request("GET", "/api/live/"+camera.ID, "", "", 404)
	if len(app.rec.cameras) != 0 || recordContext.Err() == nil || nextLive.Err() == nil {
		t.Fatal("deletion did not remove the camera or terminate its streams")
	}
	restored, err := newRecorder([]byte("{}"), recordings)
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.restoreCameras(app.store, "default"); err != nil || len(restored.cameras) != 0 {
		t.Fatalf("deleted camera was restored: %v", err)
	}
	if data, err := os.ReadFile(recording); err != nil || string(data) != "rekaman lama" {
		t.Fatalf("camera deletion changed an existing recording: %v", err)
	}
}

func TestCameraStoreMigratesExistingPowerState(t *testing.T) {
	directory := t.TempDir()
	old, err := sql.Open("sqlite", filepath.Join(directory, "cameras.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`CREATE TABLE cameras (
		id TEXT PRIMARY KEY, label TEXT UNIQUE COLLATE NOCASE,
		rtsp_url TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 0
	);
	INSERT INTO cameras VALUES ('pintu', 'Pintu', 'rtsp://192.0.2.10/stream', 1)`)
	_ = old.Close()
	if err != nil {
		t.Fatal(err)
	}
	store, err := openCameraStore(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	cameras, err := store.list()
	if err != nil || len(cameras) != 1 || !cameras[0].enabled || cameras[0].liveEnabled ||
		cameras[0].liveURL != "" || cameras[0].liveOrder != 0 {
		t.Fatalf("migration lost recording status or enabled Live: %v", err)
	}
	rec, err := newRecorder([]byte("{}"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.restoreCameras(store, "default"); err != nil {
		t.Fatal(err)
	}
	if c := rec.byID["pintu"]; c == nil || c.URL != c.LiveURL {
		t.Fatal("old camera did not retain its existing URL for Live")
	}
}
