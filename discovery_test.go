package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLoadDevicesFromRelayAndMapStorage(t *testing.T) {
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/streams" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{
		"pintu":{"producers":[{"url":"rtsp://secret:password@camera/private"}]},
		"pintu-live":{},"gudang":{},"gudanglive":{},
		"camera.Back Yard":{},"samping":{},"sub-khusus":{},"abaikan":{}
	}`)
	}))
	defer relay.Close()
	data := []byte(fmt.Sprintf(`go2rtc:
  api_url: %s
  rtsp_url: rtsp://relay:8554
timezone: Asia/Jakarta
default_storage: default
storage:
  - name: default
  - name: arsip
    prune_start_percent: 85
    prune_stop_percent: 80
devices:
  pintu:
    storage: arsip
    group: depan
    folder: rumah
    off_hours: [{from: "18:30", to: "07:00"}]
  samping:
    live_stream: sub-khusus
  abaikan:
    ignore: true
`, relay.URL))
	cfg, err := loadDiscovery(data)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	rec, err := cfg.discover(context.Background(), relay.Client(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.cameras) != 4 {
		t.Fatalf("jumlah kamera = %d, ingin 4", len(rec.cameras))
	}
	pintu := rec.byID["pintu"]
	if pintu == nil || pintu.output != root+"/arsip/rumah/pintu" || pintu.Group != "depan" ||
		pintu.LiveURL != "rtsp://relay:8554/pintu-live" || len(pintu.Off) != 1 {
		t.Fatalf("pemetaan pintu salah: %#v", pintu)
	}
	if rec.byID["gudang"].LiveURL != "rtsp://relay:8554/gudanglive" ||
		rec.byID["samping"].LiveURL != "rtsp://relay:8554/sub-khusus" {
		t.Fatal("pasangan substream tidak ditemukan")
	}
	alias := rec.byID[discoveredID("camera.Back Yard")]
	if alias == nil || alias.URL != "rtsp://relay:8554/camera.Back%20Yard" {
		t.Fatalf("stream alias salah: %#v", alias)
	}
	for _, camera := range rec.cameras {
		if camera.enabled || strings.Contains(camera.URL, "secret") {
			t.Fatal("kamera baru aktif atau URL sumber bocor")
		}
	}
}
