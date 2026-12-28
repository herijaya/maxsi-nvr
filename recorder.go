package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"
)

var identifier = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var segment = regexp.MustCompile(`^cctv-\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}(?:-[0-9a-f]{8})?\.mkv$`)
var timestamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}\.mkv$`)

const stableRecordRun = time.Minute

var recordRetryIntervals = [...]time.Duration{
	time.Minute, 2 * time.Minute, 3 * time.Minute, 5 * time.Minute,
	10 * time.Minute, 15 * time.Minute, 30 * time.Minute, 45 * time.Minute, time.Hour,
}

type cameraConfig struct {
	ID             string         `json:"id"`
	Label          string         `json:"label"`
	Group          string         `json:"group"`
	URL            string         `json:"url"`
	LiveURL        string         `json:"live_url"`
	Storage        string         `json:"storage"`
	Folder         string         `json:"folder"`
	AutoStart      bool           `json:"auto_start"`
	LiveAutoStart  bool           `json:"live_auto_start"`
	RetentionDays  int            `json:"retention_days"`
	Off            []offHours     `json:"off_hours"`
	RecordSchedule weeklySchedule `json:"record_schedule"`
}

type offHours struct {
	From string `json:"from" yaml:"from"`
	To   string `json:"to" yaml:"to"`
}

type storageConfig struct {
	Name   string `json:"name" yaml:"name"`
	Start  int    `json:"prune_start_percent" yaml:"prune_start_percent"`
	Stop   int    `json:"prune_stop_percent" yaml:"prune_stop_percent"`
	Legacy bool   `json:"prune_legacy_files" yaml:"prune_legacy_files"`
}

type config struct {
	Timezone       string          `json:"timezone" yaml:"timezone"`
	SegmentSeconds int             `json:"segment_seconds" yaml:"segment_seconds"`
	PruneStart     int             `json:"prune_start_percent" yaml:"prune_start_percent"`
	PruneStop      int             `json:"prune_stop_percent" yaml:"prune_stop_percent"`
	Storages       []storageConfig `json:"storage" yaml:"storage"`
	Cameras        []cameraConfig  `json:"cameras" yaml:"-"`
}

type camera struct {
	cameraConfig
	groupLabel                      string
	liveOrder                       int
	root, output, suffix, lastError string
	enabled, liveEnabled, scheduled bool
	unavailable                     bool
	recordFailed                    bool
	managed                         bool
	namedDirectory                  bool
	process                         *exec.Cmd
	cancel                          context.CancelFunc
	retry                           time.Time
	retryStep                       int
}

type recorder struct {
	mu               sync.Mutex
	cfg              config
	tz               *time.Location
	root             string
	relay            *streamRelay
	cameras          []*camera
	byID             map[string]*camera
	wg               sync.WaitGroup
	discoveryError   string
	pruning          map[string]bool
	storageOverrides map[string]storagePolicy
}

func defaultConfig() config {
	return config{SegmentSeconds: 900, Timezone: "UTC", PruneStop: 75}
}

func newRecorder(raw []byte, root string) (*recorder, error) {
	cfg := defaultConfig()
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, errors.New("format cameras.json tidak valid")
	}
	return newConfiguredRecorder(cfg, root)
}

func newConfiguredRecorder(cfg config, root string) (*recorder, error) {
	tz, err := time.LoadLocation(cfg.Timezone)
	if err != nil || cfg.SegmentSeconds < 1 || cfg.SegmentSeconds > 86400 {
		return nil, errors.New("timezone atau segment_seconds tidak valid")
	}
	r := &recorder{cfg: cfg, root: root, tz: tz, byID: make(map[string]*camera), pruning: make(map[string]bool),
		storageOverrides: make(map[string]storagePolicy)}
	if len(cfg.Storages) == 0 {
		r.cfg.Storages = []storageConfig{{Name: "default", Start: cfg.PruneStart, Stop: cfg.PruneStop}}
	}
	storages := make(map[string]bool)
	for _, disk := range r.cfg.Storages {
		if !identifier.MatchString(disk.Name) || storages[disk.Name] ||
			(disk.Start != 0 && (disk.Stop < 1 || disk.Start <= disk.Stop || disk.Start > 99)) {
			return nil, errors.New("nama storage atau ambang pruning tidak valid")
		}
		storages[disk.Name] = true
	}
	for _, item := range cfg.Cameras {
		if !identifier.MatchString(item.ID) || r.byID[item.ID] != nil {
			return nil, errors.New("ID kamera tidak valid atau duplikat")
		}
		if item.RetentionDays < 0 || item.RetentionDays > 3650 {
			return nil, fmt.Errorf("masa simpan kamera %s harus 0–3650 hari", item.ID)
		}
		if err := item.RecordSchedule.validate(); err != nil {
			return nil, err
		}
		if item.LiveURL == "" {
			item.LiveURL = item.URL
		}
		for _, address := range []string{item.URL, item.LiveURL} {
			u, err := url.Parse(address)
			if err != nil || u.Hostname() == "" || (u.Scheme != "rtsp" && u.Scheme != "rtsps") {
				return nil, fmt.Errorf("URL RTSP kamera %s tidak valid", item.ID)
			}
		}
		if item.Storage == "" {
			item.Storage = "default"
		}
		if item.Label == "" {
			item.Label = item.ID
		}
		if !storages[item.Storage] || (item.Group != "" && !identifier.MatchString(item.Group)) ||
			(item.Folder != "" && !identifier.MatchString(item.Folder)) {
			return nil, fmt.Errorf("storage, folder, atau grup kamera %s tidak valid", item.ID)
		}
		for _, window := range item.Off {
			start, e1 := time.Parse("15:04", window.From)
			end, e2 := time.Parse("15:04", window.To)
			if e1 != nil || e2 != nil || start.Equal(end) ||
				start.Format("15:04") != window.From || end.Format("15:04") != window.To {
				return nil, fmt.Errorf("jadwal kamera %s tidak valid", item.ID)
			}
		}
		root := r.storagePath(item.Storage)
		if item.Folder != "" {
			root = filepath.Join(root, item.Folder)
		}
		c := &camera{cameraConfig: item, root: root,
			output: filepath.Join(root, item.ID), enabled: item.AutoStart, liveEnabled: item.LiveAutoStart}
		c.scheduled = c.isScheduledOff(time.Now().In(tz))
		r.cameras = append(r.cameras, c)
		r.byID[item.ID] = c
	}
	return r, nil
}

func (r *recorder) storagePath(name string) string {
	if name == "default" {
		return r.root
	}
	return filepath.Join(r.root, name)
}

func (r *recorder) storageMounted(name string) bool {
	if name == "default" {
		return true
	}
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 4 && fields[4] == r.storagePath(name) {
			return true
		}
	}
	return false
}

func (c *camera) isScheduledOff(now time.Time) bool {
	if !c.RecordSchedule.allows(now) {
		return true
	}
	clock := now.Format("15:04")
	for _, period := range c.Off {
		if period.From < period.To && clock >= period.From && clock < period.To ||
			period.From > period.To && (clock >= period.From || clock < period.To) {
			return true
		}
	}
	return false
}

func (c *camera) refreshRecordingSchedule(now time.Time) {
	wasScheduledOff := c.scheduled
	c.scheduled = c.isScheduledOff(now)
	if c.RecordSchedule.Enabled && wasScheduledOff && !c.scheduled {
		c.resetRecordRetry()
		c.lastError = ""
		c.recordFailed = false
	}
}

func (r *recorder) tick(ctx context.Context, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	localTime := now.In(r.tz)
	mounted := make(map[string]bool, len(r.cfg.Storages))
	for _, disk := range r.cfg.Storages {
		mounted[disk.Name] = r.storageMounted(disk.Name)
	}
	for _, c := range r.cameras {
		c.refreshRecordingSchedule(localTime)
		r.syncRelay(c)
		if !c.enabled || c.unavailable || c.scheduled || !mounted[c.Storage] {
			if c.cancel != nil {
				c.cancel()
			}
			if c.enabled && !c.unavailable && !c.scheduled && !mounted[c.Storage] {
				c.lastError = "Disk belum terpasang"
			}
			continue
		}
		if c.cancel == nil && !now.Before(c.retry) && ctx.Err() == nil {
			r.start(ctx, c)
		}
	}
}

func (r *recorder) syncRelay(c *camera) {
	r.relay.configure(c.ID+"-record", c.URL, c.enabled && !c.scheduled && !c.unavailable)
	r.relay.configure(c.ID+"-live", c.LiveURL, c.liveEnabled && !c.unavailable)
}

func safeDirectory(root, path string) error {
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, "../") {
		return errors.New("direktori tidak valid")
	}
	for _, name := range strings.Split(relative, string(filepath.Separator)) {
		root = filepath.Join(root, name)
		info, err := os.Lstat(root)
		if os.IsNotExist(err) {
			if err := os.Mkdir(root, 0755); err != nil {
				return err
			}
		} else if err != nil || !info.IsDir() {
			return errors.New("direktori bukan folder biasa")
		}
	}
	return nil
}

func (c *camera) resetRecordRetry() {
	c.retry, c.retryStep = time.Time{}, 0
}

func (c *camera) scheduleRecordRetry(now time.Time, runtime time.Duration) {
	if runtime >= stableRecordRun {
		c.resetRecordRetry()
	}
	c.retry = now.Add(recordRetryIntervals[c.retryStep])
	c.retryStep = (c.retryStep + 1) % len(recordRetryIntervals)
}

func (r *recorder) start(ctx context.Context, c *camera) {
	fail := func(message string, runtime time.Duration) {
		c.lastError = message
		c.scheduleRecordRetry(time.Now(), runtime)
		log.Printf("%s: %s", c.ID, message)
	}
	if err := safeDirectory(r.root, c.output); err != nil {
		fail("Folder rekaman tidak dapat dibuka", 0)
		return
	}
	suffix := randomToken(4)
	child, cancel := context.WithCancel(ctx)
	c.cancel, c.lastError = cancel, ""
	route := c.ID + "-record"
	address := c.URL
	if r.relay != nil {
		address = r.relay.localAddress(route)
	}
	destination := filepath.Join(c.output, "cctv-%Y-%m-%d_%H-%M-%S-"+suffix+".mkv")
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		var failure string
		var started time.Time
		defer func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			requested := child.Err() != nil
			cancel()
			c.process, c.cancel = nil, nil
			if !requested && c.enabled {
				c.recordFailed = true
				var runtime time.Duration
				if !started.IsZero() {
					runtime = time.Since(started)
				}
				fail(failure, runtime)
			} else if !started.IsZero() {
				log.Printf("%s: perekaman berhenti", c.ID)
			}
		}()

		args := []string{"-i", address, "-map", "0:v:0", "-map", "0:a?", "-c", "copy"}
		if r.relay != nil {
			probe, stopProbe := context.WithTimeout(child, 9*time.Second)
			tags, err := r.relay.recordingAudioTags(probe, route)
			stopProbe()
			if err != nil {
				failure = "Relay rekaman belum siap, mencoba kembali"
				return
			}
			args = append(args, tags...)
		}
		cmd := ffmpeg(child, append(args, "-f", "segment", "-segment_format", "matroska",
			"-segment_time", fmt.Sprint(r.cfg.SegmentSeconds), "-reset_timestamps", "1",
			"-strftime", "1", destination)...)
		cmd.Env = append(os.Environ(), "TZ="+r.cfg.Timezone)
		if err := cmd.Start(); err != nil {
			failure = "FFmpeg gagal dijalankan"
			return
		}
		started = time.Now()
		r.mu.Lock()
		c.process, c.suffix = cmd, suffix
		r.mu.Unlock()
		log.Printf("%s: perekaman dimulai", c.ID)
		failure = "FFmpeg berhenti, mencoba kembali"
		if err := cmd.Wait(); err != nil {
			failure = "FFmpeg terputus, mencoba kembali"
		}
	}()
}

func ffmpeg(ctx context.Context, args ...string) *exec.Cmd {
	common := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-rtsp_transport", "tcp", "-timeout", "10000000"}
	cmd := exec.CommandContext(ctx, "ffmpeg", append(common, args...)...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 3 * time.Second
	return cmd
}

type recordingFile struct {
	path string
	name string
	time time.Time
	own  bool
	size uint64
}

func recordingEntries(output string) []os.DirEntry {
	resolved, err := filepath.EvalSymlinks(output)
	if err != nil || resolved != output {
		return nil
	}
	info, err := os.Lstat(output)
	if err != nil || !info.IsDir() {
		return nil
	}
	dir, err := os.Open(output)
	if err != nil {
		return nil
	}
	defer dir.Close()
	entries, _ := dir.ReadDir(-1)
	return entries
}

func (c *camera) recordingStatus() (last string, recording bool) {
	const dateLength = len("2006-01-02_15-04-05")
	var lastDate string
	activeSuffix := "-" + c.suffix + ".mkv"
	for _, entry := range recordingEntries(c.output) {
		if !entry.Type().IsRegular() {
			continue
		}
		name := entry.Name()
		var date string
		if segment.MatchString(name) {
			date = strings.TrimPrefix(name, "cctv-")[:dateLength]
			recording = recording || (c.process != nil && strings.HasSuffix(name, activeSuffix))
		} else {
			suffix, legacy := c.legacyRecordingTime(name)
			if !legacy {
				continue
			}
			date = suffix[:dateLength]
		}
		if date > lastDate || (date == lastDate && name > last) {
			last, lastDate = name, date
		}
	}
	return last, recording
}

func (c *camera) legacyRecordingTime(name string) (string, bool) {
	for _, prefix := range []string{c.ID, c.Label, cameraDirectoryName(c.Label)} {
		if suffix, ok := strings.CutPrefix(name, prefix+"_"); ok && timestamp.MatchString(suffix) {
			return suffix, true
		}
	}
	return "", false
}

func recordings(c *camera, includeLegacy bool) []recordingFile {
	var files []recordingFile
	for _, entry := range recordingEntries(c.output) {
		own := segment.MatchString(entry.Name())
		if !own {
			if _, legacy := c.legacyRecordingTime(entry.Name()); !includeLegacy || !legacy {
				continue
			}
		}
		stat, err := entry.Info()
		if err == nil && stat.Mode().IsRegular() {
			size := uint64(stat.Size())
			if unixStat, ok := stat.Sys().(*syscall.Stat_t); ok {
				size = uint64(unixStat.Blocks) * 512
			}
			files = append(files, recordingFile{filepath.Join(c.output, entry.Name()), entry.Name(), stat.ModTime(), own, size})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].time.Before(files[j].time) })
	return files
}

type diskUsage struct {
	Name    string `json:"name"`
	Used    uint64 `json:"used"`
	Total   uint64 `json:"total"`
	Limit   int    `json:"limit"`
	Target  int    `json:"prune_to"`
	Pruning bool   `json:"pruning"`
}

func (d diskUsage) limitReached() bool {
	return d.Limit > 0 && d.Total > 0 && d.Used*100 >= d.Total*uint64(d.Limit)
}

func (r *recorder) storagePruning(usage diskUsage, readOnly bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if usage.Total == 0 || !r.matchesStoragePolicy(usage.Name, usage.Limit, usage.Target) {
		return false
	}
	active := usage.limitReached() ||
		(usage.Limit > 0 && r.pruning[usage.Name] && usage.Used*100 > usage.Total*uint64(usage.Target))
	if !readOnly {
		r.pruning[usage.Name] = active
	}
	return active
}

func (r *recorder) usage(disk storageConfig) diskUsage {
	name := disk.Name
	result := diskUsage{Name: name, Limit: disk.Start, Target: disk.Stop}
	var stat syscall.Statfs_t
	if r.storageMounted(name) && syscall.Statfs(r.storagePath(name), &stat) == nil {
		used := uint64(stat.Blocks-stat.Bfree) * uint64(stat.Bsize)
		result.Used, result.Total = used, used+uint64(stat.Bavail)*uint64(stat.Bsize)
	}
	return result
}

func (r *recorder) prune(ctx context.Context, dryRun bool) error {
	return r.pruneStorage(ctx, dryRun, true)
}

func (r *recorder) pruneStorage(ctx context.Context, dryRun, expire bool) error {
	lock, err := os.OpenFile(filepath.Join(r.root, ".cctv-prune.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	r.mu.Lock()
	cameras := make([]camera, 0, len(r.cameras))
	for _, c := range r.cameras {
		cameras = append(cameras, *c)
	}
	r.mu.Unlock()
	now := time.Now()
	for _, disk := range r.storageConfigs() {
		usage := r.usage(disk)
		pressure := r.storagePruning(usage, dryRun)
		if usage.Total == 0 || (!pressure && !expire) {
			continue
		}
		type candidate struct {
			recordingFile
			cameraID, output string
			pressureEligible bool
		}
		var candidates []candidate
		for _, c := range cameras {
			if c.Storage != disk.Name || (!pressure && c.RetentionDays == 0) {
				continue
			}
			files := recordings(&c, pressure && disk.Legacy)
			for i, file := range files {
				newest := i == len(files)-1
				if now.Sub(file.time) <= 2*time.Minute || (newest && c.process != nil) {
					continue
				}
				bySpace := pressure && (file.own || disk.Legacy)
				byAge := expire && file.own && pastRetention(now, file.time, c.RetentionDays)
				if bySpace || byAge {
					candidates = append(candidates, candidate{file, c.ID, c.output, bySpace})
				}
			}
		}
		sort.Slice(candidates, func(i, j int) bool { return candidates[i].time.Before(candidates[j].time) })
		removed := 0
		for _, file := range candidates {
			if ctx.Err() != nil || usage.Total == 0 {
				break
			}
			r.mu.Lock()
			camera := r.byID[file.cameraID]
			if camera == nil || camera.output != file.output {
				r.mu.Unlock()
				continue
			}
			if camera.process != nil && camera.suffix != "" && strings.HasSuffix(file.name, "-"+camera.suffix+".mkv") {
				r.mu.Unlock()
				continue
			}
			byAge := expire && file.own && pastRetention(now, file.time, camera.RetentionDays)
			bySpace := file.pressureEligible && r.matchesStoragePolicy(disk.Name, disk.Start, disk.Stop) &&
				usage.Used*100 > usage.Total*uint64(disk.Stop)
			if !bySpace && !byAge {
				r.mu.Unlock()
				continue
			}
			if dryRun {
				r.mu.Unlock()
				if file.size < usage.Used {
					usage.Used -= file.size
				} else {
					usage.Used = 0
				}
				removed++
			} else {
				err := os.Remove(file.path)
				r.mu.Unlock()
				if err != nil {
					log.Printf("pruning %s: %v", disk.Name, err)
				} else {
					removed++
					usage = r.usage(disk)
				}
			}
		}
		if !dryRun {
			r.storagePruning(usage, false)
		}
		if dryRun {
			log.Printf("pruning %s: %d kandidat penghapusan (dry-run)", disk.Name, removed)
		} else if removed > 0 {
			log.Printf("pruning %s: %d segmen dihapus", disk.Name, removed)
		}
	}
	return nil
}

func pastRetention(now, modified time.Time, days int) bool {
	return days > 0 && !modified.After(now.Add(-time.Duration(days)*24*time.Hour))
}
