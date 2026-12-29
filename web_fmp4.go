package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"sync"
	"time"
)

const maxLiveMP4Bytes = 12 << 20

type liveMP4 struct {
	ctx     context.Context
	cancel  context.CancelFunc
	touched time.Time // protected by webStreams.mu
	viewers int       // protected by webStreams.mu

	mu        sync.Mutex
	changed   chan struct{}
	init      []byte
	fragments [][]byte
	bytes     int
	first     int64
	keyframe  int64
}

func (s *webStreams) openLiveMP4(relay *streamRelay, route, source string) *liveMP4 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if output := s.mp4[route]; output != nil && output.ctx.Err() == nil {
		output.viewers++
		return output
	}
	ctx, cancel := context.WithCancel(s.ctx)
	output := &liveMP4{ctx: ctx, cancel: cancel, viewers: 1, changed: make(chan struct{}), keyframe: -1}
	s.mp4[route] = output
	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			if s.mp4[route] == output {
				delete(s.mp4, route)
			}
			s.mu.Unlock()
		}()
		probe, stop := context.WithTimeout(ctx, 9*time.Second)
		hevc, copyAudio, err := relay.prepareHLS(probe, route)
		stop()
		if err != nil || ctx.Err() != nil {
			return
		}
		args := []string{"-analyzeduration", "300000", "-probesize", "65536", "-i", source}
		args = append(args, webMP4Tracks(hevc, copyAudio)...)
		args = append(args, "-f", "mp4", "-movflags", "+empty_moov+default_base_moof+frag_keyframe+skip_trailer",
			"-frag_duration", "250000", "-flush_packets", "1", "pipe:1")
		cmd := ffmpeg(ctx, args...)
		pipe, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return
		}
		output.read(pipe)
		cancel()
		_ = cmd.Wait()
	}()
	return output
}

func webMP4Tracks(hevc, copyAudio bool) []string {
	args := []string{"-map", "0:v:0", "-map", "0:a:0?", "-c:v", "copy"}
	if copyAudio {
		args = append(args, "-c:a", "copy")
	} else {
		args = append(args, "-c:a", "aac", "-ac", "2", "-ar", "48000")
	}
	if hevc {
		args = append(args, "-tag:v", "hvc1")
	}
	return args
}

func (o *liveMP4) read(pipe io.Reader) {
	reader := bufio.NewReader(pipe)
	var fileType, fragment []byte
	var syncSample bool
	for {
		header, err := reader.Peek(8)
		if err != nil {
			return
		}
		size := int(binary.BigEndian.Uint32(header))
		if size < 8 || size > maxLiveMP4Bytes {
			return
		}
		box := make([]byte, size)
		if _, err := io.ReadFull(reader, box); err != nil {
			return
		}
		switch string(box[4:8]) {
		case "ftyp":
			fileType = box
		case "moov":
			o.mu.Lock()
			o.init = append(fileType, box...)
			o.mu.Unlock()
		case "moof":
			fragment = box
			syncSample = mp4StartsWithVideoSyncSample(box[8:])
		case "mdat":
			if fragment == nil || len(fragment)+len(box) > maxLiveMP4Bytes {
				return
			}
			o.publish(append(fragment, box...), syncSample)
			fragment = nil
		}
	}
}

func (o *liveMP4) publish(fragment []byte, syncSample bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if syncSample {
		o.keyframe = o.first + int64(len(o.fragments))
	}
	o.fragments = append(o.fragments, fragment)
	o.bytes += len(fragment)
	for len(o.fragments) > 128 || o.bytes > maxLiveMP4Bytes {
		o.bytes -= len(o.fragments[0])
		o.fragments[0] = nil
		o.fragments = o.fragments[1:]
		o.first++
	}
	close(o.changed)
	o.changed = make(chan struct{})
}

func mp4Field(data []byte, offset int) uint32 {
	if offset+4 > len(data) {
		return 0
	}
	return binary.BigEndian.Uint32(data[offset:])
}

// FFmpeg maps video first, so its track ID is 1. tfhd supplies the default
// sample flags, which trun can override for its first sample.
func mp4StartsWithVideoSyncSample(moof []byte) bool {
	for len(moof) >= 8 {
		size := int(mp4Field(moof, 0))
		if size < 8 || size > len(moof) {
			return false
		}
		if string(moof[4:8]) == "traf" && mp4SyncVideoTrack(moof[8:size]) {
			return true
		}
		moof = moof[size:]
	}
	return false
}

func mp4SyncVideoTrack(traf []byte) bool {
	var flags uint32
	for len(traf) >= 8 {
		size := int(mp4Field(traf, 0))
		if size < 8 || size > len(traf) {
			return false
		}
		data := traf[8:size]
		options := mp4Field(data, 0)
		switch string(traf[4:8]) {
		case "tfhd":
			if mp4Field(data, 4) != 1 {
				return false
			}
			offset := 8
			if options&0x000001 != 0 {
				offset += 8
			}
			if options&0x000002 != 0 {
				offset += 4
			}
			if options&0x000008 != 0 {
				offset += 4
			}
			if options&0x000010 != 0 {
				offset += 4
			}
			if options&0x000020 != 0 {
				flags = mp4Field(data, offset)
			}
		case "trun":
			if mp4Field(data, 4) == 0 {
				return false
			}
			offset := 8
			if options&0x000001 != 0 {
				offset += 4
			}
			if options&0x000004 != 0 {
				flags = mp4Field(data, offset)
			} else if options&0x000400 != 0 {
				if options&0x000100 != 0 {
					offset += 4
				}
				if options&0x000200 != 0 {
					offset += 4
				}
				flags = mp4Field(data, offset)
			}
			return flags&0x03010000 == 0x02000000
		}
		traf = traf[size:]
	}
	return false
}

func (s *webStreams) serveLiveMP4(grant context.Context, w http.ResponseWriter, r *http.Request, relay *streamRelay, route, source string, authorize func() bool) {
	output := s.openLiveMP4(relay, route, source)
	defer func() {
		s.mu.Lock()
		output.viewers--
		output.touched = time.Now()
		s.mu.Unlock()
	}()
	response := http.NewResponseController(w)
	_ = response.SetWriteDeadline(time.Now().Add(12 * time.Second))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	wrapped := playbackWriter{w}
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	startup := timer.C
	next := int64(-1)
	for {
		output.mu.Lock()
		changed := output.changed
		var init, fragment []byte
		if next < 0 && output.keyframe >= output.first {
			next, init = output.keyframe, output.init
		}
		lagged := next >= 0 && next < output.first
		if next >= output.first && next-output.first < int64(len(output.fragments)) {
			fragment = output.fragments[next-output.first]
		}
		output.mu.Unlock()
		if lagged || r.Context().Err() != nil || grant.Err() != nil || (authorize != nil && !authorize()) {
			return
		}
		if output.ctx.Err() == nil && fragment != nil {
			if init != nil {
				w.Header().Set("Content-Type", "video/mp4")
				_, err := wrapped.Write(init)
				if err != nil {
					return
				}
				timer.Stop()
				startup = nil
			}
			if _, err := wrapped.Write(fragment); err != nil || response.Flush() != nil {
				return
			}
			next++
			continue
		}
		select {
		case <-changed:
			continue
		case <-r.Context().Done():
			return
		case <-grant.Done():
			return
		case <-startup:
		case <-output.ctx.Done():
		}
		if next < 0 && !sendLiveRetry(w, relay, route) {
			sendJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Menunggu video"})
		}
		return
	}
}
