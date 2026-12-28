package main

import (
	"context"
	"encoding/json"
	"image"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAISnapshotStorageRetentionAndGroupAccess(t *testing.T) {
	rec, err := newRecorder([]byte(`{"cameras":[{"id":"depan","group":"teras","url":"rtsp://192.0.2.1/camera"}]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := openCameraStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	manager := &aiManager{rec: rec, store: store, events: make(chan aiEvent, 1)}
	config := aiCameraSettings{Enabled: true, Days: 1, StorageMode: "custom", Disk: "default"}
	if err := validateAICamera(&config); err == nil {
		t.Fatal("enabled detection accepted an empty destination")
	}
	config.Folder = "ai/depan"
	if err := validateAICamera(&config); err != nil {
		t.Fatal(err)
	}
	if len(config.Classes) != 1 || config.Classes[0] != 0 {
		t.Fatal("expected person detection by default")
	}
	destination := rec.aiPlacement(rec.byID["depan"]).resolve(config)
	if err := manager.prepareStorage(destination); err != nil {
		t.Fatal(err)
	}
	job := &aiCameraJob{id: "depan", label: "depan", group: "teras", config: config, destination: destination}
	ctx := context.Background()
	if err := manager.saveEvent(ctx, job, aiDetection{Class: 0, Score: 0.9}, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	event := <-manager.events
	found := userAccess{Groups: []cameraGroup{{ID: "teras"}}}
	missing := userAccess{Groups: []cameraGroup{{ID: "lain"}}}
	for _, test := range []struct {
		access userAccess
		count  int
		code   int
	}{{found, 1, 200}, {missing, 0, 404}, {userAccess{Superadmin: true}, 1, 200}} {
		history := httptest.NewRecorder()
		manager.eventHistory(history, httptest.NewRequest("GET", "/api/ai/events", nil), test.access)
		var result struct{ Events []aiEvent }
		if err := json.Unmarshal(history.Body.Bytes(), &result); err != nil || len(result.Events) != test.count {
			t.Fatalf("history: %d events, expected %d, %v", len(result.Events), test.count, err)
		}
		snapshot := httptest.NewRecorder()
		manager.eventImage(snapshot, httptest.NewRequest("GET", event.Snapshot, nil), event.ID, test.access)
		if snapshot.Code != test.code {
			t.Fatalf("snapshot status %d, expected %d", snapshot.Code, test.code)
		}
	}
	config.Days = 2
	if err := store.saveAICamera(ctx, job.id, config); err != nil {
		t.Fatal(err)
	}
	var expiry int64
	if err := store.db.QueryRow("SELECT expires FROM ai_events WHERE id=?", event.ID).Scan(&expiry); err != nil || expiry != event.When+2*86400 {
		t.Fatalf("updated expiry %d, %v", expiry, err)
	}
	if _, err := store.db.Exec("UPDATE ai_events SET expires=?", time.Now().Unix()-2); err != nil {
		t.Fatal(err)
	}
	manager.expireEvents(ctx)
	path := filepath.Join(rec.storagePath(config.Disk), job.destination.directory, event.ID+".jpg")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expired JPEG remains: %v", err)
	}
}

func TestMotionRequiresChangeAcrossMultipleSamples(t *testing.T) {
	before, after := make([]uint8, 100), make([]uint8, 100)
	after[0] = 100
	if hasMotion(nil, after) || hasMotion(before, after) {
		t.Fatal("first frame or isolated pixel triggered motion")
	}
	for index := 0; index < 10; index++ {
		after[index] = 100
	}
	if !hasMotion(before, after) {
		t.Fatal("visible frame change should trigger inference")
	}
}

func TestAISnapshotFollowsCameraAndKeepsLegacyLocation(t *testing.T) {
	rec, err := newRecorder([]byte(`{"cameras":[{"id":"depan","label":"Pintu depan","folder":"rumah","url":"rtsp://192.0.2.1/camera"}]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	settings := aiCameraSettings{Enabled: true, Days: 7, Classes: []int{0, 2}}
	if err := validateAICamera(&settings); err != nil {
		t.Fatal(err)
	}
	camera := rec.byID["depan"]
	placement := rec.aiPlacement(camera)
	if destination := placement.resolve(settings); destination != (aiDestination{"default", "rumah/Pintu depan-deteksi"}) {
		t.Fatalf("unexpected destination: %+v", destination)
	}
	oldSettings := aiCameraSettings{Disk: "default", Folder: "khusus"}
	if destination := placement.resolve(oldSettings); destination.directory != "khusus/Pintu depan-deteksi" {
		t.Fatalf("unexpected custom destination: %+v", destination)
	}
	oldEvent := aiEvent{Camera: camera.ID, Folder: "khusus"}
	camera.output = filepath.Join(rec.root, "baru", "depan")
	if destination := rec.aiPlacement(camera).resolve(settings); destination.directory != "baru/Pintu depan-deteksi" {
		t.Fatalf("new destination did not follow camera placement: %+v", destination)
	}
	if oldEvent.snapshotDirectory() != "khusus/.maxsi-ai/depan" {
		t.Fatal("existing JPEG location changed")
	}
}

func TestAISystemSwitchPreservesCameraConfiguration(t *testing.T) {
	state := t.TempDir()
	store, err := openCameraStore(state)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	rec, err := newRecorder([]byte(`{"cameras":[{"id":"depan","url":"rtsp://192.0.2.1/camera"}]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager, err := newAIManager(ctx, rec, store, state)
	if err != nil {
		t.Fatal(err)
	}
	settings := aiCameraSettings{Enabled: true, Days: 7, Classes: []int{0}}
	if err := store.saveAICamera(ctx, "depan", settings); err != nil {
		t.Fatal(err)
	}
	jobContext, stopJob := context.WithCancel(ctx)
	defer stopJob()
	workerContext, stopWorker := context.WithCancel(ctx)
	defer stopWorker()
	manager.mu.Lock()
	manager.cameras["depan"] = settings
	manager.jobs["depan"] = &aiCameraJob{id: "depan", ctx: jobContext, cancel: stopJob}
	manager.worker = &aiProcess{cancel: stopWorker}
	manager.provider = "cpu"
	manager.mu.Unlock()

	request := httptest.NewRequest("PATCH", "/api/ai/system", strings.NewReader(`{"enabled":false}`))
	response := httptest.NewRecorder()
	manager.updateSystem(response, request)
	if response.Code != 200 {
		t.Fatalf("disable: %d %s", response.Code, response.Body.String())
	}
	if jobContext.Err() == nil || workerContext.Err() == nil {
		t.Fatal("disable did not cancel the capture and worker")
	}
	stored, cameras, err := store.loadAI()
	if err != nil || !stored.Paused || !cameras["depan"].Enabled || cameras["depan"].Days != 7 {
		t.Fatalf("persisted system/camera state is incorrect: %v", err)
	}
	manager.reconcile()
	if len(manager.jobs) != 0 || manager.worker != nil {
		t.Fatal("paused detection restarted work")
	}
	response = httptest.NewRecorder()
	manager.updateSettings(response, httptest.NewRequest("PATCH", "/api/ai/config", strings.NewReader(`{"backend":"cpu"}`)))
	stored, _, err = store.loadAI()
	if response.Code != 200 || err != nil || !stored.Paused || stored.Backend != "cpu" {
		t.Fatal("runtime settings update overwrote the saved pause")
	}
	response = httptest.NewRecorder()
	manager.updateSystem(response, httptest.NewRequest("PATCH", "/api/ai/system", strings.NewReader(`{"enabled":true}`)))
	stored, _, err = store.loadAI()
	if response.Code != 200 || err != nil || stored.Paused {
		t.Fatal("enable did not persist")
	}
}

func TestCameraStatusReportsConfiguredDetectionOutsideSchedule(t *testing.T) {
	rec, err := newRecorder([]byte(`{"cameras":[
		{"id":"scheduled","url":"rtsp://192.0.2.1/camera"},
		{"id":"disabled","url":"rtsp://192.0.2.2/camera"}
	]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	day := (time.Now().In(rec.tz).Weekday() + 3) % 7
	app := &application{rec: rec, ai: &aiManager{cameras: map[string]aiCameraSettings{
		"scheduled": {Enabled: true, Schedule: weeklySchedule{
			Enabled: true, Windows: []weeklyWindow{{Day: &day, From: "00:00", To: "00:00"}},
		}},
	}}}
	response := httptest.NewRecorder()
	app.status(response, "token", userAccess{Superadmin: true})
	var result struct{ Cameras []cameraStatus }
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Cameras) != 2 {
		t.Fatalf("expected two cameras, got %d", len(result.Cameras))
	}
	for _, camera := range result.Cameras {
		if camera.DetectionEnabled != (camera.ID == "scheduled") {
			t.Errorf("%s: detection enabled = %t", camera.ID, camera.DetectionEnabled)
		}
	}
}

func TestAIScheduleHonorsDailyHoursAndOvernight(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	monday, tuesday, sunday := time.Monday, time.Tuesday, time.Sunday
	schedule := weeklySchedule{Enabled: true, Windows: []weeklyWindow{
		{Day: &monday, From: "08:00", To: "10:00"},
		{Day: &tuesday, From: "00:00", To: "00:00"},
		{Day: &sunday, From: "22:00", To: "06:00"},
	}}
	if err := schedule.validate(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		date   string
		active bool
	}{
		{"2026-12-20T14:59:00Z", false},
		{"2026-12-20T15:00:00Z", true},
		{"2026-12-20T22:59:00Z", true},
		{"2026-12-20T23:00:00Z", false},
		{"2026-12-21T01:00:00Z", true},
		{"2026-12-21T03:00:00Z", false},
		{"2026-12-22T16:59:00Z", true},
		{"2026-12-22T17:00:00Z", false},
	} {
		now, err := time.Parse(time.RFC3339, test.date)
		if err != nil {
			t.Fatal(err)
		}
		if got := schedule.allows(now.In(zone)); got != test.active {
			t.Errorf("%s in %s: allowed=%v, want %v", test.date, zone, got, test.active)
		}
	}
	if !(weeklySchedule{}).allows(time.Now()) {
		t.Fatal("existing camera without a schedule must stay eligible at all times")
	}
	for _, invalid := range []weeklySchedule{
		{Enabled: true},
		{Enabled: true, Windows: []weeklyWindow{{From: "08:00", To: "09:00"}}},
		{Windows: []weeklyWindow{{Day: &monday, From: "8:00", To: "09:00"}}},
		{Windows: []weeklyWindow{{Day: &monday, From: "10:00", To: "10:00"}}},
		{Windows: []weeklyWindow{schedule.Windows[0], schedule.Windows[0]}},
	} {
		if invalid.validate() == nil {
			t.Errorf("invalid schedule accepted: %+v", invalid)
		}
	}
}
