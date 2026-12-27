package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBackupRestoreKeepsCredentialsAndConfiguration(t *testing.T) {
	ctx := context.Background()
	original := runtimeConfig{Mode: "manual", Data: `{"segment_seconds":900,"cameras":[
		{"id":"static","url":"rtsp://192.0.2.10/static","auto_start":true,"live_auto_start":true}]}`}
	rec, _, _, err := original.recorder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec.relay = &streamRelay{secret: make([]byte, 32)}
	source, err := openCameraStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer source.db.Close()
	users, err := loadUsers(source, "admin-asal", "backup-test-password")
	if err != nil {
		t.Fatal(err)
	}
	monday := time.Monday
	managed := savedCamera{id: "terdaftar", label: "Gudang", url: "rtsp://192.0.2.11/main", liveURL: "rtsp://192.0.2.11/sub",
		storage: "default", folder: "rumah/gudang", groupLabel: "Tim Gudang", retentionDays: 5, liveOrder: 3,
		recordSchedule: weeklySchedule{Enabled: true, Windows: []weeklyWindow{{Day: &monday, From: "22:00", To: "06:00"}}}}
	if err := source.add(ctx, managed); err != nil {
		t.Fatal(err)
	}
	if err := source.setEnabled(ctx, []string{managed.id}, false, true); err != nil {
		t.Fatal(err)
	}
	if err := source.saveStoragePolicy(ctx, "default", storagePolicy{88, 78}); err != nil {
		t.Fatal(err)
	}
	web, err := newWebStreams(ctx, nil, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := web.rotateKey(ctx, source, "terdaftar-live"); err != nil {
		t.Fatal(err)
	}
	app := &application{rec: rec, runtime: original, store: source, users: users}
	exported, err := app.collectBackup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(exported)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "backup-test-password") {
		t.Fatal("backup included a user's plaintext password")
	}
	var imported configBackup
	if err := json.Unmarshal(raw, &imported); err != nil {
		t.Fatal(err)
	}
	if err := imported.validate(rec.root); err != nil {
		t.Fatal(err)
	}
	target, err := openCameraStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer target.db.Close()
	if _, err := loadUsers(target, "admin-baru", "destination-password"); err != nil {
		t.Fatal(err)
	}
	host := runtimeConfig{Mode: "manual", Data: "{}"}
	if err := target.replaceConfiguration(ctx, imported, host.digest()); err != nil {
		t.Fatal(err)
	}
	runtime, key, err := target.restoredRuntime(host)
	if err != nil || key != exported.RelayKey {
		t.Fatalf("relay key did not restore: %v", err)
	}
	restored, _, defaultDisk, err := runtime.recorder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.restoreState(target, defaultDisk); err != nil {
		t.Fatal(err)
	}
	static, saved := restored.byID["static"], restored.byID[managed.id]
	if static.enabled || static.liveEnabled || saved.enabled || saved.liveEnabled {
		t.Fatal("restored cameras started automatically")
	}
	if saved.Label != managed.label || saved.URL != managed.url || saved.LiveURL != managed.liveURL ||
		saved.Folder != managed.folder || saved.groupLabel != managed.groupLabel ||
		saved.RetentionDays != managed.retentionDays || saved.liveOrder != managed.liveOrder ||
		!saved.RecordSchedule.Enabled || len(saved.RecordSchedule.Windows) != 1 || saved.RecordSchedule.Windows[0].To != "06:00" {
		t.Fatal("camera settings changed during the backup round trip")
	}
	disk := restored.storageConfigs()[0]
	if disk.Start != 88 || disk.Stop != 78 {
		t.Fatal("disk policy did not restore")
	}
	targetUsers, err := loadUsers(target, "ignored", "ignored")
	if err != nil {
		t.Fatal(err)
	}
	if access, ok := targetUsers.authenticate("admin-asal", "backup-test-password"); !ok || !access.Superadmin {
		t.Fatal("the original superadmin could not authenticate")
	}
	if _, ok := targetUsers.authenticate("admin-baru", "destination-password"); ok {
		t.Fatal("old destination accounts were not replaced")
	}
	targetWeb, err := newWebStreams(ctx, nil, target)
	if err != nil {
		t.Fatal(err)
	}
	if targetWeb.grant("terdaftar-live", "").key != exported.WebKeys["terdaftar-live"] {
		t.Fatal("rotated web key did not restore")
	}
	broken := imported
	broken.Users = append(broken.Users, broken.Users[0])
	if err := target.replaceConfiguration(ctx, broken, host.digest()); err == nil {
		t.Fatal("restore accepted duplicate accounts")
	}
	cameraRows, err := target.list()
	if err != nil || len(cameraRows) != 1 || cameraRows[0].id != managed.id {
		t.Fatal("failed restore did not preserve the previous state")
	}
}

func TestBackupDisablesDiscoveredSources(t *testing.T) {
	config := runtimeConfig{Mode: "go2rtc", Data: `storage:
  - name: default
go2rtc:
  api_url: http://192.0.2.10:1984
  rtsp_url: rtsp://192.0.2.10:8554
devices:
  pintu:
    auto_start: true
    live_auto_start: true
`}
	store, err := openCameraStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	users, err := loadUsers(store, "admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	admin := users.list()[0]
	backup := configBackup{Version: 1, Config: config, RelayKey: strings.Repeat("ab", 32),
		Users: []backupAccount{{admin, string(admin.hash), admin.revision}}}
	if err := backup.validate(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	_, discovered, _, err := backup.Config.recorder(t.TempDir())
	if err != nil || discovered.Devices["pintu"].AutoStart || discovered.Devices["pintu"].LiveAutoStart {
		t.Fatalf("discovered camera settings did not restore with both streams off: %v", err)
	}
}
