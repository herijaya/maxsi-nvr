package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

var errCameraNameTaken = errors.New("nama kamera sudah dipakai")

type savedCamera struct {
	id             string
	label          string
	url            string
	liveURL        string
	storage        string
	folder         string
	enabled        bool
	liveEnabled    bool
	retentionDays  int
	groupLabel     string
	liveOrder      int
	recordSchedule weeklySchedule
}

type cameraStore struct{ db *sql.DB }

func openCameraStore(directory string) (*cameraStore, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(directory, "cameras.sqlite")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := initStateSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &cameraStore{db: db}, nil
}

func initStateSchema(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS cameras (
		id TEXT PRIMARY KEY NOT NULL,
		label TEXT UNIQUE COLLATE NOCASE NOT NULL,
		rtsp_url TEXT NOT NULL,
		live_url TEXT NOT NULL DEFAULT '',
		storage_name TEXT NOT NULL DEFAULT '',
		recording_parent TEXT NOT NULL DEFAULT '',
		retention_days INTEGER NOT NULL DEFAULT 0 CHECK (retention_days BETWEEN 0 AND 3650),
		group_label TEXT NOT NULL DEFAULT '',
		live_order INTEGER NOT NULL DEFAULT 0 CHECK (live_order BETWEEN 0 AND 2147483647),
		record_schedule TEXT NOT NULL DEFAULT '{}',
		enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
		live_enabled INTEGER NOT NULL DEFAULT 0 CHECK (live_enabled IN (0, 1))
	)`); err != nil {
		return err
	}
	var hasLive, hasLiveURL bool
	if err := tx.QueryRow(`SELECT
		EXISTS (SELECT 1 FROM pragma_table_info('cameras') WHERE name = 'live_enabled'),
		EXISTS (SELECT 1 FROM pragma_table_info('cameras') WHERE name = 'live_url')
	`).Scan(&hasLive, &hasLiveURL); err != nil {
		return err
	}
	if !hasLive {
		if _, err := tx.Exec(`ALTER TABLE cameras ADD COLUMN live_enabled INTEGER NOT NULL
			DEFAULT 0 CHECK (live_enabled IN (0, 1))`); err != nil {
			return err
		}
	}
	if !hasLiveURL {
		if _, err := tx.Exec(`ALTER TABLE cameras ADD COLUMN live_url TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	for _, column := range []struct{ name, migration string }{
		{"storage_name", "ALTER TABLE cameras ADD COLUMN storage_name TEXT NOT NULL DEFAULT ''"},
		{"recording_parent", "ALTER TABLE cameras ADD COLUMN recording_parent TEXT NOT NULL DEFAULT ''"},
		{"retention_days", "ALTER TABLE cameras ADD COLUMN retention_days INTEGER NOT NULL DEFAULT 0 CHECK (retention_days BETWEEN 0 AND 3650)"},
		{"group_label", "ALTER TABLE cameras ADD COLUMN group_label TEXT NOT NULL DEFAULT ''"},
		{"live_order", "ALTER TABLE cameras ADD COLUMN live_order INTEGER NOT NULL DEFAULT 0 CHECK (live_order BETWEEN 0 AND 2147483647)"},
		{"record_schedule", "ALTER TABLE cameras ADD COLUMN record_schedule TEXT NOT NULL DEFAULT '{}'"},
	} {
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS (SELECT 1 FROM pragma_table_info('cameras') WHERE name = ?)",
			column.name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec(column.migration); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS storage_policies (
		name TEXT PRIMARY KEY NOT NULL,
		start_percent INTEGER NOT NULL,
		stop_percent INTEGER NOT NULL,
		CHECK ((start_percent = 0 AND stop_percent = 0)
			OR (start_percent BETWEEN 2 AND 99 AND stop_percent BETWEEN 1 AND start_percent - 1))
	)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS web_share_keys (
		route TEXT PRIMARY KEY NOT NULL,
		share_key TEXT NOT NULL
	)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS restored_configuration (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		mode TEXT NOT NULL,
		config_data TEXT NOT NULL,
		original_digest TEXT NOT NULL,
		relay_key TEXT NOT NULL
	)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS saved_logins (
		digest BLOB PRIMARY KEY NOT NULL, user_id INTEGER NOT NULL, revision INTEGER NOT NULL, expires INTEGER NOT NULL
	)`); err != nil {
		return err
	}

	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS telegram_settings (
		id INTEGER PRIMARY KEY CHECK (id=1), data TEXT NOT NULL
	)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS home_assistant_settings (
		id INTEGER PRIMARY KEY CHECK (id=1), enabled INTEGER NOT NULL, origin TEXT NOT NULL
	)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS home_assistant_access (
		id INTEGER PRIMARY KEY CHECK (id=1), access_key TEXT NOT NULL
	)`); err != nil {
		return err
	}
	if err := initAISchema(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *cameraStore) list() ([]savedCamera, error) {
	rows, err := s.db.Query(`SELECT id, label, rtsp_url, live_url, enabled, live_enabled,
		storage_name, recording_parent, retention_days, group_label, live_order, record_schedule FROM cameras ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cameras []savedCamera
	for rows.Next() {
		var camera savedCamera
		var schedule string
		if err := rows.Scan(&camera.id, &camera.label, &camera.url, &camera.liveURL, &camera.enabled,
			&camera.liveEnabled, &camera.storage, &camera.folder, &camera.retentionDays, &camera.groupLabel, &camera.liveOrder, &schedule); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(schedule), &camera.recordSchedule); err != nil {
			return nil, err
		}
		cameras = append(cameras, camera)
	}
	return cameras, rows.Err()
}

func (s *cameraStore) add(ctx context.Context, camera savedCamera) error {
	schedule, err := json.Marshal(camera.recordSchedule)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO cameras(id, label, rtsp_url, live_url,
		storage_name, recording_parent, retention_days, group_label, live_order, record_schedule)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(label) DO NOTHING`,
		camera.id, camera.label, camera.url, camera.liveURL, camera.storage, camera.folder, camera.retentionDays, camera.groupLabel, camera.liveOrder, string(schedule))
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return errCameraNameTaken
	}
	return err
}

func (s *cameraStore) delete(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM cameras WHERE id = ?", id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM ai_cameras WHERE camera = ?", id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *cameraStore) update(ctx context.Context, camera savedCamera) error {
	schedule, err := json.Marshal(camera.recordSchedule)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE cameras SET label = ?, rtsp_url = ?, live_url = ?,
		storage_name = ?, recording_parent = ?, retention_days = ?, group_label = ?, live_order = ?, record_schedule = ? WHERE id = ?`,
		camera.label, camera.url, camera.liveURL, camera.storage, camera.folder, camera.retentionDays, camera.groupLabel, camera.liveOrder, string(schedule), camera.id)
	return err
}

func (s *cameraStore) setEnabled(ctx context.Context, ids []string, live, enabled bool) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := "UPDATE cameras SET enabled = ? WHERE id = ?"
	if live {
		query = "UPDATE cameras SET live_enabled = ? WHERE id = ?"
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, query, enabled, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func validateCameraInput(name, recordURL, liveURL string) error {
	if err := validateCameraName(name); err != nil {
		return err
	}
	if !validCameraURL(recordURL) {
		return errors.New("URL Record harus diawali rtsp:// atau rtsps://")
	}
	if !validCameraURL(liveURL) {
		return errors.New("URL Live harus diawali rtsp:// atau rtsps://")
	}
	if recordURL == liveURL {
		return errors.New("URL Record dan Live harus berbeda")
	}
	return nil
}

func validateCameraName(name string) error {
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsFunc(name, unicode.IsControl) {
		return errors.New("Nama kamera harus berisi 1–80 karakter")
	}
	return nil
}

func validCameraURL(address string) bool {
	parsed, err := url.Parse(address)
	return err == nil && len(address) <= 2048 && parsed.Hostname() != "" && parsed.Fragment == "" &&
		(parsed.Scheme == "rtsp" || parsed.Scheme == "rtsps") && !strings.ContainsFunc(address, unicode.IsControl)
}

func cameraGroupID(label string) (string, error) {
	if label == "" {
		return "", nil
	}
	if utf8.RuneCountInString(label) > 50 || strings.ContainsFunc(label, unicode.IsControl) {
		return "", errors.New("Nama grup harus 1–50 karakter")
	}
	id := discoveredID(strings.ToLower(strings.Join(strings.Fields(label), " ")))
	if id == "all" {
		return "", errors.New("Nama grup all sudah dipakai untuk semua kamera")
	}
	return id, nil
}

func (r *recorder) cameraFromStore(saved savedCamera, storage string) (*camera, error) {
	if saved.storage != "" {
		storage = saved.storage
	}
	group, err := cameraGroupID(saved.groupLabel)
	if err != nil {
		return nil, err
	}
	cfg := r.cfg
	cfg.Cameras = []cameraConfig{{
		ID: saved.id, Label: saved.label, URL: saved.url, Storage: storage, AutoStart: saved.enabled,
		LiveURL: saved.liveURL, LiveAutoStart: saved.liveEnabled, RetentionDays: saved.retentionDays, Group: group,
		RecordSchedule: saved.recordSchedule,
	}}
	validated, err := newConfiguredRecorder(cfg, r.root)
	if err != nil {
		return nil, err
	}
	camera := validated.cameras[0]
	camera.managed = true
	camera.groupLabel = saved.groupLabel
	camera.liveOrder = saved.liveOrder
	if saved.storage != "" {
		folder, err := recordingParent(saved.folder)
		if err != nil {
			return nil, err
		}
		camera.namedDirectory = true
		camera.Folder = folder
		camera.root = filepath.Join(camera.root, folder)
		camera.output = filepath.Join(camera.root, cameraDirectoryName(camera.Label))
	}
	return camera, nil
}

func (r *recorder) registerCamera(camera *camera) {
	r.byID[camera.ID] = camera
	r.cameras = append(r.cameras, camera)
}

func (r *recorder) restoreCameras(store *cameraStore, storage string) error {
	saved, err := store.list()
	if err != nil {
		return err
	}
	for _, entry := range saved {
		if r.byID[entry.id] != nil {
			return fmt.Errorf("ID kamera %s sudah dipakai", entry.id)
		}
		camera, err := r.cameraFromStore(entry, storage)
		if err != nil {
			return err
		}
		r.registerCamera(camera)
	}
	return nil
}
