package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type devicePlacement struct {
	Label          string         `yaml:"label"`
	Group          string         `yaml:"group"`
	Storage        string         `yaml:"storage"`
	Folder         string         `yaml:"folder"`
	AutoStart      bool           `yaml:"auto_start"`
	LiveAutoStart  bool           `yaml:"live_auto_start"`
	RetentionDays  int            `yaml:"retention_days"`
	Off            []offHours     `yaml:"off_hours"`
	RecordSchedule weeklySchedule `yaml:"record_schedule,omitempty"`
	LiveStream     string         `yaml:"live_stream"`
	Ignore         bool           `yaml:"ignore"`
}

type discoveryConfig struct {
	config         `yaml:",inline"`
	Go2RTC         relayConfig                `yaml:"go2rtc"`
	DefaultStorage string                     `yaml:"default_storage"`
	Devices        map[string]devicePlacement `yaml:"devices"`
}

type relayConfig struct {
	API  string `yaml:"api_url"`
	RTSP string `yaml:"rtsp_url"`
}

func loadDiscovery(data []byte) (*discoveryConfig, error) {
	discovery := &discoveryConfig{config: defaultConfig(), DefaultStorage: "default"}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(discovery); err != nil {
		return nil, errors.New("format atau field storage.yaml tidak valid")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("storage.yaml harus berisi satu dokumen YAML")
	}
	for _, entry := range []struct {
		address, scheme, secure string
	}{
		{discovery.Go2RTC.API, "http", "https"},
		{discovery.Go2RTC.RTSP, "rtsp", "rtsps"},
	} {
		u, err := url.Parse(entry.address)
		if err != nil || u.Hostname() == "" || (u.Scheme != entry.scheme && u.Scheme != entry.secure) ||
			u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("alamat go2rtc di storage.yaml tidak valid")
		}
	}
	storageNames := map[string]bool{}
	for _, disk := range discovery.Storages {
		storageNames[disk.Name] = true
	}
	if !storageNames[discovery.DefaultStorage] {
		return nil, errors.New("default_storage harus menunjuk ke disk di daftar storage")
	}
	for name, placement := range discovery.Devices {
		if placement.Storage != "" && !storageNames[placement.Storage] {
			return nil, fmt.Errorf("disk untuk stream %q belum ada di daftar storage", name)
		}
		if err := placement.RecordSchedule.validate(); err != nil {
			return nil, fmt.Errorf("jadwal stream %q: %w", name, err)
		}
	}
	return discovery, nil
}

func (d *discoveryConfig) list(ctx context.Context, client *http.Client) ([]cameraConfig, error) {
	endpoint, _ := url.Parse(d.Go2RTC.API)
	endpoint = endpoint.JoinPath("api", "streams")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, errors.New("alamat API go2rtc tidak dapat digunakan")
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("API go2rtc belum dapat dihubungi")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API go2rtc mengembalikan HTTP %d", response.StatusCode)
	}
	var streams map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&streams); err != nil || streams == nil {
		return nil, errors.New("daftar stream go2rtc tidak valid")
	}
	return d.cameraConfigs(streams), nil
}

var unsafeIDCharacters = regexp.MustCompile(`[^a-z0-9_-]+`)

func discoveredID(name string) string {
	if identifier.MatchString(name) {
		return name
	}
	slug := strings.Trim(unsafeIDCharacters.ReplaceAllString(strings.ToLower(name), "-"), "-_")
	if slug == "" {
		slug = "kamera"
	}
	if len(slug) > 47 {
		slug = slug[:47]
	}
	hash := sha256.Sum256([]byte(name))
	return fmt.Sprintf("%s-%x", slug, hash[:6])
}

func streamAddress(base, name string) string {
	address, _ := url.Parse(base)
	address.RawPath = strings.TrimRight(address.EscapedPath(), "/") + "/" + url.PathEscape(name)
	address.Path = strings.TrimRight(address.Path, "/") + "/" + name
	return address.String()
}

var liveSuffixes = []string{"-live", "_live", "live"}

func (d *discoveryConfig) cameraConfigs(streams map[string]json.RawMessage) []cameraConfig {
	has := func(name string) bool {
		_, exists := streams[name]
		return exists && name != "" && name != "." && name != ".."
	}
	previewOnly := make(map[string]bool)
	names := make([]string, 0, len(streams))
	for name := range streams {
		if name == "" || name == "." || name == ".." {
			continue
		}
		names = append(names, name)
		for _, suffix := range liveSuffixes {
			if base, found := strings.CutSuffix(name, suffix); found && base != "" && has(base) {
				previewOnly[name] = true
			}
		}
		if live := d.Devices[name].LiveStream; live != "" && live != name {
			previewOnly[live] = true
		}
	}
	sort.Strings(names)
	cameras := make([]cameraConfig, 0, len(names))
	for _, name := range names {
		device, pinned := d.Devices[name]
		if device.Ignore || (previewOnly[name] && !pinned) {
			continue
		}
		live := device.LiveStream
		if live == "" {
			for _, suffix := range liveSuffixes {
				if has(name + suffix) {
					live = name + suffix
					break
				}
			}
		}
		if !has(live) {
			live = name
		}
		if device.Label == "" {
			device.Label = name
		}
		if device.Storage == "" {
			device.Storage = d.DefaultStorage
		}
		cameras = append(cameras, cameraConfig{
			ID: discoveredID(name), Label: device.Label, Group: device.Group,
			URL: streamAddress(d.Go2RTC.RTSP, name), LiveURL: streamAddress(d.Go2RTC.RTSP, live),
			Storage: device.Storage, Folder: device.Folder, AutoStart: device.AutoStart,
			LiveAutoStart: device.LiveAutoStart, RetentionDays: device.RetentionDays, Off: device.Off,
			RecordSchedule: device.RecordSchedule,
		})
	}
	return cameras
}

func (d *discoveryConfig) discover(ctx context.Context, client *http.Client, root string) (*recorder, error) {
	cameras, err := d.list(ctx, client)
	if err != nil {
		return nil, err
	}
	cfg := d.config
	cfg.Cameras = cameras
	return newConfiguredRecorder(cfg, root)
}

func (a *application) refreshDevices(ctx context.Context, discovery *discoveryConfig) {
	client := &http.Client{Timeout: 5 * time.Second}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		fresh, err := discovery.discover(ctx, client, a.rec.root)
		a.rec.mu.Lock()
		if err != nil {
			if ctx.Err() == nil && a.rec.discoveryError != err.Error() {
				log.Printf("go2rtc: %v", err)
				a.rec.discoveryError = err.Error()
			}
		} else {
			a.rec.discoveryError = ""
			for _, camera := range a.rec.cameras {
				if camera.managed {
					continue
				}
				discovered := fresh.byID[camera.ID]
				camera.unavailable = discovered == nil
				if camera.unavailable || camera.LiveURL != discovered.LiveURL {
					a.live.stop(camera.ID)
					a.web.stop(camera.ID + "-live")
				}
				if discovered != nil {
					camera.LiveURL = discovered.LiveURL
				}
			}
			for _, camera := range fresh.cameras {
				if a.rec.byID[camera.ID] == nil {
					a.rec.registerCamera(camera)
				}
			}
		}
		a.rec.mu.Unlock()
		select {
		case <-ticker.C:
		case <-ctx.Done():
		}
	}
}
