package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const aiModelLimit = 64 << 20

type aiCameraJob struct {
	id, label, group, url string
	config                aiCameraSettings
	destination           aiDestination
	ctx                   context.Context
	cancel                context.CancelFunc
	status                string
}

type aiReply struct {
	Backend    string        `json:"backend"`
	Error      string        `json:"error"`
	Detections []aiDetection `json:"detections"`
}

type aiProcess struct {
	input  io.WriteCloser
	output *bufio.Reader
	cancel context.CancelFunc
	done   chan struct{}
}

type aiManager struct {
	telegram   *telegramNotifier
	ctx        context.Context
	rec        *recorder
	store      *cameraStore
	model      string
	python     string
	script     string
	mu         sync.Mutex
	eventMu    sync.Mutex
	settings   aiSettings
	cameras    map[string]aiCameraSettings
	jobs       map[string]*aiCameraJob
	worker     *aiProcess
	provider   string
	nextLoad   time.Time
	gate       chan struct{}
	events     chan aiEvent
	mqttStatus string
	mqttWake   chan struct{}
}

func newAIManager(ctx context.Context, rec *recorder, store *cameraStore, state string) (*aiManager, error) {
	settings, cameras, err := store.loadAI()
	if err != nil {
		return nil, err
	}
	manager := &aiManager{ctx: ctx, rec: rec, store: store, settings: settings, cameras: cameras,
		model:  env("CCTV_AI_MODEL", filepath.Join(state, "detector.onnx")),
		python: env("CCTV_AI_PYTHON", "/opt/maxsi-ai/bin/python"), script: env("CCTV_AI_WORKER", "/usr/local/lib/maxsi-nvr/ai_worker.py"),
		jobs: make(map[string]*aiCameraJob), gate: make(chan struct{}, 1), events: make(chan aiEvent, 64), mqttWake: make(chan struct{}, 1)}
	go manager.publishEvents()
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				manager.expireEvents(ctx)
			case <-ctx.Done():
				return
			}
		}
	}()
	return manager, nil
}

func (m *aiManager) modelReady() bool {
	info, err := os.Stat(m.model)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= aiModelLimit
}

func (m *aiManager) stopWorker() {
	if m.worker != nil {
		m.worker.cancel()
		m.worker = nil
	}
	m.provider = ""
	m.nextLoad = time.Time{}
}

// stopCamera is called with m.mu held.
func (m *aiManager) stopCamera(id string) {
	m.jobs[id].cancel()
	m.rec.relay.configure(id+"-ai", "", false)
	delete(m.jobs, id)
}

func (m *aiManager) reconcile() {
	m.mu.Lock()
	paused := m.settings.Paused
	m.mu.Unlock()
	if paused {
		return
	}
	type source struct {
		label, group, url string
		placement         aiPlacement
	}
	sources := make(map[string]source)
	m.rec.mu.Lock()
	for _, c := range m.rec.cameras {
		if !c.unavailable && c.LiveURL != "" {
			sources[c.ID] = source{c.Label, c.Group, c.LiveURL, m.rec.aiPlacement(c)}
		}
	}
	m.rec.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.settings.Paused || (len(m.cameras) == 0 && len(m.jobs) == 0) {
		return
	}
	modelReady := m.modelReady()
	now := time.Now().In(m.rec.tz)
	for id, job := range m.jobs {
		candidate, exists := sources[id]
		config := m.cameras[id]
		if !modelReady || !exists || !config.Enabled || !config.Schedule.allows(now) || m.ctx.Err() != nil || !m.rec.storageMounted(job.destination.disk) ||
			job.url != candidate.url || job.group != candidate.group || job.label != candidate.label ||
			job.destination != candidate.placement.resolve(config) || job.config.Days != config.Days ||
			!slices.Equal(job.config.Classes, config.Classes) {
			m.stopCamera(id)
		}
	}
	if m.ctx.Err() == nil && modelReady {
		for id, config := range m.cameras {
			candidate, exists := sources[id]
			if !config.Enabled || !config.Schedule.allows(now) || !exists || m.jobs[id] != nil {
				continue
			}
			destination := candidate.placement.resolve(config)
			if err := m.prepareStorage(destination); err != nil {
				continue
			}
			ctx, cancel := context.WithCancel(m.ctx)
			job := &aiCameraJob{id: id, label: candidate.label, group: candidate.group, url: candidate.url,
				config: config, destination: destination, ctx: ctx, cancel: cancel, status: "Menunggu gerakan"}
			m.jobs[id] = job
			m.rec.relay.configure(id+"-ai", job.url, true)
			go m.runCamera(job)
		}
	}
	if len(m.jobs) == 0 {
		m.stopWorker()
	}
}

func (m *aiManager) report(job *aiCameraJob, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.jobs[job.id] == job {
		job.status = status
	}
}

func (m *aiManager) launchWorker(ctx context.Context, model, backend string) (*aiProcess, error) {
	child, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(child, m.python, "-u", m.script, model, backend)
	if os.Getenv("CCTV_AI_RUNTIME") == "nvidia-tensorrt" {
		libraries := "/opt/maxsi-ai/lib/python3.11/site-packages/tensorrt_libs"
		if existing := os.Getenv("LD_LIBRARY_PATH"); existing != "" {
			libraries += ":" + existing
		}
		cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+libraries)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = in.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = in.Close()
		_ = out.Close()
		return nil, err
	}
	// Wait only after closing the stdout pipe. Otherwise Wait could close the
	// pipe while the caller is reading the worker's final error response.
	worker := &aiProcess{input: in, output: bufio.NewReader(out), cancel: cancel, done: make(chan struct{})}
	go func() {
		<-child.Done()
		_ = cmd.Wait()
		close(worker.done)
	}()
	return worker, nil
}

func (p *aiProcess) read() (aiReply, error) {
	line, err := p.output.ReadBytes('\n')
	if err != nil {
		return aiReply{}, err
	}
	var result aiReply
	if err := json.Unmarshal(line, &result); err != nil {
		return aiReply{}, err
	}
	if result.Error != "" {
		return aiReply{}, errors.New(result.Error)
	}
	return result, nil
}

func (m *aiManager) infer(job *aiCameraJob, jpeg []byte) ([]aiDetection, error) {
	select {
	case m.gate <- struct{}{}:
	case <-job.ctx.Done():
		return nil, job.ctx.Err()
	}
	defer func() { <-m.gate }()
	m.mu.Lock()
	if m.jobs[job.id] != job || job.ctx.Err() != nil {
		m.mu.Unlock()
		return nil, context.Canceled
	}
	if time.Now().Before(m.nextLoad) {
		m.mu.Unlock()
		return nil, errors.New("Menunggu runtime AI")
	}
	worker := m.worker
	loading := worker == nil
	timeout := 30 * time.Second
	if loading {
		if m.settings.Backend == "tensorrt" ||
			(m.settings.Backend == "auto" && os.Getenv("CCTV_AI_RUNTIME") == "nvidia-tensorrt") {
			timeout = 2 * time.Minute
		}
		var err error
		worker, err = m.launchWorker(m.ctx, m.model, m.settings.Backend)
		if err != nil {
			m.nextLoad = time.Now().Add(30 * time.Second)
			m.mu.Unlock()
			return nil, errors.New("Runtime AI tidak dapat dijalankan")
		}
		m.worker = worker
	}
	m.mu.Unlock()
	deadline := time.AfterFunc(timeout, worker.cancel)
	defer deadline.Stop()
	failure := func(err error) ([]aiDetection, error) {
		m.mu.Lock()
		if m.worker == worker {
			m.stopWorker()
			m.nextLoad = time.Now().Add(30 * time.Second)
		}
		m.mu.Unlock()
		return nil, err
	}
	if loading {
		ready, err := worker.read()
		if err != nil {
			return failure(errors.New("Model ONNX atau backend tidak dapat dimuat"))
		}
		m.mu.Lock()
		if m.worker == worker {
			m.provider = ready.Backend
		}
		m.mu.Unlock()
	}
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(jpeg)))
	if _, err := worker.input.Write(length[:]); err != nil {
		return failure(errors.New("Sambungan ke runtime AI terputus"))
	}
	if _, err := worker.input.Write(jpeg); err != nil {
		return failure(errors.New("Sambungan ke runtime AI terputus"))
	}
	reply, err := worker.read()
	if err != nil {
		return failure(errors.New("Inferensi tidak berhasil"))
	}
	return reply.Detections, nil
}

func (m *aiManager) runCamera(job *aiCameraJob) {
	retry := 5 * time.Second
	for job.ctx.Err() == nil {
		frames := m.capture(job)
		if job.ctx.Err() != nil {
			return
		}
		m.report(job, "Menyambung ulang substream")
		if frames > 0 {
			retry = 5 * time.Second
		}
		select {
		case <-job.ctx.Done():
			return
		case <-time.After(retry):
		}
		retry = min(2*retry, time.Minute)
	}
}

func (m *aiManager) capture(job *aiCameraJob) int {
	cmd := ffmpeg(job.ctx, "-threads", "1", "-i", m.rec.relay.localAddress(job.id+"-ai"), "-map", "0:v:0", "-an",
		"-vf", "fps=2,scale='min(640,iw)':-2", "-threads", "1", "-c:v", "mjpeg", "-q:v", "5", "-f", "image2pipe", "pipe:1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0
	}
	if err := cmd.Start(); err != nil {
		_ = out.Close()
		return 0
	}
	defer cmd.Wait()
	previous := []uint8(nil)
	lastMotion, lastInference := time.Time{}, time.Time{}
	lastSeen := make(map[int]time.Time)
	frames := 0
	readJPEGFrames(out, func(frame []byte) {
		if job.ctx.Err() != nil {
			return
		}
		picture, err := jpeg.Decode(bytes.NewReader(frame))
		if err != nil {
			return
		}
		frames++
		if frames == 1 {
			m.report(job, "Menunggu gerakan")
		}
		now := time.Now()
		current := motionSample(picture)
		if hasMotion(previous, current) {
			lastMotion = now
		}
		previous = current
		if now.Sub(lastMotion) > 3*time.Second || now.Sub(lastInference) < time.Second {
			return
		}
		lastInference = now
		detections, err := m.infer(job, frame)
		if err != nil || job.ctx.Err() != nil {
			if err != nil && job.ctx.Err() == nil {
				m.report(job, err.Error())
			}
			return
		}
		m.report(job, "Deteksi aktif")
		for _, detection := range detections {
			if !slices.Contains(job.config.Classes, detection.Class) || now.Sub(lastSeen[detection.Class]) < 20*time.Second {
				continue
			}
			if err := m.saveEvent(job.ctx, job, detection, annotate(picture, detection.Box)); err != nil {
				m.report(job, "Snapshot tidak dapat disimpan")
				continue
			}
			lastSeen[detection.Class] = now
		}
	})
	return frames
}

func motionSample(picture image.Image) []uint8 {
	const columns, rows = 32, 18
	sample := make([]uint8, 0, columns*rows)
	bounds := picture.Bounds()
	for y := 0; y < rows; y++ {
		for x := 0; x < columns; x++ {
			pixel := picture.At(bounds.Min.X+(2*x+1)*bounds.Dx()/(2*columns),
				bounds.Min.Y+(2*y+1)*bounds.Dy()/(2*rows))
			sample = append(sample, color.GrayModel.Convert(pixel).(color.Gray).Y)
		}
	}
	return sample
}

func hasMotion(previous, current []uint8) bool {
	if len(previous) == 0 || len(previous) != len(current) {
		return false
	}
	changed := 0
	for index, pixel := range current {
		delta := int(pixel) - int(previous[index])
		if delta < -18 || delta > 18 {
			changed++
		}
	}
	return changed*100 >= len(current)*4
}

func annotate(picture image.Image, box [4]float64) image.Image {
	bounds := picture.Bounds()
	snapshot := image.NewRGBA(bounds)
	draw.Draw(snapshot, bounds, picture, bounds.Min, draw.Src)
	left := bounds.Min.X + int(box[0]*float64(bounds.Dx()))
	top := bounds.Min.Y + int(box[1]*float64(bounds.Dy()))
	right := bounds.Min.X + int(box[2]*float64(bounds.Dx()))
	bottom := bounds.Min.Y + int(box[3]*float64(bounds.Dy()))
	ink := image.NewUniform(color.RGBA{R: 72, G: 245, B: 161, A: 255})
	for _, edge := range []image.Rectangle{image.Rect(left, top, right, top+3), image.Rect(left, bottom-3, right, bottom),
		image.Rect(left, top, left+3, bottom), image.Rect(right-3, top, right, bottom)} {
		draw.Draw(snapshot, edge.Intersect(bounds), ink, image.Point{}, draw.Src)
	}
	return snapshot
}
