package main

import (
	"encoding/binary"
	"testing"
)

func TestMP4StartsWithVideoSyncSample(t *testing.T) {
	box := func(kind string, payload []byte) []byte {
		header := make([]byte, 8)
		binary.BigEndian.PutUint32(header, uint32(8+len(payload)))
		copy(header[4:], kind)
		return append(header, payload...)
	}
	track := func(id byte, firstSampleFlags byte) []byte {
		tfhd := box("tfhd", []byte{0, 2, 0, 32, 0, 0, 0, id, 1, 1, 0, 0})
		trun := box("trun", []byte{0, 0, 0, 5, 0, 0, 0, 1, 0, 0, 0, 64, firstSampleFlags, 0, 0, 0})
		return box("traf", append(tfhd, trun...))
	}
	for _, tc := range []struct {
		name     string
		fragment []byte
		want     bool
	}{
		{"audio only", track(2, 2), false},
		{"first video frame needs a reference", track(1, 1), false},
		{"independent video frame", track(1, 2), true},
		{"audio before independent video", append(track(2, 2), track(1, 2)...), true},
		{"incomplete box", track(1, 2)[:14], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mp4StartsWithVideoSyncSample(tc.fragment); got != tc.want {
				t.Fatalf("sync sample = %v, want %v", got, tc.want)
			}
		})
	}
}
