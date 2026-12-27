package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed index.html panel.css panel.js watch.js
var assets embed.FS

var (
	panelTemplate = template.Must(template.ParseFS(assets, "index.html"))
	supervisor    = netip.MustParseAddr("172.30.32.2")
	ingressPath   = regexp.MustCompile(`^/api/hassio_ingress/[a-zA-Z0-9_-]+/?$`)
	watchPath     = regexp.MustCompile(`^/watch/([a-z0-9][a-z0-9_-]{0,63})/(?:auto|webrtc|mse)$`)
	shareKey      = regexp.MustCompile(`^[a-f0-9]{32}$`)
	segmentFile   = regexp.MustCompile(`^seg-[0-9]+\.m4s$`)
	playlistQuery = regexp.MustCompile(`(init\.mp4|seg-[0-9]+\.m4s)\?[^"\r\n]*`)
)

type options struct {
	NVRURL  string         `json:"nvr_url"`
	Streams []streamOption `json:"streams"`
}

type streamOption struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type stream struct {
	Name, Source string
	id, key      string
}

type panel struct {
	base    url.URL
	streams []stream
	client  *http.Client
}

func newPanel(cfg options) (*panel, error) {
	base, err := url.Parse(strings.TrimSpace(cfg.NVRURL))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Path != "" && base.Path != "/") {
		return nil, fmt.Errorf("nvr_url must be the HTTP or HTTPS origin of MAXsi NVR")
	}
	p := &panel{base: *base, client: &http.Client{
		Timeout: 18 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
	for i, entry := range cfg.Streams {
		u, err := url.Parse(strings.TrimSpace(entry.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			return nil, fmt.Errorf("stream %d needs a signed MAXsi NVR watch URL", i+1)
		}
		match := watchPath.FindStringSubmatch(u.Path)
		query := u.Query()
		key, source := query.Get("key"), query.Get("source")
		if source == "" {
			source = "live"
		}
		if len(match) == 0 || !shareKey.MatchString(key) || (source != "live" && source != "record") {
			return nil, fmt.Errorf("stream %d needs a signed MAXsi NVR watch URL", i+1)
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			return nil, fmt.Errorf("stream %d needs a name", i+1)
		}
		p.streams = append(p.streams, stream{Name: name, Source: source, id: match[1], key: key})
	}
	return p, nil
}

func (p *panel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || peer.Addr().Unmap() != supervisor {
		http.Error(w, "Home Assistant Ingress required", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch r.URL.Path {
	case "/":
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		base := r.Header.Get("X-Ingress-Path")
		if !ingressPath.MatchString(base) {
			http.Error(w, "Invalid Home Assistant Ingress path", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = panelTemplate.Execute(w, struct {
			Base    string
			Streams []stream
		}{strings.TrimSuffix(base, "/") + "/", p.streams})
	case "/panel.js", "/watch.js", "/panel.css":
		http.ServeFileFS(w, r, assets, strings.TrimPrefix(r.URL.Path, "/"))
	default:
		p.media(w, r)
	}
}

func (p *panel) media(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/media/")
	index, resource, split := strings.Cut(rest, "/")
	i, err := strconv.Atoi(index)
	if !ok || !split || err != nil || i < 0 || i >= len(p.streams) {
		http.NotFound(w, r)
		return
	}
	item := p.streams[i]
	switch {
	case resource == "whep" && r.Method == http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	case r.Method == http.MethodGet &&
		(resource == "index.m3u8" || resource == "init.mp4" || segmentFile.MatchString(resource) ||
			(resource == "frame.jpg" && item.Source == "live")):
	default:
		http.NotFound(w, r)
		return
	}
	upstream := p.base
	upstream.Path = "/stream/" + item.id + "/" + resource
	query := url.Values{"key": {item.key}, "source": {item.Source}}
	if resource == "frame.jpg" {
		query.Set("embed", "1")
	}
	upstream.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(r.Context(), r.Method, upstream.String(), r.Body)
	if err != nil {
		http.Error(w, "MAXsi NVR request failed", http.StatusBadGateway)
		return
	}
	if resource == "whep" {
		req.Header.Set("Content-Type", "application/sdp")
	}
	res, err := p.client.Do(req)
	if err != nil {
		http.Error(w, "MAXsi NVR is unreachable", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		http.Error(w, "MAXsi NVR relay returned a redirect", http.StatusBadGateway)
		return
	}
	if res.StatusCode >= 400 {
		sendStreamError(w, res)
		return
	}
	if contentType := res.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if resource == "index.m3u8" && res.StatusCode == http.StatusOK {
		content, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if err != nil {
			http.Error(w, "MAXsi NVR playlist could not be read", http.StatusBadGateway)
			return
		}
		// Segment requests go back to this proxy. Never include NVR keys in playlists.
		_, _ = w.Write(playlistQuery.ReplaceAll(content, []byte("$1")))
		return
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body)
}

func sendStreamError(w http.ResponseWriter, res *http.Response) {
	var status struct {
		Error   string `json:"error"`
		Retry   bool   `json:"live_retry"`
		RetryIn int    `json:"retry_in"`
		Stopped bool   `json:"stopped"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&status)
	status.Error = "Siaran MAXsi NVR tidak tersedia."
	if res.StatusCode == http.StatusConflict {
		status.Error = "Nyalakan sumber Live atau Rekam di MAXsi NVR."
	}
	if res.StatusCode == http.StatusNotFound {
		status.Error = "Tautan siaran tidak berlaku. Salin ulang dari Bagikan di MAXsi NVR."
	}
	if status.Retry {
		status.Error = "Kamera offline. Mencoba lagi nanti."
		if status.Stopped {
			status.Error = "Kamera offline. Percobaan otomatis dihentikan."
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.StatusCode)
	_ = json.NewEncoder(w).Encode(status)
}

func main() {
	data, err := os.ReadFile("/data/options.json")
	if err != nil {
		log.Fatal(err)
	}
	var cfg options
	if err := json.Unmarshal(data, &cfg); err != nil {
		log.Fatal("Invalid Home Assistant add-on configuration")
	}
	p, err := newPanel(cfg)
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Addr: ":8099", Handler: p, ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout: 45 * time.Second}
	log.Fatal(server.ListenAndServe())
}
