package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

const backupLimit = 8 << 20

type runtimeConfig struct {
	Mode string `json:"mode"`
	Data string `json:"data"`
}

func readRuntimeConfig(path, mode string) (runtimeConfig, error) {
	data, err := os.ReadFile(path)
	if mode != "go2rtc" {
		mode = "manual"
	}
	return runtimeConfig{Mode: mode, Data: string(data)}, err
}

func (c runtimeConfig) digest() string {
	sum := sha256.Sum256([]byte(c.Mode + "\x00" + c.Data))
	return hex.EncodeToString(sum[:])
}

func (c runtimeConfig) recorder(root string) (*recorder, *discoveryConfig, string, error) {
	var rec *recorder
	var discovery *discoveryConfig
	var err error
	switch c.Mode {
	case "manual":
		rec, err = newRecorder([]byte(c.Data), root)
	case "go2rtc":
		discovery, err = loadDiscovery([]byte(c.Data))
		if err == nil {
			rec, err = newConfiguredRecorder(discovery.config, root)
		}
	default:
		err = errors.New("mode konfigurasi backup tidak valid")
	}
	if err != nil {
		return nil, nil, "", err
	}
	if discovery != nil {
		return rec, discovery, discovery.DefaultStorage, nil
	}
	for _, disk := range rec.cfg.Storages {
		if disk.Name == "default" {
			return rec, nil, disk.Name, nil
		}
	}
	return rec, nil, rec.cfg.Storages[0].Name, nil
}

func (s *cameraStore) restoredRuntime(original runtimeConfig) (runtimeConfig, string, error) {
	var restored runtimeConfig
	var digest, key string
	err := s.db.QueryRow(`SELECT mode, config_data, original_digest, relay_key FROM restored_configuration WHERE id = 1`).
		Scan(&restored.Mode, &restored.Data, &digest, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return original, "", nil
	}
	if err != nil {
		return original, "", err
	}
	if original.digest() != digest {
		return original, key, nil
	}
	return restored, key, nil
}

type backupCamera struct {
	cameraConfig
	LiveOrder int `json:"live_order"`
}

type backupAccount struct {
	userAccount
	Hash     string `json:"password_hash"`
	Revision int64  `json:"revision"`
}

type configBackup struct {
	Version   int                         `json:"version"`
	Config    runtimeConfig               `json:"configuration"`
	Cameras   []backupCamera              `json:"cameras"`
	Users     []backupAccount             `json:"users"`
	Policies  map[string]storagePolicy    `json:"storage_policies"`
	WebKeys   map[string]string           `json:"web_share_keys"`
	RelayKey  string                      `json:"relay_key"`
	AI        *aiSettings                 `json:"ai,omitempty"`
	AICameras map[string]aiCameraSettings `json:"ai_cameras,omitempty"`
}

func (a *application) collectBackup(ctx context.Context) (configBackup, error) {
	result := configBackup{Version: 1, Config: a.runtime, RelayKey: hex.EncodeToString(a.rec.relay.secret),
		Cameras: []backupCamera{}, Users: []backupAccount{}, WebKeys: make(map[string]string)}
	cameras, err := a.store.list()
	if err != nil {
		return result, err
	}
	for _, camera := range cameras {
		result.Cameras = append(result.Cameras, backupCamera{cameraConfig: cameraConfig{
			ID: camera.id, Label: camera.label, URL: camera.url, LiveURL: camera.liveURL, Storage: camera.storage,
			Folder: camera.folder, Group: camera.groupLabel, RetentionDays: camera.retentionDays, RecordSchedule: camera.recordSchedule,
		}, LiveOrder: camera.liveOrder})
	}
	for _, account := range a.users.list() {
		result.Users = append(result.Users, backupAccount{account, string(account.hash), account.revision})
	}
	result.Policies, err = a.store.storagePolicies()
	if err != nil {
		return result, err
	}
	ai, detection, err := a.store.loadAI()
	if err != nil {
		return result, err
	}
	result.AI, result.AICameras = &ai, detection
	rows, err := a.store.db.QueryContext(ctx, "SELECT route, share_key FROM web_share_keys")
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var route, key string
		if err := rows.Scan(&route, &key); err != nil {
			return result, err
		}
		result.WebKeys[route] = key
	}
	return result, rows.Err()
}

func validBackupKey(key string, size int) bool {
	decoded, err := hex.DecodeString(key)
	return err == nil && len(decoded) == size
}

func (b *configBackup) validate(root string) error {
	if b.Version != 1 || !validBackupKey(b.RelayKey, 32) {
		return errors.New("Versi backup atau kunci relay tidak valid")
	}
	rec, discovery, defaultStorage, err := b.Config.recorder(root)
	if err != nil {
		return err
	}
	for _, camera := range b.Cameras {
		if rec.byID[camera.ID] != nil || validateCameraName(camera.Label) != nil ||
			!validCameraURL(camera.URL) || (camera.LiveURL != "" && !validCameraURL(camera.LiveURL)) ||
			camera.LiveOrder < 0 || camera.LiveOrder > 1<<31-1 {
			return errors.New("Backup memuat kamera yang tidak valid atau duplikat")
		}
		item, err := rec.cameraFromStore(savedCamera{
			id: camera.ID, label: camera.Label, url: camera.URL, liveURL: camera.LiveURL,
			storage: camera.Storage, folder: camera.Folder, groupLabel: camera.Group,
			retentionDays: camera.RetentionDays, liveOrder: camera.LiveOrder, recordSchedule: camera.RecordSchedule,
		}, defaultStorage)
		if err != nil {
			return errors.New("Disk, grup, atau folder kamera di backup tidak valid")
		}
		destination, err := filepath.Rel(rec.storagePath(item.Storage), item.output)
		if err != nil || !filepath.IsLocal(destination) || rec.pointsToNamedDisk(item.Storage, destination) {
			return errors.New("Disk, grup, atau folder kamera di backup tidak valid")
		}
		for _, existing := range rec.cameras {
			if strings.EqualFold(existing.output, item.output) || strings.EqualFold(existing.Label, item.Label) {
				return errors.New("Backup memuat nama atau folder kamera duplikat")
			}
		}
		rec.registerCamera(item)
	}
	activeAdmin := false
	for _, user := range b.Users {
		cost, err := bcrypt.Cost([]byte(user.Hash))
		if err != nil || len(user.Hash) != 60 || cost > 14 || user.ID < 1 ||
			user.Revision < 1 || strings.TrimSpace(user.Username) == "" || (!user.Superadmin && len(user.Groups) == 0) {
			return errors.New("Backup memuat akun pengguna yang tidak valid")
		}
		for _, group := range user.Groups {
			if group.ID != "" && (!identifier.MatchString(group.ID) || group.ID == "all") {
				return errors.New("Backup memuat akses grup yang tidak valid")
			}
		}
		activeAdmin = activeAdmin || (user.Superadmin && !user.Disabled)
	}
	if !activeAdmin {
		return errors.New("Backup harus berisi minimal satu superadmin aktif")
	}
	for disk, rule := range b.Policies {
		if !identifier.MatchString(disk) || (rule.Start == 0 && rule.Stop != 0) ||
			(rule.Start != 0 && (rule.Start > 99 || rule.Stop < 1 || rule.Stop >= rule.Start)) {
			return errors.New("Backup memuat batas pemangkasan yang tidak valid")
		}
	}
	for route, key := range b.WebKeys {
		id, live := strings.CutSuffix(route, "-live")
		id, record := strings.CutSuffix(id, "-record")
		if !(live || record) || !identifier.MatchString(id) || !validBackupKey(key, 16) {
			return errors.New("Backup memuat kunci Bagikan yang tidak valid")
		}
	}

	if b.AI != nil {
		switch b.AI.Backend {
		case "auto", "cpu", "cuda", "openvino", "tensorrt":
		default:
			return errors.New("Backup memuat backend AI yang tidak valid")
		}
		if err := b.AI.MQTT.validate(); err != nil {
			return err
		}
	}
	for id, settings := range b.AICameras {
		if !identifier.MatchString(id) || validateAICamera(&settings) != nil {
			return errors.New("Backup memuat pengaturan deteksi kamera yang tidak valid")
		}
		settings.Enabled = false
		b.AICameras[id] = settings
	}

	// A restored system starts with all sources off, including file-configured and discovered cameras.
	if discovery != nil {
		for name, device := range discovery.Devices {
			device.AutoStart, device.LiveAutoStart = false, false
			discovery.Devices[name] = device
		}
		data, err := yaml.Marshal(discovery)
		b.Config.Data = string(data)
		return err
	}
	for i := range rec.cfg.Cameras {
		rec.cfg.Cameras[i].AutoStart, rec.cfg.Cameras[i].LiveAutoStart = false, false
	}
	data, err := json.Marshal(rec.cfg)
	b.Config.Data = string(data)
	return err
}

func (s *cameraStore) replaceConfiguration(ctx context.Context, b configBackup, originalDigest string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, query := range []string{"DELETE FROM cameras", "DELETE FROM users", "DELETE FROM saved_logins", "DELETE FROM storage_policies", "DELETE FROM web_share_keys", "DELETE FROM ai_settings", "DELETE FROM ai_cameras"} {
		if _, err := tx.ExecContext(ctx, query); err != nil {
			return err
		}
	}
	for _, camera := range b.Cameras {
		schedule, err := json.Marshal(camera.RecordSchedule)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cameras(id, label, rtsp_url, live_url, storage_name,
			recording_parent, retention_days, group_label, live_order, record_schedule) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			camera.ID, camera.Label, camera.URL, camera.LiveURL, camera.Storage, camera.Folder,
			camera.RetentionDays, camera.Group, camera.LiveOrder, string(schedule)); err != nil {
			return err
		}
	}
	for _, user := range b.Users {
		groups, err := json.Marshal(user.Groups)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO users(id, username, password_hash, superadmin, disabled, groups_json, revision)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, user.ID, user.Username, []byte(user.Hash), user.Superadmin, user.Disabled,
			string(groups), user.Revision); err != nil {
			return err
		}
	}
	for name, rule := range b.Policies {
		if _, err := tx.ExecContext(ctx, `INSERT INTO storage_policies(name, start_percent, stop_percent)
			VALUES (?, ?, ?)`, name, rule.Start, rule.Stop); err != nil {
			return err
		}
	}
	for route, key := range b.WebKeys {
		if _, err := tx.ExecContext(ctx, `INSERT INTO web_share_keys(route, share_key) VALUES (?, ?)`, route, key); err != nil {
			return err
		}
	}
	if b.AI != nil {
		data, err := json.Marshal(b.AI)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO ai_settings(id,data) VALUES(1,?)", string(data)); err != nil {
			return err
		}
	}
	for id, settings := range b.AICameras {
		settings.Enabled = false
		data, err := json.Marshal(settings)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO ai_cameras(camera,data) VALUES(?,?)", id, string(data)); err != nil {
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO restored_configuration(id,mode,config_data,original_digest,relay_key)
		VALUES (1,?,?,?,?) ON CONFLICT(id) DO UPDATE SET mode=excluded.mode, config_data=excluded.config_data,
		original_digest=excluded.original_digest, relay_key=excluded.relay_key`,
		b.Config.Mode, b.Config.Data, originalDigest, b.RelayKey); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *application) downloadBackup(w http.ResponseWriter, r *http.Request, current session) {
	if !current.access.Superadmin || !sessionTokenMatches(r, current) {
		sendJSON(w, 403, map[string]string{"error": "Backup hanya tersedia untuk superadmin"})
		return
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	if a.restoring {
		sendJSON(w, 503, map[string]string{"error": "Pemulihan sedang berlangsung"})
		return
	}
	backup, err := a.collectBackup(r.Context())
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Konfigurasi tidak dapat dibackup"})
		return
	}
	data, err := json.MarshalIndent(backup, "", "  ")
	if err != nil || len(data) > backupLimit {
		sendJSON(w, 500, map[string]string{"error": "Backup tidak dapat dibuat atau terlalu besar"})
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="maxsi-nvr-%s.json"`, time.Now().Format("20060102-150405")))
	sendFile(w, 200, "application/json", data)
}

func (a *application) restoreBackup(w http.ResponseWriter, r *http.Request) {
	if a.shutdown == nil {
		sendJSON(w, 503, map[string]string{"error": "Pemulihan konfigurasi belum tersedia"})
		return
	}
	var backup configBackup
	source := json.NewDecoder(http.MaxBytesReader(w, r.Body, backupLimit))
	source.DisallowUnknownFields()
	if source.Decode(&backup) != nil || source.Decode(new(any)) != io.EOF {
		sendJSON(w, 400, map[string]string{"error": "File backup tidak valid atau terlalu besar"})
		return
	}
	if err := backup.validate(a.rec.root); err != nil {
		sendJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	original, err := readRuntimeConfig(a.configPath, a.configMode)
	if err != nil {
		sendJSON(w, 409, map[string]string{"error": "File konfigurasi lokal tidak dapat dibaca"})
		return
	}
	if err := a.store.replaceConfiguration(r.Context(), backup, original.digest()); err != nil {
		sendJSON(w, 409, map[string]string{"error": "Backup tidak dapat dipulihkan. Konfigurasi lama masih tersimpan."})
		return
	}
	a.restoring = true
	sendJSON(w, 200, map[string]bool{"restarting": true})
	a.shutdown()
}
