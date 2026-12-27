package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var aiEventID = regexp.MustCompile(`^[0-9a-f]{32}$`)

var aiClasses = map[int]string{0: "Manusia", 1: "Sepeda", 2: "Mobil", 3: "Motor", 5: "Bus", 7: "Truk", 15: "Kucing", 16: "Anjing"}

type aiCameraSettings struct {
	Schedule    aiSchedule `json:"schedule"`
	Enabled     bool       `json:"enabled"`
	StorageMode string     `json:"storage_mode"`
	Disk        string     `json:"disk"`
	Folder      string     `json:"folder"`
	Days        int        `json:"days"`
	Classes     []int      `json:"classes"`
}

type aiSchedule struct {
	Enabled bool       `json:"enabled"`
	Windows []aiWindow `json:"windows"`
}

type aiWindow struct {
	Day  *time.Weekday `json:"day"`
	From string        `json:"from"`
	To   string        `json:"to"`
}

func (s aiSchedule) validate() error {
	if s.Enabled && len(s.Windows) == 0 {
		return errors.New("Pilih minimal satu hari untuk jadwal deteksi")
	}
	days := make(map[time.Weekday]bool)
	for _, window := range s.Windows {
		if window.Day == nil || *window.Day < time.Sunday || *window.Day > time.Saturday || days[*window.Day] {
			return errors.New("Pilih satu jadwal untuk setiap hari")
		}
		days[*window.Day] = true
		for _, value := range []string{window.From, window.To} {
			clock, err := time.Parse("15:04", value)
			if err != nil || clock.Format("15:04") != value {
				return errors.New("Isi jam mulai dan selesai yang valid")
			}
		}
		if window.From == window.To && window.From != "00:00" {
			return errors.New("Jam mulai dan selesai harus berbeda, atau keduanya 00:00 untuk sepanjang hari")
		}
	}
	return nil
}

func (s aiSchedule) allows(now time.Time) bool {
	if !s.Enabled {
		return true
	}
	day, clock := now.Weekday(), now.Format("15:04")
	for _, window := range s.Windows {
		if window.Day == nil {
			continue
		}
		if *window.Day == day {
			switch {
			case window.From == window.To && window.From == "00:00":
				return true
			case window.From < window.To && clock >= window.From && clock < window.To:
				return true
			case window.From > window.To && clock >= window.From:
				return true
			}
		}
		if *window.Day == (day+6)%7 && window.From > window.To && clock < window.To {
			return true
		}
	}
	return false
}

type aiSettings struct {
	Paused  bool         `json:"paused"`
	Backend string       `json:"backend"`
	MQTT    mqttSettings `json:"mqtt"`
}

type aiDetection struct {
	Class int        `json:"class_id"`
	Score float64    `json:"score"`
	Box   [4]float64 `json:"box"`
}

type aiEvent struct {
	source    context.Context
	ID        string  `json:"id"`
	Camera    string  `json:"camera_id"`
	Label     string  `json:"camera"`
	Group     string  `json:"group"`
	Class     int     `json:"class_id"`
	Object    string  `json:"object"`
	Score     float64 `json:"score"`
	When      int64   `json:"timestamp"`
	Snapshot  string  `json:"snapshot"`
	Disk      string  `json:"-"`
	Folder    string  `json:"-"`
	Directory string  `json:"-"`
}

func initAISchema(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS ai_settings (id INTEGER PRIMARY KEY CHECK (id=1), data TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS ai_cameras (camera TEXT PRIMARY KEY, data TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS ai_events (
			id TEXT PRIMARY KEY, camera TEXT NOT NULL, label TEXT NOT NULL, group_id TEXT NOT NULL,
			class INTEGER NOT NULL, score REAL NOT NULL, created INTEGER NOT NULL, expires INTEGER NOT NULL,
			disk TEXT NOT NULL, folder TEXT NOT NULL, directory TEXT NOT NULL DEFAULT ''
		);
		CREATE INDEX IF NOT EXISTS ai_events_recent ON ai_events(created DESC, id DESC);
		CREATE INDEX IF NOT EXISTS ai_events_expiry ON ai_events(expires);`)
	if err != nil {
		return err
	}
	var hasDirectory bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('ai_events') WHERE name='directory')").Scan(&hasDirectory); err != nil {
		return err
	}
	if !hasDirectory {
		_, err = tx.Exec("ALTER TABLE ai_events ADD COLUMN directory TEXT NOT NULL DEFAULT ''")
	}
	return err
}

func (s *cameraStore) loadAI() (aiSettings, map[string]aiCameraSettings, error) {
	settings := aiSettings{Backend: "auto"}
	var data string
	err := s.db.QueryRow("SELECT data FROM ai_settings WHERE id=1").Scan(&data)
	if err == nil {
		err = json.Unmarshal([]byte(data), &settings)
	} else if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil {
		return settings, nil, err
	}
	cameras := make(map[string]aiCameraSettings)
	rows, err := s.db.Query("SELECT camera,data FROM ai_cameras")
	if err != nil {
		return settings, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, data string
		var config aiCameraSettings
		if err := rows.Scan(&id, &data); err != nil {
			return settings, nil, err
		}
		if err := json.Unmarshal([]byte(data), &config); err != nil {
			return settings, nil, err
		}
		cameras[id] = config
	}
	return settings, cameras, rows.Err()
}

func (s *cameraStore) saveAISettings(ctx context.Context, settings aiSettings) error {
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO ai_settings(id,data) VALUES(1,?)
		ON CONFLICT(id) DO UPDATE SET data=excluded.data`, string(data))
	return err
}

func (s *cameraStore) saveAICamera(ctx context.Context, camera string, settings aiCameraSettings) error {
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO ai_cameras(camera,data) VALUES(?,?)
		ON CONFLICT(camera) DO UPDATE SET data=excluded.data`, camera, string(data)); err != nil {
		return err
	}
	if settings.Days > 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE ai_events SET expires=created+? WHERE camera=?", settings.Days*86400, camera); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type aiDestination struct {
	disk, directory string
}

type aiPlacement struct {
	disk, parent, name string
}

func (r *recorder) aiPlacement(c *camera) aiPlacement {
	parent, _ := filepath.Rel(r.storagePath(c.Storage), filepath.Dir(c.output))
	name := cameraDirectoryName(c.Label) + "-deteksi"
	if len(name) > 255 {
		name = c.ID + "-deteksi"
	}
	return aiPlacement{disk: c.Storage, parent: parent, name: name}
}

func (p aiPlacement) resolve(settings aiCameraSettings) aiDestination {
	if settings.storageMode() == "custom" {
		return aiDestination{disk: settings.Disk, directory: filepath.Join(settings.Folder, p.name)}
	}
	return aiDestination{disk: p.disk, directory: filepath.Join(p.parent, p.name)}
}

func (s aiCameraSettings) storageMode() string {
	if s.StorageMode == "" {
		if s.Disk != "" || s.Folder != "" {
			return "custom"
		}
		return "camera"
	}
	return s.StorageMode
}

func (e aiEvent) snapshotDirectory() string {
	if e.Directory != "" {
		return e.Directory
	}
	return filepath.Join(e.Folder, ".maxsi-ai", e.Camera)
}

func (m *aiManager) prepareStorage(destination aiDestination) error {
	if !slices.ContainsFunc(m.rec.cfg.Storages, func(d storageConfig) bool { return d.Name == destination.disk }) {
		return errors.New("Pilih disk snapshot yang terdaftar")
	}
	if !m.rec.storageMounted(destination.disk) {
		return errors.New("Disk snapshot belum terpasang")
	}
	folder := destination.directory
	root := m.rec.storagePath(destination.disk)
	if m.rec.pointsToNamedDisk(destination.disk, folder) {
		return errors.New("Pilih disk snapshot dari daftar disk")
	}
	if err := safeDirectory(root, filepath.Join(root, folder)); err != nil {
		return errors.New("Folder snapshot tidak dapat dibuat")
	}
	dir, err := openPlaybackDir(root, folder)
	if err != nil {
		return errors.New("Folder snapshot tidak dapat dibuka")
	}
	defer dir.Close()
	name := ".test-" + randomToken(8)
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return errors.New("Folder snapshot tidak dapat ditulis")
	}
	_ = unix.Close(fd)
	if err := unix.Unlinkat(int(dir.Fd()), name, 0); err != nil {
		return errors.New("Folder snapshot tidak dapat dibersihkan")
	}
	return nil
}

func (m *aiManager) saveEvent(ctx context.Context, job *aiCameraJob, detection aiDetection, picture image.Image) error {
	m.eventMu.Lock()
	defer m.eventMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !m.rec.storageMounted(job.destination.disk) {
		return errors.New("Disk snapshot belum terpasang")
	}
	dir, err := openPlaybackDir(m.rec.storagePath(job.destination.disk), job.destination.directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	event := aiEvent{source: ctx, ID: randomToken(16), Camera: job.id, Label: job.label, Group: job.group,
		Class: detection.Class, Object: aiClasses[detection.Class], Score: detection.Score, When: time.Now().Unix(),
		Disk: job.destination.disk, Directory: job.destination.directory}
	event.Snapshot = "/api/ai/events/" + event.ID + "/image"
	name := event.ID + ".jpg"
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), name)
	encoded := jpeg.Encode(file, picture, &jpeg.Options{Quality: 84})
	closed := file.Close()
	if err := errors.Join(encoded, closed); err != nil {
		_ = unix.Unlinkat(int(dir.Fd()), name, 0)
		return err
	}
	_, err = m.store.db.ExecContext(ctx, `INSERT INTO ai_events(id,camera,label,group_id,class,score,created,expires,disk,folder,directory)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, event.ID, event.Camera, event.Label, event.Group, event.Class, event.Score,
		event.When, event.When+int64(job.config.Days)*86400, event.Disk, event.Folder, event.Directory)
	if err != nil {
		_ = unix.Unlinkat(int(dir.Fd()), name, 0)
		return err
	}
	if m.telegram != nil {
		m.telegram.detect(event)
	}
	select {
	case m.events <- event:
	default:
	}
	return nil
}

const aiEventColumns = "id,camera,label,group_id,class,score,created,disk,folder,directory"

func scanAIEvent(row interface{ Scan(...any) error }) (aiEvent, error) {
	var event aiEvent
	err := row.Scan(&event.ID, &event.Camera, &event.Label, &event.Group, &event.Class, &event.Score,
		&event.When, &event.Disk, &event.Folder, &event.Directory)
	event.Object = aiClasses[event.Class]
	event.Snapshot = "/api/ai/events/" + event.ID + "/image"
	return event, err
}

func (m *aiManager) eventAccess(event aiEvent, access userAccess) bool {
	m.rec.mu.Lock()
	defer m.rec.mu.Unlock()
	camera := m.rec.byID[event.Camera]
	return access.Superadmin || (camera != nil && access.allows(camera.Group) && access.allows(event.Group))
}

func (m *aiManager) eventHistory(w http.ResponseWriter, r *http.Request, access userAccess) {
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	beforeID := r.URL.Query().Get("before_id")
	if before <= 0 || !aiEventID.MatchString(beforeID) {
		before, beforeID = time.Now().Unix()+1, ""
	}
	camera := r.URL.Query().Get("camera")
	// Apply both the recorded and current group ACL before limiting the result set.
	groups := []string{}
	allowedCameras := []string{}
	for _, group := range access.Groups {
		groups = append(groups, group.ID)
	}
	m.rec.mu.Lock()
	for _, item := range m.rec.cameras {
		if access.allows(item.Group) {
			allowedCameras = append(allowedCameras, item.ID)
		}
	}
	m.rec.mu.Unlock()
	groupData, _ := json.Marshal(groups)
	cameraData, _ := json.Marshal(allowedCameras)
	rows, err := m.store.db.QueryContext(r.Context(), "SELECT "+aiEventColumns+` FROM ai_events
		WHERE expires>? AND (created<? OR (created=? AND id<?)) AND (?='' OR camera=?)
		  AND (? OR (group_id IN (SELECT value FROM json_each(?)) AND camera IN (SELECT value FROM json_each(?))))
		ORDER BY created DESC,id DESC LIMIT 41`, time.Now().Unix(), before, before, beforeID, camera, camera,
		access.Superadmin, string(groupData), string(cameraData))
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Riwayat deteksi tidak dapat dibuka"})
		return
	}
	defer rows.Close()
	result := []aiEvent{}
	for rows.Next() {
		event, err := scanAIEvent(rows)
		if err != nil {
			sendJSON(w, 500, map[string]string{"error": "Riwayat deteksi tidak dapat dibuka"})
			return
		}
		result = append(result, event)
	}
	if rows.Err() != nil {
		sendJSON(w, 500, map[string]string{"error": "Riwayat deteksi tidak dapat dibuka"})
		return
	}
	sendJSON(w, 200, map[string]any{"events": result[:min(40, len(result))], "more": len(result) > 40})
}

func (m *aiManager) eventImage(w http.ResponseWriter, r *http.Request, id string, access userAccess) {
	event, err := scanAIEvent(m.store.db.QueryRowContext(r.Context(),
		"SELECT "+aiEventColumns+" FROM ai_events WHERE id=? AND expires>?", id, time.Now().Unix()))
	if err != nil || !m.eventAccess(event, access) || !m.rec.storageMounted(event.Disk) {
		http.NotFound(w, r)
		return
	}
	dir, err := openPlaybackDir(m.rec.storagePath(event.Disk), event.snapshotDirectory())
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), id+".jpg", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	file := os.NewFile(uintptr(fd), id+".jpg")
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeContent(w, r, id+".jpg", stat.ModTime(), file)
}

func (m *aiManager) expireEvents(ctx context.Context) {
	m.eventMu.Lock()
	defer m.eventMu.Unlock()
	rows, err := m.store.db.QueryContext(ctx, "SELECT "+aiEventColumns+" FROM ai_events WHERE expires<=? ORDER BY expires LIMIT 500", time.Now().Unix())
	if err != nil {
		return
	}
	var expired []aiEvent
	for rows.Next() {
		event, err := scanAIEvent(rows)
		if err == nil {
			expired = append(expired, event)
		}
	}
	_ = rows.Close()
	for _, event := range expired {
		if !m.rec.storageMounted(event.Disk) {
			continue
		}
		dir, err := openPlaybackDir(m.rec.storagePath(event.Disk), event.snapshotDirectory())
		if err == nil {
			err = unix.Unlinkat(int(dir.Fd()), event.ID+".jpg", 0)
			_ = dir.Close()
		}
		if err == nil || errors.Is(err, os.ErrNotExist) {
			_, _ = m.store.db.ExecContext(ctx, "DELETE FROM ai_events WHERE id=?", event.ID)
		}
	}
}

func readAIJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	decoder.DisallowUnknownFields()
	if decoder.Decode(value) != nil || decoder.Decode(new(any)) != io.EOF {
		sendJSON(w, 400, map[string]string{"error": "Data pengaturan deteksi tidak valid"})
		return false
	}
	return true
}

func validateAICamera(settings *aiCameraSettings) error {
	if err := settings.Schedule.validate(); err != nil {
		return err
	}
	if settings.Days < 0 || settings.Days > 3650 {
		return errors.New("Masa simpan snapshot harus antara 1 dan 3650 hari")
	}
	settings.Disk = strings.TrimSpace(settings.Disk)
	settings.StorageMode = settings.storageMode()
	switch settings.StorageMode {
	case "camera":
		settings.Disk, settings.Folder = "", ""
	case "custom":
		folder, err := recordingParent(settings.Folder)
		if err != nil {
			return err
		}
		settings.Folder = folder
		if settings.Enabled && (settings.Disk == "" || settings.Folder == "") {
			return errors.New("Pilih disk dan folder khusus sebelum menyalakan deteksi")
		}
	default:
		return errors.New("Mode penyimpanan snapshot tidak valid")
	}
	if settings.Enabled && settings.Days == 0 {
		return errors.New("Isi masa simpan sebelum menyalakan deteksi")
	}
	slices.Sort(settings.Classes)
	settings.Classes = slices.Compact(settings.Classes)
	for _, value := range settings.Classes {
		if _, ok := aiClasses[value]; !ok {
			return errors.New("Kelas deteksi tidak tersedia")
		}
	}
	if len(settings.Classes) == 0 {
		settings.Classes = []int{0}
	}
	return nil
}
