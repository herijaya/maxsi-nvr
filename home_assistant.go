package main

import (
	"archive/zip"
	"bytes"
	"context"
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
	"strconv"
	"strings"
)

//go:embed home-assistant-addon/maxsi_nvr/config.yaml home-assistant-addon/maxsi_nvr/Dockerfile home-assistant-addon/maxsi_nvr/DOCS.md
//go:embed home-assistant-addon/maxsi_nvr/main.go home-assistant-addon/maxsi_nvr/index.html home-assistant-addon/maxsi_nvr/panel.css
//go:embed home-assistant-addon/maxsi_nvr/panel.js home-assistant-addon/maxsi_nvr/watch.js
var homeAssistantAddon embed.FS

func downloadHomeAssistantAddon(w http.ResponseWriter) {
	files, err := fs.Sub(homeAssistantAddon, "home-assistant-addon")
	if err != nil {
		http.Error(w, "Could not package the Home Assistant add-on", http.StatusInternalServerError)
		return
	}
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	addErr := archive.AddFS(files)
	if closeErr := archive.Close(); addErr != nil || closeErr != nil {
		http.Error(w, "Could not package the Home Assistant add-on", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="maxsi-nvr-ha-addon.zip"`)
	sendFile(w, http.StatusOK, "application/zip", buffer.Bytes())
}

type homeAssistantSettings struct {
	Enabled bool   `json:"enabled"`
	Origin  string `json:"origin"`
}

var originHostname = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*$`)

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
