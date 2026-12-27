package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type aiCameraState struct {
	ID         string           `json:"id"`
	Label      string           `json:"label"`
	Config     aiCameraSettings `json:"config"`
	Status     string           `json:"status"`
	Active     bool             `json:"active"`
	CameraPath string           `json:"camera_path"`
	FolderName string           `json:"folder_name"`
}

func aiBackends() []string {
	backends := []string{"auto", "cpu"}
	switch os.Getenv("CCTV_AI_RUNTIME") {
	case "intel":
		backends = append(backends, "openvino")
	case "nvidia", "nvidia-tensorrt":
		backends = append(backends, "cuda")
		if os.Getenv("CCTV_AI_RUNTIME") == "nvidia-tensorrt" {
			backends = append(backends, "tensorrt")
		}
	}
	return backends
}

func (a *application) serveAI(w http.ResponseWriter, r *http.Request, access userAccess) {
	m := a.ai
	if m == nil {
		sendJSON(w, 503, map[string]string{"error": "Deteksi AI belum tersedia"})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/ai/")
	if r.Method == http.MethodGet && path == "events" {
		m.eventHistory(w, r, access)
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if name, found := strings.CutPrefix(path, "events/"); found {
			if id, found := strings.CutSuffix(name, "/image"); found && aiEventID.MatchString(id) {
				m.eventImage(w, r, id, access)
				return
			}
		}
	}
	if !access.Superadmin {
		sendJSON(w, 403, map[string]string{"error": "Pengaturan deteksi hanya untuk superadmin"})
		return
	}
	switch {
	case path == "config" && r.Method == http.MethodGet:
		m.configuration(w)
	case path == "config" && r.Method == http.MethodPatch:
		m.updateSettings(w, r)
	case path == "system" && r.Method == http.MethodPatch:
		m.updateSystem(w, r)
	case path == "model" && r.Method == http.MethodPost:
		m.uploadModel(w, r)
	case r.Method == http.MethodPatch && strings.HasPrefix(path, "cameras/"):
		m.updateCamera(w, r, strings.TrimPrefix(path, "cameras/"))
	default:
		http.NotFound(w, r)
	}
}

func (m *aiManager) configuration(w http.ResponseWriter) {
	m.rec.mu.Lock()
	cameras := make([]aiCameraState, 0, len(m.rec.cameras))
	for _, c := range m.rec.cameras {
		placement := m.rec.aiPlacement(c)
		cameras = append(cameras, aiCameraState{ID: c.ID, Label: c.Label, FolderName: placement.name,
			CameraPath: filepath.Join(m.rec.storagePath(placement.disk), placement.parent, placement.name)})
	}
	m.rec.mu.Unlock()
	m.mu.Lock()
	settings, provider, mqttStatus := m.settings, m.provider, m.mqttStatus
	hasPassword := settings.MQTT.Password != ""
	settings.MQTT.Password = ""
	now := time.Now().In(m.rec.tz)
	for index := range cameras {
		camera := &cameras[index]
		camera.Config = m.cameras[camera.ID]
		camera.Config.StorageMode = camera.Config.storageMode()
		camera.Status = "OFF"
		if camera.Config.Enabled {
			camera.Status = "Menunggu disk, kamera, atau model"
			camera.Active = !settings.Paused && camera.Config.Schedule.allows(now)
			if settings.Paused {
				camera.Status = "Sistem AI dimatikan"
			} else if !camera.Active {
				camera.Status = "Di luar jadwal deteksi"
			}
		}
		if job := m.jobs[camera.ID]; job != nil {
			camera.Status = job.status
		}
	}
	m.mu.Unlock()
	disks := make([]playbackDisk, 0, len(m.rec.cfg.Storages))
	for _, disk := range m.rec.cfg.Storages {
		if disk.Name == "default" && len(m.rec.cfg.Storages) > 1 && !slices.ContainsFunc(cameras, func(c aiCameraState) bool {
			return c.Config.StorageMode == "custom" && c.Config.Disk == "default"
		}) {
			continue
		}
		disks = append(disks, playbackDisk{disk.Name, m.rec.storageMounted(disk.Name)})
	}
	sendJSON(w, 200, map[string]any{"settings": settings, "cameras": cameras,
		"provider": provider, "timezone": m.rec.tz.String(), "model_ready": m.modelReady(), "backends": aiBackends(), "disks": disks,
		"classes": aiClasses, "mqtt_password_set": hasPassword, "mqtt_status": mqttStatus})
}

func (m *aiManager) updateSystem(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if !readAIJSON(w, r, &input) {
		return
	}
	if input.Enabled == nil {
		sendJSON(w, 400, map[string]string{"error": "Data pengaturan deteksi tidak valid"})
		return
	}
	paused := !*input.Enabled
	m.mu.Lock()
	if paused != m.settings.Paused {
		settings := m.settings
		settings.Paused = paused
		m.eventMu.Lock()
		err := m.store.saveAISettings(r.Context(), settings)
		if err == nil {
			m.settings = settings
			if paused {
				for id := range m.jobs {
					m.stopCamera(id)
				}
				m.stopWorker()
				m.mqttStatus = ""
			}
		}
		m.eventMu.Unlock()
		if err != nil {
			m.mu.Unlock()
			sendJSON(w, 500, map[string]string{"error": "Pengaturan AI tidak dapat disimpan"})
			return
		}
	}
	m.mu.Unlock()
	select {
	case m.mqttWake <- struct{}{}:
	default:
	}
	if !paused {
		m.reconcile()
	}
	sendJSON(w, 200, map[string]bool{"enabled": !paused})
}

func (m *aiManager) updateSettings(w http.ResponseWriter, r *http.Request) {
	var input aiSettings
	if !readAIJSON(w, r, &input) {
		return
	}
	if !slices.Contains(aiBackends(), input.Backend) {
		sendJSON(w, 400, map[string]string{"error": "Backend belum terpasang pada server ini"})
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := input.MQTT.validate(); err != nil {
		sendJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if input.MQTT.Password == "" && input.MQTT.Username == m.settings.MQTT.Username && input.MQTT.Broker == m.settings.MQTT.Broker {
		input.MQTT.Password = m.settings.MQTT.Password
	}
	input.Paused = m.settings.Paused
	if err := m.store.saveAISettings(r.Context(), input); err != nil {
		sendJSON(w, 500, map[string]string{"error": "Pengaturan AI tidak dapat disimpan"})
		return
	}
	if m.settings.Backend != input.Backend {
		m.stopWorker()
	}
	m.settings = input
	sendJSON(w, 200, map[string]bool{"ok": true})
}

func (m *aiManager) updateCamera(w http.ResponseWriter, r *http.Request, id string) {
	m.rec.mu.Lock()
	camera := m.rec.byID[id]
	var placement aiPlacement
	if camera != nil {
		placement = m.rec.aiPlacement(camera)
	}
	m.rec.mu.Unlock()
	if camera == nil {
		http.NotFound(w, r)
		return
	}
	var settings aiCameraSettings
	if !readAIJSON(w, r, &settings) {
		return
	}
	if err := validateAICamera(&settings); err != nil {
		sendJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if settings.Enabled {
		if !m.modelReady() {
			sendJSON(w, 409, map[string]string{"error": "Unggah model ONNX sebelum menyalakan deteksi"})
			return
		}
		if err := m.prepareStorage(placement.resolve(settings)); err != nil {
			sendJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
	}
	m.mu.Lock()
	m.eventMu.Lock()
	defer m.eventMu.Unlock()
	err := m.store.saveAICamera(r.Context(), id, settings)
	if err == nil {
		m.cameras[id] = settings
	}
	m.mu.Unlock()
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Konfigurasi deteksi kamera tidak dapat disimpan"})
		return
	}
	m.reconcile()
	m.mu.Lock()
	active := !m.settings.Paused && settings.Enabled && settings.Schedule.allows(time.Now().In(m.rec.tz))
	m.mu.Unlock()
	sendJSON(w, 200, map[string]bool{"ok": true, "active": active})
}

func (m *aiManager) uploadModel(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	for _, camera := range m.cameras {
		if camera.Enabled && !m.settings.Paused {
			m.mu.Unlock()
			sendJSON(w, 409, map[string]string{"error": "Matikan deteksi semua kamera sebelum mengganti model"})
			return
		}
	}
	m.mu.Unlock()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(60 * time.Second))
	_ = controller.SetWriteDeadline(time.Now().Add(90 * time.Second))
	file, err := os.CreateTemp(filepath.Dir(m.model), ".ai-upload-")
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Folder model tidak dapat ditulis"})
		return
	}
	defer os.Remove(file.Name())
	size, copied := io.Copy(file, http.MaxBytesReader(w, r.Body, aiModelLimit))
	closed := file.Close()
	if size == 0 || copied != nil || closed != nil {
		sendJSON(w, 400, map[string]string{"error": "File model kosong, terlalu besar, atau tidak dapat dibaca"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	probe, err := m.launchWorker(ctx, file.Name(), "cpu")
	if err != nil {
		sendJSON(w, 503, map[string]string{"error": "Runtime ONNX tidak dapat dijalankan"})
		return
	}
	_, err = probe.read()
	probe.cancel()
	<-probe.done
	if err != nil {
		sendJSON(w, 400, map[string]string{"error": "Gunakan ekspor ONNX YOLOv8 atau YOLO11 COCO dengan output deteksi mentah"})
		return
	}
	if err := os.Rename(file.Name(), m.model); err != nil {
		sendJSON(w, 500, map[string]string{"error": "File model tidak dapat disimpan"})
		return
	}
	sendJSON(w, 200, map[string]bool{"ok": true})
}
