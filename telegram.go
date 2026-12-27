package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v4"
	"github.com/bluenviron/gortsplib/v4/pkg/base"
)

const telegramURL = "https://api.telegram.org"

var (
	telegramBotToken = regexp.MustCompile(`^[0-9]{1,20}:[A-Za-z0-9_-]{20,100}$`)
	telegramChatID   = regexp.MustCompile(`^(?:-?[0-9]{1,20}|@[A-Za-z0-9_]{5,32})$`)
)

type telegramConfig struct {
	Enabled   bool   `json:"enabled"`
	Offline   bool   `json:"offline"`
	Detection bool   `json:"detection"`
	Chat      string `json:"chat_id"`
	Token     string `json:"bot_token,omitempty"`
}

type telegramRun struct {
	context.Context
	cancel   context.CancelFunc
	config   telegramConfig
	messages chan string
	lastAI   map[string]time.Time
}

type telegramNotifier struct {
	ctx  context.Context
	rec  *recorder
	db   *sql.DB
	send func(context.Context, telegramConfig, string) error
	mu   sync.Mutex
	cfg  telegramConfig
	run  *telegramRun
}

func newTelegramNotifier(ctx context.Context, rec *recorder, store *cameraStore) (*telegramNotifier, error) {
	n := &telegramNotifier{ctx: ctx, rec: rec, db: store.db, send: sendTelegram}
	var cfg telegramConfig
	var data string
	err := n.db.QueryRow("SELECT data FROM telegram_settings WHERE id=1").Scan(&data)
	if err == nil {
		if err := json.Unmarshal([]byte(data), &cfg); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	n.apply(cfg)
	return n, nil
}

// apply is called at startup or with the notifier lock held.
func (n *telegramNotifier) apply(cfg telegramConfig) {
	if n.run != nil {
		n.run.cancel()
		n.run = nil
	}
	n.cfg = cfg
	if !cfg.Enabled || (!cfg.Offline && !cfg.Detection) {
		return
	}
	ctx, cancel := context.WithCancel(n.ctx)
	run := &telegramRun{Context: ctx, cancel: cancel, config: cfg, messages: make(chan string, 64)}
	n.run = run
	if cfg.Detection {
		run.lastAI = make(map[string]time.Time)
	}
	go n.deliver(run)
	if cfg.Offline {
		go n.watchOffline(run)
	}
}

func (run *telegramRun) enqueue(message string) bool {
	select {
	case <-run.Done():
		return false
	default:
	}
	select {
	case run.messages <- message:
		return true
	default:
		return false
	}
}

func (n *telegramNotifier) detect(event aiEvent) {
	n.mu.Lock()
	defer n.mu.Unlock()
	run := n.run
	if run == nil || !run.config.Detection {
		return
	}
	now := time.Now()
	key := event.Camera + ":" + event.Object
	if now.Sub(run.lastAI[key]) < time.Minute {
		return
	}
	if run.enqueue(fmt.Sprintf("MAXsi NVR\nDeteksi %s di kamera %s.", event.Object, event.Label)) {
		for key, when := range run.lastAI {
			if now.Sub(when) >= time.Minute {
				delete(run.lastAI, key)
			}
		}
		run.lastAI[key] = now
	}
}

func (n *telegramNotifier) deliver(run *telegramRun) {
	for {
		select {
		case <-run.Done():
			return
		case message := <-run.messages:
			if run.Err() != nil {
				return
			}
			if err := n.send(run, run.config, message); err != nil && run.Err() == nil {
				log.Printf("Telegram: %v", err)
			}
			timer := time.NewTimer(1100 * time.Millisecond)
			select {
			case <-run.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

type telegramCamera struct {
	id, label string
	addresses []string
	available bool
}

func (n *telegramNotifier) cameraHealth() []telegramCamera {
	n.rec.mu.Lock()
	defer n.rec.mu.Unlock()
	var cameras []telegramCamera
	for _, c := range n.rec.cameras {
		record := c.enabled && !c.scheduled
		if !record && !c.liveEnabled {
			continue
		}
		item := telegramCamera{id: c.ID, label: c.Label}
		if !c.unavailable {
			if record {
				item.addresses = append(item.addresses, c.URL)
				item.available = n.rec.relay.receiving(c.ID + "-record")
			}
			if c.liveEnabled {
				item.available = item.available || n.rec.relay.receiving(c.ID+"-live")
				if !record || c.LiveURL != c.URL {
					item.addresses = append(item.addresses, c.LiveURL)
				}
			}
		}
		cameras = append(cameras, item)
	}
	return cameras
}

func probeTelegramCamera(ctx context.Context, address string) bool {
	if ctx.Err() != nil {
		return false
	}
	endpoint, err := base.ParseURL(address)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	dialer := &net.Dialer{}
	client := &gortsplib.Client{
		ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second,
		DialContext: func(_ context.Context, network, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, address)
		},
	}
	if err := client.Start(endpoint.Scheme, endpoint.Host); err != nil {
		return false
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, client.Close)
	defer stop()
	_, _, err = client.Describe(endpoint)
	return err == nil
}

func (n *telegramNotifier) watchOffline(run *telegramRun) {
	failures := make(map[string]int)
	for run.Err() == nil {
		failures = run.checkOffline(n.cameraHealth(), failures)
		timer := time.NewTimer(time.Minute)
		select {
		case <-run.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (run *telegramRun) checkOffline(cameras []telegramCamera, failures map[string]int) map[string]int {
	next := make(map[string]int)
	for _, camera := range cameras {
		if run.Err() != nil {
			return next
		}
		available := camera.available
		for _, address := range camera.addresses {
			if available {
				break
			}
			available = probeTelegramCamera(run, address)
		}
		if available {
			continue
		}
		count := failures[camera.id]
		switch {
		case count == 0:
			count++
		case count == 1 && run.enqueue("MAXsi NVR\nKamera "+camera.label+" offline."):
			count++
		}
		next[camera.id] = count
	}
	return next
}

var telegramHTTP = &http.Client{
	Timeout: 5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func sendTelegram(ctx context.Context, cfg telegramConfig, message string) error {
	return sendTelegramMessage(ctx, telegramHTTP, telegramURL, cfg, message)
}

func sendTelegramMessage(ctx context.Context, client *http.Client, endpoint string, cfg telegramConfig, message string) error {
	form := url.Values{"chat_id": {cfg.Chat}, "text": {message}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/bot"+cfg.Token+"/sendMessage", strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("Permintaan Telegram tidak valid")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := client.Do(req)
	if err != nil {
		return errors.New("Telegram tidak dapat dihubungi")
	}
	defer res.Body.Close()
	var result struct {
		OK bool `json:"ok"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&result) != nil || !result.OK {
		return errors.New("Telegram menolak pesan. Periksa token bot dan akses ke chat.")
	}
	return nil
}

func (n *telegramNotifier) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		n.mu.Lock()
		cfg := n.cfg
		n.mu.Unlock()
		hasToken := cfg.Token != ""
		cfg.Token = ""
		sendJSON(w, 200, struct {
			telegramConfig
			HasToken bool `json:"has_token"`
		}{cfg, hasToken})
		return
	}
	if r.URL.Path == "/api/settings/telegram/test" {
		n.mu.Lock()
		cfg := n.cfg
		n.mu.Unlock()
		if cfg.Chat == "" || cfg.Token == "" {
			sendJSON(w, 400, map[string]string{"error": "Simpan token bot dan Chat ID terlebih dahulu"})
			return
		}
		if err := n.send(r.Context(), cfg, "MAXsi NVR\nPesan uji Telegram."); err != nil {
			sendJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		sendJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	var cfg telegramConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&cfg); err != nil {
		sendJSON(w, 400, map[string]string{"error": "Pengaturan Telegram tidak valid"})
		return
	}
	cfg.Token, cfg.Chat = strings.TrimSpace(cfg.Token), strings.TrimSpace(cfg.Chat)
	n.mu.Lock()
	defer n.mu.Unlock()
	if cfg.Token == "" {
		cfg.Token = n.cfg.Token
	}
	if (cfg.Token != "" && !telegramBotToken.MatchString(cfg.Token)) ||
		(cfg.Chat != "" && !telegramChatID.MatchString(cfg.Chat)) ||
		(cfg.Enabled && (cfg.Token == "" || cfg.Chat == "")) {
		sendJSON(w, 400, map[string]string{"error": "Periksa format token bot dan Chat ID"})
		return
	}
	data, err := json.Marshal(cfg)
	if err == nil {
		_, err = n.db.ExecContext(r.Context(), `INSERT INTO telegram_settings (id, data) VALUES (1, ?)
			ON CONFLICT(id) DO UPDATE SET data=excluded.data`, data)
	}
	if err != nil {
		sendJSON(w, 500, map[string]string{"error": "Pengaturan Telegram tidak dapat disimpan"})
		return
	}
	if cfg != n.cfg {
		n.apply(cfg)
	}
	sendJSON(w, 200, map[string]bool{"ok": true})
}
