package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed index.html
var dashboard []byte

//go:embed locale.js
var localeJS []byte

//go:embed login.html
var loginPage []byte

//go:embed live.js
var liveJS []byte

//go:embed users.js
var usersJS []byte

//go:embed playback.js
var playbackJS []byte

//go:embed backup.js
var backupJS []byte

//go:embed ai.js
var aiJS []byte

//go:embed weekly-schedule.js
var weeklyScheduleJS []byte

//go:embed watch.html
var watchPage []byte

//go:embed home-assistant-addon/maxsi_nvr/watch.js
var watchJS []byte

//go:embed dashboard.css
var dashboardCSS []byte

//go:embed custom_components/maxsi_nvr/brand/icon.png
var favicon []byte

//go:embed fonts/inter-v4.1.woff2
var interFont []byte

const sessionAge = 12 * time.Hour

type session struct {
	expires time.Time
	token   string
	access  userAccess
}

type application struct {
	rec            *recorder
	live           *liveViews
	web            *webStreams
	ai             *aiManager
	telegram       *telegramNotifier
	store          *cameraStore
	defaultStorage string
	mu             sync.Mutex
	sessions       map[string]session
	users          *userDirectory
	runtime        runtimeConfig
	configPath     string
	configMode     string
	configMu       sync.Mutex
	restoring      bool
	shutdown       func()
}

func randomToken(size int) string {
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		panic("gagal membuat token acak")
	}
	return hex.EncodeToString(data)
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func (a *application) session(r *http.Request) (string, session) {
	cookie, err := r.Cookie("cctv_session")
	if err != nil {
		return "", session{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	data := a.sessions[cookie.Value]
	if !data.expires.After(time.Now()) {
		delete(a.sessions, cookie.Value)
		return "", session{}
	}
	if a.users != nil {
		account, ok := a.users.find(data.access.ID)
		if !ok || account.Disabled || account.revision != data.access.revision {
			delete(a.sessions, cookie.Value)
			return "", session{}
		}
	}
	return cookie.Value, data
}

func (a *application) login(w http.ResponseWriter, r *http.Request) {
	var credentials struct {
		Username, Password string
		Remember, UseSaved bool
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") ||
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&credentials) != nil {
		sendJSON(w, 400, map[string]string{"error": "Data login tidak valid"})
		return
	}
	var access userAccess
	if !credentials.UseSaved {
		var valid bool
		access, valid = a.users.authenticate(credentials.Username, credentials.Password)
		if !valid {
			sendJSON(w, 401, map[string]string{"error": "Username atau password salah"})
			return
		}
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	if a.restoring {
		sendJSON(w, 503, map[string]string{"error": "Pemulihan sedang berlangsung"})
		return
	}
	if credentials.UseSaved {
		a.useSavedLogin(w, r)
		return
	}
	if err := a.setSavedLogin(w, r, access, credentials.Remember); err != nil {
		sendJSON(w, 500, map[string]string{"error": "Pilihan simpan login tidak dapat disimpan."})
		return
	}
	a.startSession(w, r, access)
}

func (a *application) startSession(w http.ResponseWriter, r *http.Request, access userAccess) {
	current, _ := a.session(r)
	id := randomToken(32)
	now := time.Now()
	a.mu.Lock()
	for key, value := range a.sessions {
		if key == current || !value.expires.After(now) {
			delete(a.sessions, key)
		}
	}
	a.sessions[id] = session{expires: now.Add(sessionAge), token: randomToken(32), access: access}
	a.mu.Unlock()
	http.SetCookie(w, sessionCookie(id, int(sessionAge.Seconds())))
	sendJSON(w, 200, map[string]bool{"ok": true})
}

func sessionCookie(id string, age int) *http.Cookie {
	return &http.Cookie{Name: "cctv_session", Value: id, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: age}
}

func sessionTokenMatches(r *http.Request, current session) bool {
	return subtle.ConstantTimeCompare([]byte(current.token), []byte(r.Header.Get("X-CCTV-Token"))) == 1
}

func sendJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func sendFile(w http.ResponseWriter, code int, mime string, value []byte) {
	w.Header().Set("Content-Type", mime)
	w.WriteHeader(code)
	_, _ = w.Write(value)
}

func isDashboardPath(path string) bool {
	if path == "/" {
		return true
	}
	switch strings.TrimSuffix(path, "/") {
	case "/cameras", "/live", "/playback", "/detection-history", "/storage", "/ai-detection", "/users", "/backup", "/settings":
		return true
	default:
		return false
	}
}

func (a *application) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if host != "127.0.0.1" && !strings.EqualFold(host, "localhost") {
		sendJSON(w, 403, map[string]string{"error": "Host tidak diizinkan"})
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/api/login" {
		a.login(w, r)
		return
	}
	if r.URL.Path == "/api/login/saved" && (r.Method == http.MethodGet || r.Method == http.MethodDelete) {
		a.savedLoginDetails(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/dashboard.css" {
		sendFile(w, 200, "text/css; charset=utf-8", dashboardCSS)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/favicon.png" {
		sendFile(w, http.StatusOK, "image/png", favicon)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/fonts/inter-v4.1.woff2" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		sendFile(w, http.StatusOK, "font/woff2", interFont)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/locale.js" {
		sendFile(w, 200, "text/javascript; charset=utf-8", localeJS)
		return
	}
	if a.handleHomeAssistantRelay(w, r) {
		return
	}
	id, current := a.session(r)
	if a.handleWebStream(w, r, id, current, nil) {
		return
	}
	if r.Method == http.MethodGet && isDashboardPath(r.URL.Path) {
		page := loginPage
		if id != "" {
			page = dashboard
		}
		sendFile(w, 200, "text/html; charset=utf-8", page)
		return
	}
	if id == "" {
		sendJSON(w, 401, map[string]string{"error": "Silakan login"})
		return
	}
	if !current.access.Superadmin && !viewerRequest(r) {
		sendJSON(w, 403, map[string]string{"error": "Akun ini tidak memiliki akses ke menu admin"})
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/settings/home-assistant" && current.access.Superadmin {
		a.manageHomeAssistant(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/settings/home-assistant/addon" && current.access.Superadmin {
		downloadHomeAssistantAddon(w)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/settings/home-assistant/integration" && current.access.Superadmin {
		downloadHomeAssistantPackage(w, homeAssistantIntegration, "maxsi-nvr-ha-integration.zip")
		return
	}
	if r.URL.Path == "/api/settings/home-assistant/key" && current.access.Superadmin {
		if r.Method != http.MethodGet && !sessionTokenMatches(r, current) {
			sendJSON(w, 403, map[string]string{"error": "Muat ulang dashboard lalu coba lagi"})
			return
		}
		a.manageHomeAssistantKey(w, r)
		return
	}
	if a.telegram != nil && current.access.Superadmin {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/settings/telegram":
			a.telegram.serve(w, r)
			return
		case r.Method == http.MethodPost && r.URL.Path == "/api/settings/telegram/test":
			if !sessionTokenMatches(r, current) {
				sendJSON(w, 403, map[string]string{"error": "Muat ulang dashboard lalu coba lagi"})
				return
			}
			a.telegram.serve(w, r)
			return
		}
	}
	if strings.HasPrefix(r.URL.Path, "/api/ai/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		a.serveAI(w, r, current.access)
		return
	}
	if r.URL.Path == playbackFileURL && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		a.servePlaybackFile(w, r, current.access)
		return
	}
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case "/live.js":
			sendFile(w, 200, "text/javascript; charset=utf-8", liveJS)
			return
		case "/users.js":
			sendFile(w, 200, "text/javascript; charset=utf-8", usersJS)
			return
		case "/playback.js":
			sendFile(w, 200, "text/javascript; charset=utf-8", playbackJS)
			return
		case "/ai.js":
			sendFile(w, 200, "text/javascript; charset=utf-8", aiJS)
			return
		case "/weekly-schedule.js":
			sendFile(w, 200, "text/javascript; charset=utf-8", weeklyScheduleJS)
			return
		case "/backup.js":
			sendFile(w, 200, "text/javascript; charset=utf-8", backupJS)
			return
		case "/api/playback/disks":
			a.playbackDisks(w, current.access)
			return
		case "/api/playback/cameras":
			sendJSON(w, 200, a.playbackCameras(current.access))
			return
		case "/api/playback/folder":
			a.listPlaybackFolder(w, r, current.access)
			return
		case "/api/status":
			a.status(w, current.token, current.access)
			return
		case "/api/users":
			a.manageUsers(w, r, current.access)
			return
		case "/api/backup":
			a.downloadBackup(w, r, current)
			return
		}
		if name, ok := strings.CutPrefix(r.URL.Path, "/api/cameras/"); ok && identifier.MatchString(name) {
			if !sessionTokenMatches(r, current) {
				sendJSON(w, 403, map[string]string{"error": "Muat ulang dashboard lalu coba lagi"})
				return
			}
			a.cameraDetails(w, name, current.access)
			return
		}
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/storage/"); ok {
			if disk, found := strings.CutSuffix(rest, "/folders"); found && identifier.MatchString(disk) {
				a.listStorageFolders(w, r, disk, current.access)
				return
			}
		}
		if name, ok := strings.CutPrefix(r.URL.Path, "/api/share/"); ok && identifier.MatchString(name) {
			if !sessionTokenMatches(r, current) {
				sendJSON(w, 403, map[string]string{"error": "Muat ulang dashboard lalu coba lagi"})
				return
			}
			a.shareCamera(w, name, current.access)
			return
		}
		if name, ok := strings.CutPrefix(r.URL.Path, "/api/live/"); ok {
			a.rec.mu.Lock()
			if c := a.rec.byID[name]; c != nil && current.access.allows(c.Group) {
				if !c.liveEnabled {
					a.rec.mu.Unlock()
					sendJSON(w, http.StatusConflict, map[string]string{"error": "Live OFF"})
					return
				}
				if c.unavailable {
					a.rec.mu.Unlock()
					sendJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Stream tidak tersedia di go2rtc"})
					return
				}
				if a.rec.relay == nil {
					a.rec.mu.Unlock()
					sendJSON(w, 503, map[string]string{"error": "Relay RTSP belum tersedia"})
					return
				}
				route := c.ID + "-live"
				if sendLiveRetry(w, a.rec.relay, route) {
					a.rec.mu.Unlock()
					return
				}
				image, code := a.live.frame(name, a.rec.relay.localAddress(route))
				a.rec.mu.Unlock()
				sendFile(w, code, "image/jpeg", image)
				return
			}
			a.rec.mu.Unlock()
		}
	}
	if r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
		if !sessionTokenMatches(r, current) {
			sendJSON(w, 403, map[string]string{"error": "Muat ulang dashboard lalu coba lagi"})
			return
		}
		if r.Method == http.MethodPost {
			if name, ok := liveRetryCamera(r.URL.Path); ok {
				a.resumeCameraLive(w, name, current.access)
				return
			}
		}
		a.configMu.Lock()
		defer a.configMu.Unlock()
		if a.restoring {
			sendJSON(w, 503, map[string]string{"error": "Pemulihan sedang berlangsung"})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/settings/home-assistant" && current.access.Superadmin {
			a.manageHomeAssistant(w, r)
			return
		}
		if a.telegram != nil && current.access.Superadmin &&
			r.Method == http.MethodPost && r.URL.Path == "/api/settings/telegram" {
			a.telegram.serve(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/ai/") {
			a.serveAI(w, r, current.access)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/backup/restore" && current.access.Superadmin {
			a.restoreBackup(w, r)
			return
		}
		if (r.Method == http.MethodPost && r.URL.Path == "/api/users") ||
			(r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/users/")) {
			a.manageUsers(w, r, current.access)
			return
		}
		if r.Method != http.MethodPost {
			if r.Method == http.MethodPatch {
				if rest, ok := strings.CutPrefix(r.URL.Path, "/api/storage/"); ok {
					if name, found := strings.CutSuffix(rest, "/policy"); found && identifier.MatchString(name) {
						if !current.access.Superadmin {
							sendJSON(w, 403, map[string]string{"error": "Pengaturan disk hanya untuk superadmin"})
							return
						}
						a.updateStoragePolicy(w, r, name)
						return
					}
				}
			}
			if name, ok := strings.CutPrefix(r.URL.Path, "/api/cameras/"); ok && identifier.MatchString(name) {
				if r.Method == http.MethodPatch {
					a.editCamera(w, r, name, current.access)
				} else {
					a.deleteCamera(w, r, name, current.access)
				}
				return
			}
			sendJSON(w, 404, map[string]string{"error": "Halaman tidak ditemukan"})
			return
		}
		if r.URL.Path == "/api/logout" {
			a.mu.Lock()
			delete(a.sessions, id)
			a.mu.Unlock()
			http.SetCookie(w, sessionCookie("", -1))
			sendJSON(w, 200, map[string]bool{"ok": true})
			return
		}
		if r.URL.Path == "/api/cameras" {
			a.addCamera(w, r, current.access)
			return
		}
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/share/"); ok {
			if name, found := strings.CutSuffix(rest, "/rotate"); found && identifier.MatchString(name) {
				a.rotateShareKey(w, r, name, current.access)
				return
			}
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if len(parts) == 4 && parts[0] == "api" && parts[1] == "cameras" {
			found, err := a.control(r.Context(), parts[2], parts[3], current.access)
			if err != nil {
				sendJSON(w, 500, map[string]string{"error": "Status kamera tidak dapat disimpan"})
				return
			}
			if found {
				sendJSON(w, 200, map[string]bool{"ok": true})
				return
			}
		}
	}
	sendJSON(w, 404, map[string]string{"error": "Halaman tidak ditemukan"})
}

func viewerRequest(r *http.Request) bool {
	if r.Method == http.MethodPost {
		_, retry := liveRetryCamera(r.URL.Path)
		return r.URL.Path == "/api/logout" || retry
	}
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/api/ai/events/") {
		id, valid := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/ai/events/"), "/image")
		return valid && aiEventID.MatchString(id)
	}
	if r.URL.Path == playbackFileURL && r.Method == http.MethodHead {
		return true
	}
	if r.Method != http.MethodGet {
		return false
	}
	switch r.URL.Path {
	case "/api/status", "/api/ai/events", "/ai.js", "/weekly-schedule.js", "/live.js", "/playback.js", "/users.js", "/backup.js",
		"/api/playback/disks", "/api/playback/cameras", "/api/playback/folder", playbackFileURL:
		return true
	default:
		return strings.HasPrefix(r.URL.Path, "/api/live/")
	}
}

func (a *application) shareCamera(w http.ResponseWriter, id string, access userAccess) {
	a.rec.mu.Lock()
	c := a.rec.byID[id]
	if c == nil || !access.allows(c.Group) {
		a.rec.mu.Unlock()
		sendJSON(w, 404, map[string]string{"error": "Kamera tidak ditemukan"})
		return
	}
	label := c.Label
	a.rec.mu.Unlock()
	relay := a.rec.relay
	if relay == nil || a.web == nil {
		sendJSON(w, 503, map[string]string{"error": "Relay RTSP belum tersedia"})
		return
	}
	host := relay.public
	if host == "" {
		host = "localhost"
	}
	address := net.JoinHostPort(host, relay.port)
	liveGrant := a.web.grant(id+"-live", relay.webKey(id, "live"))
	recordGrant := a.web.grant(id+"-record", relay.webKey(id, "record"))
	live := relay.shareLinks(address, id, "live", liveGrant.key)
	if a.web.homeAssistantConfig().Enabled {
		live.Auto = "/watch/" + id + "/auto" + webStreamQuery(liveGrant.key, "live")
	}
	record := relay.shareLinks(address, id, "record", recordGrant.key)
	for _, camera := range a.rec.homeAssistantCameras() {
		if camera.ID == id {
			live.HomeAssistantStream, record.HomeAssistantStream = camera.Live, camera.Record
			break
		}
	}
	sendJSON(w, 200, map[string]any{
		"label": label, "use_browser_host": relay.public == "",
		"record": record.RTSP, "live": live.RTSP, "webrtc": live.WebRTC, "mse": live.MSE, "hls": live.HLS,
		"sources": map[string]streamLinks{"live": live, "record": record},
	})
}

type cameraInput struct {
	Name           string          `json:"name"`
	URL            string          `json:"url"`
	LiveURL        string          `json:"live_url"`
	Storage        string          `json:"storage"`
	Folder         *string         `json:"folder"`
	RetentionDays  *int            `json:"retention_days"`
	Group          *string         `json:"group"`
	LiveOrder      *int            `json:"live_order"`
	RecordSchedule *weeklySchedule `json:"record_schedule,omitempty"`
}

func (a *application) cameraDetails(w http.ResponseWriter, id string, access userAccess) {
	a.rec.mu.Lock()
	camera := a.rec.byID[id]
	if camera == nil || !access.allows(camera.Group) {
		a.rec.mu.Unlock()
		sendJSON(w, 404, map[string]string{"error": "Kamera tidak ditemukan"})
		return
	}
	if !camera.managed {
		a.rec.mu.Unlock()
		sendJSON(w, 403, map[string]string{"error": "Kamera ini dikelola di konfigurasi asalnya"})
		return
	}
	folder := camera.Folder
	retentionDays := camera.RetentionDays
	group := camera.groupLabel
	liveOrder := camera.liveOrder
	schedule := camera.RecordSchedule
	data := cameraInput{Name: camera.Label, URL: camera.URL, LiveURL: camera.LiveURL,
		Storage: camera.Storage, Folder: &folder, RetentionDays: &retentionDays, Group: &group, LiveOrder: &liveOrder, RecordSchedule: &schedule}
	a.rec.mu.Unlock()
	sendJSON(w, 200, data)
}

func readCameraInput(w http.ResponseWriter, r *http.Request) (cameraInput, bool) {
	var input cameraInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		sendJSON(w, 400, map[string]string{"error": "Data kamera tidak valid"})
		return input, false
	}
	input.Name = strings.TrimSpace(input.Name)
	input.URL, input.LiveURL = strings.TrimSpace(input.URL), strings.TrimSpace(input.LiveURL)
	input.Storage = strings.TrimSpace(input.Storage)
	if input.Folder != nil {
		folder, err := recordingParent(*input.Folder)
		if err != nil {
			sendJSON(w, 400, map[string]string{"error": err.Error()})
			return input, false
		}
		input.Folder = &folder
	}
	if input.RetentionDays != nil && (*input.RetentionDays < 0 || *input.RetentionDays > 3650) {
		sendJSON(w, 400, map[string]string{"error": "Masa simpan harus 0–3650 hari"})
		return input, false
	}
	if input.Group != nil {
		*input.Group = strings.TrimSpace(*input.Group)
		if _, err := cameraGroupID(*input.Group); err != nil {
			sendJSON(w, 400, map[string]string{"error": err.Error()})
			return input, false
		}
	}
	if input.LiveOrder != nil && (*input.LiveOrder < 0 || *input.LiveOrder > 1<<31-1) {
		sendJSON(w, 400, map[string]string{"error": "Urutan kamera harus bilangan bulat dari 0 sampai 2147483647"})
		return input, false
	}
	if input.RecordSchedule != nil {
		if err := input.RecordSchedule.validate(); err != nil {
			sendJSON(w, 400, map[string]string{"error": err.Error()})
			return input, false
		}
	}
	return input, true
}

func (a *application) addCamera(w http.ResponseWriter, r *http.Request, access userAccess) {
	input, valid := readCameraInput(w, r)
	if !valid {
		return
	}
	if err := validateCameraInput(input.Name, input.URL, input.LiveURL); err != nil {
		sendJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	entry := savedCamera{id: "kamera-" + randomToken(8), label: input.Name, url: input.URL, liveURL: input.LiveURL}
	entry.storage = input.Storage
	if entry.storage == "" {
		entry.storage = a.defaultStorage
	}
	if input.Folder != nil {
		entry.folder = *input.Folder
	}
	if input.RetentionDays != nil {
		entry.retentionDays = *input.RetentionDays
	}
	if input.Group != nil {
		entry.groupLabel = *input.Group
	}
	group, _ := cameraGroupID(entry.groupLabel)
	if !access.allows(group) {
		sendJSON(w, 403, map[string]string{"error": "Grup kamera di luar akses pengguna"})
		return
	}
	if input.LiveOrder != nil {
		entry.liveOrder = *input.LiveOrder
	}
	if input.RecordSchedule != nil {
		entry.recordSchedule = *input.RecordSchedule
	}
	a.rec.mu.Lock()
	defer a.rec.mu.Unlock()
	if a.cameraLabelTaken(entry.label, "") {
		sendJSON(w, 409, map[string]string{"error": "Nama kamera sudah dipakai"})
		return
	}
	camera, err := a.rec.cameraFromStore(entry, a.defaultStorage)
	if err != nil {
		sendJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if err := a.rec.prepareCameraDirectory(camera, access); err != nil {
		sendJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	err = a.store.add(r.Context(), entry)
	if errors.Is(err, errCameraNameTaken) {
		sendJSON(w, 409, map[string]string{"error": "Nama kamera sudah dipakai"})
		return
	}
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Kamera tidak dapat disimpan"})
		return
	}
	a.rec.registerCamera(camera)
	sendJSON(w, 201, map[string]string{"id": camera.ID, "label": camera.Label})
}

func (a *application) cameraLabelTaken(label, except string) bool {
	for _, camera := range a.rec.cameras {
		if camera.ID != except && strings.EqualFold(camera.Label, label) {
			return true
		}
	}
	return false
}

func (a *application) editCamera(w http.ResponseWriter, r *http.Request, id string, access userAccess) {
	input, valid := readCameraInput(w, r)
	if !valid {
		return
	}
	a.rec.mu.Lock()
	defer a.rec.mu.Unlock()
	target := a.rec.byID[id]
	if target == nil || !access.allows(target.Group) {
		sendJSON(w, 404, map[string]string{"error": "Kamera tidak ditemukan"})
		return
	}
	if !target.managed {
		sendJSON(w, 403, map[string]string{"error": "Edit kamera ini di konfigurasi asalnya"})
		return
	}
	recordURL, liveURL := target.URL, target.LiveURL
	if input.URL != "" {
		recordURL = input.URL
	}
	if input.LiveURL != "" {
		liveURL = input.LiveURL
	}
	recordChanged, liveChanged := recordURL != target.URL, liveURL != target.LiveURL
	err := validateCameraName(input.Name)
	if recordChanged || liveChanged {
		err = validateCameraInput(input.Name, recordURL, liveURL)
	}
	if err != nil {
		sendJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if a.cameraLabelTaken(input.Name, id) {
		sendJSON(w, 409, map[string]string{"error": "Nama kamera sudah dipakai"})
		return
	}
	storage, folder := target.Storage, target.Folder
	if input.Storage != "" {
		storage = input.Storage
	}
	if input.Folder != nil {
		folder = *input.Folder
	}
	saved := savedCamera{id: id, label: input.Name, url: recordURL, liveURL: liveURL}
	saved.retentionDays = target.RetentionDays
	if input.RetentionDays != nil {
		saved.retentionDays = *input.RetentionDays
	}
	saved.groupLabel = target.groupLabel
	if input.Group != nil {
		saved.groupLabel = *input.Group
	}
	group, _ := cameraGroupID(saved.groupLabel)
	if !access.allows(group) {
		sendJSON(w, 403, map[string]string{"error": "Grup kamera di luar akses pengguna"})
		return
	}
	saved.liveOrder = target.liveOrder
	if input.LiveOrder != nil {
		saved.liveOrder = *input.LiveOrder
	}
	saved.recordSchedule = target.RecordSchedule
	if input.RecordSchedule != nil {
		saved.recordSchedule = *input.RecordSchedule
	}
	if target.namedDirectory || input.Storage != "" || input.Folder != nil {
		saved.storage, saved.folder = storage, folder
	}
	placement, err := a.rec.cameraFromStore(saved, a.defaultStorage)
	if err != nil {
		sendJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	pathChanged := target.output != placement.output
	if pathChanged {
		if err := a.rec.prepareCameraDirectory(placement, access); err != nil {
			sendJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := a.store.update(r.Context(), saved); err != nil {
		sendJSON(w, 500, map[string]string{"error": "Perubahan kamera tidak dapat disimpan"})
		return
	}
	target.Label, target.URL, target.LiveURL = input.Name, recordURL, liveURL
	target.Storage, target.Folder, target.namedDirectory = placement.Storage, placement.Folder, placement.namedDirectory
	target.root, target.output = placement.root, placement.output
	target.RetentionDays = saved.retentionDays
	target.Group, target.groupLabel = placement.Group, placement.groupLabel
	target.liveOrder = placement.liveOrder
	target.RecordSchedule = placement.RecordSchedule
	wasScheduledOff := target.scheduled
	target.refreshRecordingSchedule(time.Now().In(a.rec.tz))
	if !wasScheduledOff && target.scheduled && target.cancel != nil {
		target.cancel()
	}
	if recordChanged || pathChanged {
		target.lastError = ""
		target.resetRecordRetry()
		if target.cancel != nil {
			target.cancel()
		}
	}
	if recordChanged {
		target.recordFailed = false
		a.web.stop(id + "-record")
	}
	if liveChanged {
		a.live.stop(id)
		a.web.stop(id + "-live")
	}
	a.rec.syncRelay(target)
	sendJSON(w, 200, map[string]string{"id": id, "label": target.Label})
}

func (a *application) deleteCamera(w http.ResponseWriter, r *http.Request, name string, access userAccess) {
	defer func() {
		if a.ai != nil {
			a.ai.reconcile()
		}
	}()
	a.rec.mu.Lock()
	defer a.rec.mu.Unlock()
	target := a.rec.byID[name]
	if target == nil || !access.allows(target.Group) {
		sendJSON(w, 404, map[string]string{"error": "Kamera tidak ditemukan"})
		return
	}
	if !target.managed {
		sendJSON(w, 403, map[string]string{"error": "Hapus kamera ini dari konfigurasi asalnya"})
		return
	}
	if err := a.store.delete(r.Context(), name); err != nil {
		sendJSON(w, 500, map[string]string{"error": "Kamera tidak dapat dihapus"})
		return
	}
	if target.cancel != nil {
		target.cancel()
	}
	a.live.stop(name)
	a.web.stop(name + "-record")
	a.web.stop(name + "-live")
	a.rec.relay.configure(name+"-record", "", false)
	a.rec.relay.configure(name+"-live", "", false)
	delete(a.rec.byID, name)
	if a.ai != nil {
		a.ai.mu.Lock()
		delete(a.ai.cameras, name)
		a.ai.mu.Unlock()
	}
	a.rec.cameras = slices.DeleteFunc(a.rec.cameras, func(item *camera) bool { return item == target })
	sendJSON(w, 200, map[string]bool{"ok": true})
}

func (a *application) control(ctx context.Context, name, action string, access userAccess) (bool, error) {
	live := action == "live-on" || action == "live-off"
	enabled := action == "start" || action == "live-on"
	if !live && action != "start" && action != "stop" && action != "restart" {
		return false, nil
	}
	a.rec.mu.Lock()
	defer a.rec.mu.Unlock()
	c := a.rec.byID[name]
	if c == nil || !access.allows(c.Group) {
		return false, nil
	}
	current := c.enabled
	if live {
		current = c.liveEnabled
	}
	if c.managed && action != "restart" && current != enabled {
		if err := a.store.setEnabled(ctx, []string{c.ID}, live, enabled); err != nil {
			return false, err
		}
	}
	if live {
		c.liveEnabled = enabled
		if !enabled {
			a.live.stop(c.ID)
			a.web.stop(c.ID + "-live")
		}
		a.rec.syncRelay(c)
		return true, nil
	}
	if action == "restart" && !c.enabled {
		return true, nil
	}
	if action != "start" && c.cancel != nil {
		c.cancel()
	}
	if action != "start" || !c.enabled {
		c.lastError = ""
		c.resetRecordRetry()
	}
	c.enabled = action != "stop"
	if c.RecordSchedule.Enabled {
		c.refreshRecordingSchedule(time.Now().In(a.rec.tz))
	}
	if !c.enabled {
		a.web.stop(c.ID + "-record")
	}
	if action != "start" {
		c.recordFailed = false
	}
	a.rec.syncRelay(c)
	return true, nil
}

type cameraStatus struct {
	ID               string `json:"id"`
	Label            string `json:"label"`
	Group            string `json:"group"`
	GroupLabel       string `json:"group_label,omitempty"`
	Status           string `json:"status"`
	Enabled          bool   `json:"enabled"`
	LiveEnabled      bool   `json:"live_enabled"`
	DetectionEnabled bool   `json:"detection_enabled,omitempty"`
	LiveOrder        int    `json:"live_order"`
	Offline          bool   `json:"offline"`
	Connection       string `json:"connection"`
	Error            string `json:"error"`
	LastSegment      string `json:"last_segment"`
	RecordName       string `json:"record_name,omitempty"`
	LiveName         string `json:"live_name,omitempty"`
	Managed          bool   `json:"managed"`
	RecordingPath    string `json:"recording_path"`
	RetentionDays    int    `json:"retention_days"`
}

func (a *application) status(w http.ResponseWriter, token string, access userAccess) {
	a.rec.mu.Lock()
	cameras := make([]cameraStatus, 0, len(a.rec.cameras))
	for _, c := range a.rec.cameras {
		if !access.allows(c.Group) {
			continue
		}
		if !access.Superadmin {
			state := cameraStatus{ID: c.ID, Label: c.Label, Group: c.Group, GroupLabel: c.groupLabel,
				LiveEnabled: c.liveEnabled, LiveOrder: c.liveOrder}
			if c.managed {
				state.LiveName = c.Label + "-live"
			}
			cameras = append(cameras, state)
			continue
		}
		state := cameraStatus{ID: c.ID, Label: c.Label, Group: c.Group, GroupLabel: c.groupLabel, Enabled: c.enabled, LiveEnabled: c.liveEnabled, LiveOrder: c.liveOrder,
			Error: c.lastError, Status: "Mencoba ulang", RecordingPath: c.output, RetentionDays: c.RetentionDays}
		if c.managed {
			state.Managed = true
			state.RecordName = c.Label + "-record"
			state.LiveName = c.Label + "-live"
		}
		var writing bool
		state.LastSegment, writing = c.recordingStatus()
		if writing {
			state.Status = "Merekam"
		}
		switch {
		case !c.enabled:
			state.Status = "Berhenti"
		case c.unavailable:
			state.Status = "Stream tidak tersedia di go2rtc"
		case c.scheduled:
			state.Status = "Di luar jadwal"
		case c.cancel != nil && state.Status != "Merekam":
			state.Status = "Menunggu video"
		}
		recording := state.Status == "Merekam"
		if recording {
			c.recordFailed = false
		}
		var liveReceiving, liveFailed bool
		if c.liveEnabled {
			liveReceiving, liveFailed = a.live.health(c.ID)
			if a.rec.relay.liveRetryState(c.ID + "-live").blocked(time.Now()) {
				liveReceiving, liveFailed = false, true
			}
		}
		state.Offline = c.unavailable || (!recording && !liveReceiving &&
			(liveFailed || (c.enabled && !c.scheduled && c.recordFailed)))
		switch {
		case state.Offline:
			state.Connection = "offline"
		case recording || liveReceiving:
			state.Connection = "online"
		case (!c.enabled || c.scheduled) && !c.liveEnabled:
			state.Connection = "stopped"
		default:
			state.Connection = "pending"
		}
		cameras = append(cameras, state)
	}
	discoveryError := a.rec.discoveryError
	a.rec.mu.Unlock()
	if access.Superadmin && a.ai != nil {
		a.ai.mu.Lock()
		for i := range cameras {
			cameras[i].DetectionEnabled = a.ai.cameras[cameras[i].ID].Enabled
		}
		a.ai.mu.Unlock()
	}
	if !access.Superadmin {
		discoveryError = ""
	}
	configs := a.rec.storageConfigs()
	disks := make([]diskUsage, 0, len(configs))
	for _, disk := range configs {
		if !access.Superadmin {
			break
		}
		usage := a.rec.usage(disk)
		usage.Pruning = a.rec.storagePruning(usage, true)
		disks = append(disks, usage)
	}
	sendJSON(w, 200, map[string]any{"cameras": cameras, "disks": disks, "default_storage": a.defaultStorage, "account": access,
		"token": token, "discovery_error": discoveryError, "timezone": a.rec.cfg.Timezone})
}

func main() {
	if len(os.Args) == 4 && os.Args[1] == "lan-proxy" {
		log.Fatal(lanProxy(os.Args[2], os.Args[3]))
	}
	if len(os.Args) == 3 && os.Args[1] == "export" {
		if err := exportPublic(os.Args[2]); err != nil {
			log.Fatal(err)
		}
		return
	}
	configPath, configMode := env("CCTV_CONFIG_FILE", "/config/cameras.json"), os.Getenv("CCTV_CONFIG_MODE")
	original, err := readRuntimeConfig(configPath, configMode)
	if err != nil {
		log.Fatal("konfigurasi kamera atau storage tidak dapat dibaca")
	}
	stateDir := env("CCTV_STATE_DIR", "/state")
	store, err := openCameraStore(stateDir)
	if err != nil {
		log.Fatal("Database kamera tidak dapat dibuka: ", err)
	}
	defer store.db.Close()
	runtime, restoredKey, err := store.restoredRuntime(original)
	if err != nil {
		log.Fatal("Konfigurasi hasil pemulihan tidak dapat dimuat: ", err)
	}
	rec, discovery, defaultStorage, err := runtime.recorder("/recordings")
	if err != nil {
		log.Fatal(err)
	}
	if len(os.Args) > 1 {
		if len(os.Args) != 3 || os.Args[1] != "prune" || (os.Args[2] != "--dry-run" && os.Args[2] != "--apply") {
			log.Fatal("penggunaan: maxsi-nvr prune --dry-run|--apply")
		}
		if discovery != nil {
			rec, err = discovery.discover(context.Background(), &http.Client{Timeout: 5 * time.Second}, "/recordings")
			if err != nil {
				log.Fatal(err)
			}
		}
		if err := rec.restoreState(store, defaultStorage); err != nil {
			log.Fatal("Pengaturan dari database tidak dapat dimuat: ", err)
		}
		if err := rec.prune(context.Background(), os.Args[2] == "--dry-run"); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := rec.restoreState(store, defaultStorage); err != nil {
		log.Fatal("Pengaturan dari database tidak dapat dimuat: ", err)
	}
	users, err := loadUsers(store, env("CCTV_USERNAME", "admin"), env("CCTV_PASSWORD", "admin"))
	if err != nil {
		log.Fatal("Akun pengguna tidak dapat dimuat: ", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var key []byte
	if restoredKey == "" {
		key, err = relaySecret(stateDir)
	} else {
		key, err = hex.DecodeString(restoredKey)
		if err == nil && len(key) != 32 {
			err = errors.New("panjang kunci relay tidak valid")
		}
	}
	if err != nil {
		log.Fatal("Kunci relay tidak dapat dimuat: ", err)
	}
	relay, err := startStreamRelay(ctx, env("CCTV_RELAY_LISTEN", ":8554"), os.Getenv("CCTV_RELAY_HOST"), os.Getenv("CCTV_RELAY_PORT"), key)
	if err != nil {
		log.Fatal("Relay RTSP tidak dapat dijalankan: ", err)
	}
	defer relay.server.Close()
	rec.relay = relay
	rtc, err := startWebRTC(ctx, ":"+env("CCTV_WEBRTC_PORT", "49183"), env("CCTV_WEBRTC_IP", "127.0.0.1"))
	if err != nil {
		log.Printf("WebRTC tidak dapat dijalankan: %v", err)
	}
	web, err := newWebStreams(ctx, rtc, store)
	if err != nil {
		log.Fatal("Kunci relay web tidak dapat dimuat: ", err)
	}
	ai, err := newAIManager(ctx, rec, store, stateDir)
	if err != nil {
		log.Fatal("Pengaturan deteksi tidak dapat dimuat: ", err)
	}
	telegram, err := newTelegramNotifier(ctx, rec, store)
	if err != nil {
		log.Fatal("Pengaturan Telegram tidak dapat dimuat: ", err)
	}
	ai.telegram = telegram
	app := &application{ai: ai, telegram: telegram, rec: rec, store: store, defaultStorage: defaultStorage, live: &liveViews{ctx: ctx, relay: relay, views: make(map[string]*view)},
		web: web, sessions: make(map[string]session), users: users, runtime: runtime,
		configPath: configPath, configMode: configMode, shutdown: stop}
	if discovery != nil {
		rec.discoveryError = "Memuat daftar kamera dari go2rtc…"
		go app.refreshDevices(ctx, discovery)
	}
	server := &http.Server{Addr: ":8080", Handler: app, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Print(err)
			stop()
		}
	}()
	go func() {
		timer := time.NewTicker(30 * time.Second)
		defer timer.Stop()
		nextExpiry := time.Now()
		for {
			select {
			case now := <-timer.C:
				expire := !now.Before(nextExpiry)
				if err := rec.pruneStorage(ctx, false, expire); err != nil {
					log.Printf("pruning: %v", err)
				} else if expire {
					nextExpiry = now.Add(time.Hour)
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	ticks := time.NewTicker(time.Second)
	defer ticks.Stop()
	for ctx.Err() == nil {
		rec.tick(ctx, time.Now())
		ai.reconcile()
		select {
		case <-ticks.C:
		case <-ctx.Done():
		}
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
	rec.wg.Wait()
}
