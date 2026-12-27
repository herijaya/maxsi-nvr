package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (r *streamRelay) liveRetryState(path string) liveRetry {
	if r == nil {
		return liveRetry{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.liveRetry[path]
}

// A viewer can resume a stopped stream. Only changing the source or turning
// Live OFF can reset a cooldown that is still running.
func (r *streamRelay) resumeLive(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.liveRetry[path].stopped() {
		delete(r.liveRetry, path)
	}
}

func sendLiveRetry(w http.ResponseWriter, relay *streamRelay, path string) bool {
	state := relay.liveRetryState(path)
	now := time.Now()
	if !state.blocked(now) {
		return false
	}
	message := "Kamera offline. Mencoba lagi nanti."
	var seconds int
	if state.stopped() {
		message = "Kamera offline. Percobaan otomatis dihentikan."
	} else {
		seconds = int((state.next.Sub(now) + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
	}
	sendJSON(w, http.StatusServiceUnavailable, map[string]any{
		"error": message, "live_retry": true, "retry_in": seconds, "stopped": state.stopped(),
	})
	return true
}

func liveRetryCamera(path string) (string, bool) {
	suffix, ok := strings.CutPrefix(path, "/api/live/")
	id, found := strings.CutSuffix(suffix, "/retry")
	return id, ok && found && identifier.MatchString(id)
}

func (a *application) resumeCameraLive(w http.ResponseWriter, id string, access userAccess) {
	a.rec.mu.Lock()
	defer a.rec.mu.Unlock()
	camera := a.rec.byID[id]
	if camera == nil || !access.allows(camera.Group) {
		sendJSON(w, 404, map[string]string{"error": "Kamera tidak ditemukan"})
		return
	}
	if a.rec.relay == nil || !camera.liveEnabled || camera.unavailable {
		sendJSON(w, 409, map[string]string{"error": "Live OFF atau kamera tidak tersedia"})
		return
	}
	route := id + "-live"
	a.rec.relay.resumeLive(route)
	if !sendLiveRetry(w, a.rec.relay, route) {
		sendJSON(w, 200, map[string]bool{"ok": true})
	}
}
