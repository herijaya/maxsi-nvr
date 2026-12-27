package main

import (
	"bytes"
	"context"
	"io"
	"sync"
	"time"
)

type view struct {
	requested time.Time
	frame     []byte
	failed    bool
	ctx       context.Context
	cancel    context.CancelFunc
}

type liveViews struct {
	mu    sync.Mutex
	ctx   context.Context
	relay *streamRelay
	views map[string]*view
}

func (l *liveViews) health(id string) (receiving, failed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	item := l.views[id]
	if item == nil || time.Since(item.requested) >= 8*time.Second {
		return false, false
	}
	return len(item.frame) > 0, item.failed
}

func (l *liveViews) frame(id, url string) ([]byte, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	item := l.views[id]
	if item == nil {
		if len(l.views) >= 12 {
			return nil, 429
		}
		ctx, cancel := context.WithCancel(l.ctx)
		item = &view{ctx: ctx, cancel: cancel}
		l.views[id] = item
		go l.run(id, url, item)
	}
	item.requested = time.Now()
	if len(item.frame) == 0 {
		return nil, 204
	}
	return item.frame, 200
}

func (l *liveViews) stop(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if item := l.views[id]; item != nil {
		item.cancel()
		delete(l.views, id)
	}
}

func (l *liveViews) active(id string, item *view) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.views[id] != item {
		return false
	}
	if item.ctx.Err() == nil && time.Since(item.requested) < 8*time.Second {
		return true
	}
	item.cancel()
	delete(l.views, id)
	return false
}

func (l *liveViews) run(id, url string, item *view) {
	for l.active(id, item) {
		l.read(url, item)
		l.mu.Lock()
		item.frame = nil
		item.failed = item.ctx.Err() == nil && time.Since(item.requested) < 8*time.Second
		l.mu.Unlock()
		if l.relay.liveRetryState(id + "-live").blocked(time.Now()) {
			l.stopView(id, item)
			return
		}
		select {
		case <-time.After(2 * time.Second):
		case <-item.ctx.Done():
		}
	}
}

func (l *liveViews) stopView(id string, item *view) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.views[id] == item {
		item.cancel()
		delete(l.views, id)
	}
}

func (l *liveViews) read(url string, item *view) {
	ctx, cancel := context.WithCancel(item.ctx)
	defer cancel()
	cmd := ffmpeg(ctx, "-i", url, "-map", "0:v:0", "-an", "-vf",
		"fps=4,scale='min(640,iw)':-2", "-threads", "1", "-c:v", "mjpeg", "-q:v", "6",
		"-f", "image2pipe", "pipe:1")
	output, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		output.Close()
		return
	}
	stopWatch := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopWatch:
				return
			case <-ctx.Done():
				output.Close()
				return
			case <-ticker.C:
				l.mu.Lock()
				idle := time.Since(item.requested) >= 8*time.Second
				l.mu.Unlock()
				if idle {
					cancel()
					output.Close()
					return
				}
			}
		}
	}()
	defer func() {
		close(stopWatch)
		cancel()
		_ = cmd.Wait()
	}()
	l.decode(output, item)
}

func (l *liveViews) decode(output io.Reader, item *view) {
	readJPEGFrames(output, func(frame []byte) {
		l.mu.Lock()
		item.frame = bytes.Clone(frame)
		item.failed = false
		l.mu.Unlock()
	})
}

func readJPEGFrames(output io.Reader, receive func([]byte)) {
	var buffered []byte
	chunk := make([]byte, 65536)
	for {
		n, err := output.Read(chunk)
		buffered = append(buffered, chunk[:n]...)
		for {
			end := bytes.Index(buffered, []byte{0xff, 0xd9})
			if end < 0 {
				break
			}
			image := buffered[:end+2]
			buffered = buffered[end+2:]
			if bytes.HasPrefix(image, []byte{0xff, 0xd8}) {
				receive(image)
			}
		}
		if err != nil || len(buffered) > 4<<20 {
			return
		}
	}
}
