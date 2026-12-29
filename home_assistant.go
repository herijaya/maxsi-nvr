package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed home-assistant-addon/maxsi_nvr/config.yaml home-assistant-addon/maxsi_nvr/Dockerfile home-assistant-addon/maxsi_nvr/DOCS.md
//go:embed home-assistant-addon/maxsi_nvr/main.go home-assistant-addon/maxsi_nvr/index.html home-assistant-addon/maxsi_nvr/panel.css
//go:embed home-assistant-addon/maxsi_nvr/panel.js home-assistant-addon/maxsi_nvr/watch.js
var homeAssistantAddon embed.FS

//go:embed custom_components/maxsi_nvr/__init__.py custom_components/maxsi_nvr/config_flow.py custom_components/maxsi_nvr/const.py custom_components/maxsi_nvr/streams.py
//go:embed custom_components/maxsi_nvr/manifest.json custom_components/maxsi_nvr/strings.json custom_components/maxsi_nvr/translations/en.json
//go:embed custom_components/maxsi_nvr/frontend/maxsi-nvr-card.js custom_components/maxsi_nvr/frontend/player.js custom_components/maxsi_nvr/frontend/detections.js custom_components/maxsi_nvr/brand/icon.png
//go:embed custom_components/maxsi_nvr/frontend/live-grid.js
var homeAssistantIntegration embed.FS

func downloadHomeAssistantAddon(w http.ResponseWriter) {
	files, err := fs.Sub(homeAssistantAddon, "home-assistant-addon")
	if err != nil {
		http.Error(w, "Could not package the Home Assistant add-on", http.StatusInternalServerError)
		return
	}
	downloadHomeAssistantPackage(w, files, "maxsi-nvr-ha-addon.zip")
}

func downloadHomeAssistantPackage(w http.ResponseWriter, files fs.FS, filename string) {
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	addErr := archive.AddFS(files)
	if closeErr := archive.Close(); addErr != nil || closeErr != nil {
		http.Error(w, "Could not package Home Assistant files", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	sendFile(w, http.StatusOK, "application/zip", buffer.Bytes())
}

type homeAssistantSettings struct {
	Enabled bool   `json:"enabled"`
	Origin  string `json:"origin"`
}

var originHostname = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*$`)
var aliasSeparators = regexp.MustCompile(`[^a-z0-9_-]+`)

const haStreamPath = "/api/home-assistant/streams"
const haDetectionPath = "/api/home-assistant/detections"

type homeAssistantCamera struct {
	Label       string `json:"label"`
	Live        string `json:"live"`
	Record      string `json:"record"`
	ID          string `json:"id"`
	Group       string `json:"group"`
	GroupLabel  string `json:"group_label"`
	LiveOrder   int    `json:"live_order"`
	LiveEnabled bool   `json:"live_enabled"`
}

func (r *recorder) homeAssistantCameras() []homeAssistantCamera {
	r.mu.Lock()
	defer r.mu.Unlock()
	cameras := make([]homeAssistantCamera, 0, len(r.cameras))
	aliases := make(map[string]int)
	for _, c := range r.cameras {
		name := strings.Trim(aliasSeparators.ReplaceAllString(strings.ToLower(c.Label), "_"), "_-")
		aliases[name]++
		cameras = append(cameras, homeAssistantCamera{
			Label: c.Label, Live: name, ID: c.ID, Group: c.Group,
			GroupLabel: c.groupLabel, LiveOrder: c.liveOrder, LiveEnabled: c.liveEnabled,
		})
	}
	for i := range cameras {
		c := &cameras[i]
		name := c.Live
		if !identifier.MatchString(name) || aliases[name] > 1 || (r.byID[name] != nil && name != c.ID) {
			name = c.ID
		}
		c.Live, c.Record = name+"_live", name+"_record"
	}
	return cameras
}

func (s *cameraStore) loadHomeAssistantKey(ctx context.Context) (string, error) {
	var key string
	err := s.db.QueryRowContext(ctx, "SELECT access_key FROM home_assistant_access WHERE id=1").Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return key, err
}

func (a *application) manageHomeAssistantKey(w http.ResponseWriter, r *http.Request) {
	if a.web == nil {
		sendJSON(w, 503, map[string]string{"error": "Relay web belum tersedia"})
		return
	}
	if !slices.Contains([]string{http.MethodGet, http.MethodPost, http.MethodDelete}, r.Method) {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	a.web.mu.Lock()
	key := a.web.haGrant.key
	if r.Method != http.MethodGet {
		key = ""
		if r.Method == http.MethodPost {
			key = randomToken(32)
		}
		_, err := a.store.db.ExecContext(r.Context(), `INSERT INTO home_assistant_access(id, access_key)
			VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET access_key=excluded.access_key`, key)
		if err != nil {
			a.web.mu.Unlock()
			sendJSON(w, 500, map[string]string{"error": "Kunci Home Assistant tidak dapat disimpan"})
			return
		}
		if a.web.haGrant.cancel != nil {
			a.web.haGrant.cancel()
		}
		a.web.haGrant = webShareGrant{}
		if key != "" {
			a.web.haGrant = a.web.newGrant(key)
		}
	}
	a.web.mu.Unlock()
	sendJSON(w, http.StatusOK, map[string]any{"key": key, "cameras": a.rec.homeAssistantCameras()})
}

func (a *application) handleHomeAssistantRelay(w http.ResponseWriter, r *http.Request) bool {
	isList := r.URL.Path == haStreamPath
	rest, isMedia := strings.CutPrefix(r.URL.Path, haStreamPath+"/")
	detection, isDetectionImage := strings.CutPrefix(r.URL.Path, haDetectionPath+"/")
	isDetectionList := r.URL.Path == haDetectionPath
	if !isList && !isMedia && !isDetectionList && !isDetectionImage {
		return false
	}
	if a.web == nil || a.rec == nil || a.rec.relay == nil {
		sendJSON(w, 503, map[string]string{"error": "Relay web belum tersedia"})
		return true
	}
	a.web.mu.Lock()
	grant := a.web.haGrant
	a.web.mu.Unlock()
	bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if grant.key == "" || subtle.ConstantTimeCompare([]byte(bearer), []byte(grant.key)) != 1 {
		sendJSON(w, http.StatusUnauthorized, map[string]string{"error": "Kunci Home Assistant tidak valid"})
		return true
	}
	if isList && r.Method == http.MethodGet {
		sendJSON(w, http.StatusOK, map[string]any{"cameras": a.rec.homeAssistantCameras()})
		return true
	}
	if isDetectionList || isDetectionImage {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return true
		}
		if a.ai == nil {
			sendJSON(w, 503, map[string]string{"error": "Deteksi AI belum tersedia"})
			return true
		}
		access := userAccess{Superadmin: true}
		w.Header().Set("Cache-Control", "no-store")
		if isDetectionList {
			a.ai.eventHistory(w, r, access)
		} else if id, ok := strings.CutSuffix(detection, "/image"); ok && aiEventID.MatchString(id) {
			a.ai.eventImage(w, r, id, access)
		} else {
			http.NotFound(w, r)
		}
		return true
	}
	name, resource, split := strings.Cut(rest, "/")
	if split && ((r.Method == http.MethodPost && resource == "whep") ||
		(r.Method == http.MethodGet && (resource == "live.mp4" || resource == "index.m3u8" || resource == "init.mp4" || resource == "frame.jpg" || hlsSegmentName.MatchString(resource)))) {
		for _, c := range a.rec.homeAssistantCameras() {
			source := ""
			switch name {
			case c.Live, c.ID + "_live":
				source = "live"
			case c.Record, c.ID + "_record":
				source = "record"
			default:
				continue
			}
			request := r.Clone(r.Context())
			request.URL.Path = "/stream/" + c.ID + "/" + resource
			request.URL.RawPath = ""
			request.URL.RawQuery = url.Values{"source": {source}}.Encode()
			return a.handleWebStream(w, request, "", session{}, grant.ctx)
		}
	}
	sendJSON(w, 404, map[string]string{"error": "Nama stream Home Assistant tidak ditemukan"})
	return true
}

func homeAssistantOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(host); ip != nil && strings.Contains(host, ":") {
		host = "[" + ip.String() + "]"
	} else if !originHostname.MatchString(host) {
		return ""
	}
	if port := u.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return ""
		}
		if (u.Scheme != "http" || number != 80) && (u.Scheme != "https" || number != 443) {
			host += ":" + strconv.Itoa(number)
		}
	}
	return u.Scheme + "://" + host
}

func (s *cameraStore) loadHomeAssistant(ctx context.Context) (homeAssistantSettings, error) {
	var cfg homeAssistantSettings
	err := s.db.QueryRowContext(ctx, "SELECT enabled, origin FROM home_assistant_settings WHERE id=1").Scan(&cfg.Enabled, &cfg.Origin)
	if errors.Is(err, sql.ErrNoRows) {
		return homeAssistantSettings{}, nil
	}
	return cfg, err
}

func (s *webStreams) homeAssistantConfig() homeAssistantSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.homeAssistant
}

func (a *application) manageHomeAssistant(w http.ResponseWriter, r *http.Request) {
	if a.web == nil {
		sendJSON(w, 503, map[string]string{"error": "Relay web belum tersedia"})
		return
	}
	if r.Method == http.MethodGet {
		sendJSON(w, 200, a.web.homeAssistantConfig())
		return
	}
	var cfg homeAssistantSettings
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cfg) != nil || decoder.Decode(new(any)) != io.EOF {
		sendJSON(w, 400, map[string]string{"error": "Pengaturan Home Assistant tidak valid"})
		return
	}
	if origin := homeAssistantOrigin(cfg.Origin); origin == "" && (cfg.Enabled || strings.TrimSpace(cfg.Origin) != "") {
		sendJSON(w, 400, map[string]string{"error": "Masukkan alamat Home Assistant berupa skema, host, dan port"})
		return
	} else {
		cfg.Origin = origin
	}
	a.web.mu.Lock()
	defer a.web.mu.Unlock()
	_, err := a.store.db.ExecContext(r.Context(), `INSERT INTO home_assistant_settings(id,enabled,origin)
		VALUES (1,?,?) ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled, origin=excluded.origin`, cfg.Enabled, cfg.Origin)
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Pengaturan Home Assistant tidak dapat disimpan"})
		return
	}
	a.web.homeAssistant = cfg
	sendJSON(w, 200, cfg)
}
