package main

import (
	"context"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v4/pkg/base"
)

func TestLiveRetryUntilStopped(t *testing.T) {
	now := time.Now()
	var state liveRetry
	for _, wait := range liveRetryDelays {
		state = state.failed(now)
		if state.stopped() || !state.blocked(now) || state.next != now.Add(wait) || state.blocked(state.next) {
			t.Fatalf("unexpected delay after failure %d: %v", state.failures, state)
		}
		now = state.next
	}
	state = state.failed(now)
	if !state.stopped() || !state.blocked(now.Add(24*time.Hour)) {
		t.Fatalf("automatic retry continued: %v", state)
	}
}

func TestRelayLiveBackoffDoesNotBlockRecording(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := "rtsp://" + listener.Addr().String() + "/stream"
	listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	relay, err := startStreamRelay(ctx, "127.0.0.1:0", "", "", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer relay.server.Close()
	relay.configure("front-live", addr, true)
	relay.configure("front-record", addr, true)

	attempt := func(path string) {
		t.Helper()
		relay.mu.Lock()
		output, code := relay.output(path)
		relay.mu.Unlock()
		if code != base.StatusOK || output == nil {
			t.Fatalf("%s could not try: %v", path, code)
		}
		select {
		case <-output.source.ready:
		case <-time.After(time.Second):
			t.Fatal("offline pull did not return")
		}
	}

	attempt("front-live")
	rec := httptest.NewRecorder()
	if !sendLiveRetry(rec, relay, "front-live") || rec.Header().Get("Retry-After") != "15" {
		t.Fatalf("missing backoff response: %v", rec.Result())
	}
	relay.resumeLive("front-live")
	relay.mu.Lock()
	output, code := relay.output("front-live")
	relay.mu.Unlock()
	if output != nil || code != base.StatusServiceUnavailable {
		t.Fatal("a second viewer bypassed the cooldown")
	}

	attempt("front-record")
	for count := 1; count <= len(liveRetryDelays); count++ {
		relay.mu.Lock()
		state := relay.liveRetry["front-live"]
		state.next = time.Now().Add(-time.Second)
		relay.liveRetry["front-live"] = state
		relay.mu.Unlock()
		attempt("front-live")
	}
	rec = httptest.NewRecorder()
	if !sendLiveRetry(rec, relay, "front-live") || !strings.Contains(rec.Body.String(), `"stopped":true`) {
		t.Fatalf("missing stop response: %s", rec.Body)
	}
	relay.resumeLive("front-live")
	attempt("front-live")
	if state := relay.liveRetryState("front-live"); state.failures != 1 {
		t.Fatalf("manual restart did not reset failures: %v", state)
	}
	relay.configure("front-live", addr, false)
	relay.configure("front-live", addr, true)
	if state := relay.liveRetryState("front-live"); state.failures != 0 {
		t.Fatal("Live OFF/ON did not reset the cooldown")
	}
}
