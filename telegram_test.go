package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTelegramSettingsDefaultOffAndKeepTokenPrivate(t *testing.T) {
	store, err := openCameraStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n, err := newTelegramNotifier(ctx, &recorder{}, store)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, route, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		n.serve(rec, httptest.NewRequest(method, route, strings.NewReader(body)))
		return rec
	}
	const token = "123:abcdefghijklmnopqrst"
	if n.run != nil {
		t.Fatal("Telegram started by default")
	}
	if rec := request(http.MethodPost, "/api/settings/telegram", `{"enabled":true}`); rec.Code != 400 {
		t.Fatalf("missing credentials status = %d", rec.Code)
	}
	if rec := request(http.MethodPost, "/api/settings/telegram", `{"bot_token":"`+token+`","chat_id":"-10012345","detection":true}`); rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if rec := request(http.MethodGet, "/api/settings/telegram", ""); strings.Contains(rec.Body.String(), token) ||
		!strings.Contains(rec.Body.String(), `"has_token":true`) {
		t.Fatalf("unexpected settings response: %s", rec.Body)
	}
	sent := make(chan string, 1)
	n.send = func(_ context.Context, cfg telegramConfig, message string) error {
		if cfg.Token == token && cfg.Chat == "-10012345" {
			sent <- message
		}
		return nil
	}
	// Keeping a valid chat ID and leaving the token blank preserves the stored token.
	if rec := request(http.MethodPost, "/api/settings/telegram", `{"enabled":true,"detection":true,"chat_id":"-10012345"}`); rec.Code != 200 {
		t.Fatalf("enable: %d %s", rec.Code, rec.Body)
	}
	oldRun := n.run
	event := aiEvent{Camera: "front", Label: "Pintu", Object: "person"}
	n.detect(event)
	n.detect(event)
	select {
	case message := <-sent:
		if !strings.Contains(message, "person di kamera Pintu") {
			t.Fatal(message)
		}
	case <-time.After(time.Second):
		t.Fatal("no detection message")
	}
	if len(oldRun.messages) != 0 {
		t.Fatal("duplicate detection message was queued")
	}
	if rec := request(http.MethodPost, "/api/settings/telegram", `{"enabled":false,"detection":true,"chat_id":"-10012345"}`); rec.Code != 200 {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body)
	}
	n.detect(event)
	if n.run != nil || oldRun.Err() == nil {
		t.Fatal("disabling did not cancel Telegram")
	}
	reopened, err := newTelegramNotifier(ctx, &recorder{}, store)
	if err != nil || reopened.run != nil || reopened.cfg.Token != token {
		t.Fatalf("disabled settings did not survive reload: %v", err)
	}
	if rec := request(http.MethodPost, "/api/settings/telegram/test", ""); rec.Code != 200 {
		t.Fatalf("explicit Telegram test: %d", rec.Code)
	}
}

func TestTelegramOfflineWaitsForSecondFailureAndRearmsAfterRecovery(t *testing.T) {
	run := &telegramRun{Context: context.Background(), messages: make(chan string, 4)}
	cameras := []telegramCamera{{id: "front", label: "Pintu depan"}}
	failures := run.checkOffline(cameras, nil)
	if len(run.messages) != 0 {
		t.Fatal("notified on the first failure")
	}
	failures = run.checkOffline(cameras, failures)
	failures = run.checkOffline(cameras, failures)
	if len(run.messages) != 1 || <-run.messages != "MAXsi NVR\nKamera Pintu depan offline." {
		t.Fatal("expected exactly one offline notice")
	}
	cameras[0].available = true
	failures = run.checkOffline(cameras, failures)
	cameras[0].available = false
	failures = run.checkOffline(cameras, failures)
	if len(run.messages) != 0 {
		t.Fatal("notified on the first failure after recovery")
	}
	run.checkOffline(cameras, failures)
	if len(run.messages) != 1 {
		t.Fatal("no alert after the camera recovered and failed again")
	}
}

func TestSendTelegramMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bot123:abcdefghijklmnopqrst/sendMessage" || r.Method != http.MethodPost ||
			r.FormValue("chat_id") != "-10012345" || r.FormValue("text") != "Kamera offline" {
			t.Error("unexpected Telegram request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	cfg := telegramConfig{Token: "123:abcdefghijklmnopqrst", Chat: "-10012345"}
	if err := sendTelegramMessage(context.Background(), server.Client(), server.URL, cfg, "Kamera offline"); err != nil {
		t.Fatal(err)
	}
}
