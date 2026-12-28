package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v4"
	"github.com/bluenviron/gortsplib/v4/pkg/base"
	"github.com/bluenviron/gortsplib/v4/pkg/description"
	"github.com/bluenviron/gortsplib/v4/pkg/format"
	"github.com/bluenviron/gortsplib/v4/pkg/liberrors"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/pion/rtp"
)

const relayIdleTimeout = 10 * time.Second
const relayUser = "cctv"

var liveRetryDelays = [...]time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

type liveRetry struct {
	failures int
	next     time.Time
}

func (state liveRetry) stopped() bool {
	return state.failures > len(liveRetryDelays)
}

func (state liveRetry) blocked(now time.Time) bool {
	return state.stopped() || now.Before(state.next)
}

func (state liveRetry) failed(now time.Time) liveRetry {
	state.failures++
	if !state.stopped() {
		state.next = now.Add(liveRetryDelays[state.failures-1])
	}
	return state
}

type relaySource struct {
	url       string
	cancel    context.CancelFunc
	ready     chan struct{}
	hevcReady <-chan struct{}
	desc      *description.Session
	outputs   map[*relayOutput]struct{}
}

type relayOutput struct {
	source  *relaySource
	stream  *gortsplib.ServerStream
	touched time.Time
	readers int
}

type streamRelay struct {
	ctx       context.Context
	server    *gortsplib.Server
	port      string
	local     string
	public    string
	secret    []byte
	mu        sync.RWMutex
	routes    map[string]string
	liveRetry map[string]liveRetry
	preferUDP map[string]time.Time
	sources   map[string]*relaySource
	outputs   map[string]*relayOutput
	sessions  map[*gortsplib.ServerSession]*relayOutput
}

func relaySecret(stateDir string) ([]byte, error) {
	path := filepath.Join(stateDir, "relay-key")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = []byte(randomToken(32))
		if err = os.WriteFile(path, data, 0600); err != nil {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(string(data))
	if err != nil || len(key) != 32 {
		return nil, errors.New("kunci RTSP relay tidak valid")
	}
	return key, nil
}

func startStreamRelay(ctx context.Context, address, publicHost, publicPort string, secret []byte) (*streamRelay, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	relay := &streamRelay{
		ctx: ctx, port: publicPort, local: net.JoinHostPort(host, port), public: publicHost, secret: secret,
		routes: make(map[string]string), liveRetry: make(map[string]liveRetry),
		preferUDP: make(map[string]time.Time), sources: make(map[string]*relaySource),
		outputs: make(map[string]*relayOutput), sessions: make(map[*gortsplib.ServerSession]*relayOutput),
	}
	relay.server = &gortsplib.Server{
		RTSPAddress: address, Handler: relay, ReadTimeout: 12 * time.Second,
		Listen: func(network, address string) (net.Listener, error) {
			listener, err := net.Listen(network, address)
			if err == nil {
				_, port, _ := net.SplitHostPort(listener.Addr().String())
				relay.local = net.JoinHostPort(host, port)
				if relay.port == "" {
					relay.port = port
				}
			}
			return listener, err
		},
	}
	if err := relay.server.Start(); err != nil {
		return nil, err
	}
	go relay.expireIdle()
	return relay, nil
}

func (r *streamRelay) password(path string) string {
	mac := hmac.New(sha256.New, r.secret)
	_, _ = mac.Write([]byte(path))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func (r *streamRelay) address(host, path string) string {
	address := url.URL{
		Scheme: "rtsp", User: url.UserPassword(relayUser, r.password(path)),
		Host: host, Path: "/" + path,
	}
	return address.String()
}

func (r *streamRelay) webKey(id, source string) string {
	return r.password("web-" + source + "\x00" + id)
}

func (r *streamRelay) localAddress(path string) string {
	return r.address(r.local, path)
}

func (r *streamRelay) receiving(path string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	output := r.outputs[path]
	return output != nil && output.source.desc != nil
}

func (r *streamRelay) configure(path, source string, enabled bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !enabled {
		delete(r.routes, path)
		delete(r.liveRetry, path)
		r.closeOutput(path)
		return
	}
	if r.routes[path] != source {
		delete(r.liveRetry, path)
		r.closeOutput(path)
		r.routes[path] = source
	}
}

// closeOutput is called with the relay lock held.
func (r *streamRelay) closeOutput(path string) {
	output := r.outputs[path]
	if output == nil {
		return
	}
	delete(r.outputs, path)
	source := output.source
	delete(source.outputs, output)
	if output.stream != nil {
		output.stream.Close()
	}
	if len(source.outputs) == 0 {
		source.cancel()
	}
}

func (r *streamRelay) expireIdle() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case now := <-tick.C:
			r.mu.Lock()
			for address, expires := range r.preferUDP {
				if !now.Before(expires) {
					delete(r.preferUDP, address)
				}
			}
			for path, output := range r.outputs {
				if output.source.desc != nil && output.readers == 0 && now.Sub(output.touched) >= relayIdleTimeout {
					r.closeOutput(path)
				}
			}
			r.mu.Unlock()
		case <-r.ctx.Done():
			return
		}
	}
}

func (r *streamRelay) pull(ctx context.Context, source *relaySource) {
	var started time.Time
	defer func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if source.desc == nil {
			close(source.ready)
		}
		failed := ctx.Err() == nil
		now := time.Now()
		for path, output := range r.outputs {
			if output.source == source {
				if failed && strings.HasSuffix(path, "-live") {
					state := r.liveRetry[path]
					if !started.IsZero() && now.Sub(started) >= time.Minute {
						state = liveRetry{}
					}
					r.liveRetry[path] = state.failed(now)
				}
				r.closeOutput(path)
			}
		}
		delete(r.sources, source.url)
	}()

	address, err := base.ParseURL(source.url)
	if err != nil {
		return
	}
	transport := gortsplib.TransportTCP
	r.mu.RLock()
	if time.Now().Before(r.preferUDP[source.url]) {
		transport = gortsplib.TransportUDP
	}
	r.mu.RUnlock()
	client, desc, closeClient, err := setupRelayClient(ctx, address, transport)
	var wantsUDP liberrors.ErrClientServerRequestedUDP
	var wantsTCP liberrors.ErrClientServerRequestedTCP
	var badStatus liberrors.ErrClientBadStatusCode
	unsupported := errors.As(err, &badStatus) && badStatus.Code == base.StatusUnsupportedTransport
	switch {
	case transport == gortsplib.TransportTCP && address.Scheme == "rtsp" && (errors.As(err, &wantsUDP) || unsupported):
		transport = gortsplib.TransportUDP
		// Remember the negotiated transport even if the camera needs time to
		// accept another RTSP session after rejecting TCP.
		r.mu.Lock()
		r.preferUDP[source.url] = time.Now().Add(24 * time.Hour)
		r.mu.Unlock()
		client, desc, closeClient, err = setupRelayClient(ctx, address, transport)
	case transport == gortsplib.TransportUDP && (errors.As(err, &wantsTCP) || unsupported):
		transport = gortsplib.TransportTCP
		r.mu.Lock()
		delete(r.preferUDP, source.url)
		r.mu.Unlock()
		client, desc, closeClient, err = setupRelayClient(ctx, address, transport)
	}
	if err != nil {
		return
	}
	defer closeClient()
	video, codec := relayHEVC(desc)
	var hevcReady <-chan struct{}
	var collect func(*rtp.Packet)
	if codec != nil {
		hevcReady, collect = collectHEVCParams(codec)
	}
	client.OnPacketRTPAny(func(media *description.Media, typ format.Format, packet *rtp.Packet) {
		if collect != nil && media == video && typ == codec {
			collect(packet)
		}
		r.mu.RLock()
		defer r.mu.RUnlock()
		for output := range source.outputs {
			if output.stream != nil {
				_ = output.stream.WritePacketRTP(media, packet)
			}
		}
	})
	if _, err := client.Play(nil); err != nil {
		return
	}
	r.mu.Lock()
	started = time.Now()
	source.desc = desc
	source.hevcReady = hevcReady
	close(source.ready)
	r.mu.Unlock()
	_ = client.Wait()
}

func setupRelayClient(ctx context.Context, address *base.URL, transport gortsplib.Transport) (*gortsplib.Client, *description.Session, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	client := &gortsplib.Client{
		Transport: &transport, ReadTimeout: 8 * time.Second, WriteTimeout: 5 * time.Second,
		DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
	}
	if err := client.Start(address.Scheme, address.Host); err != nil {
		return nil, nil, nil, err
	}
	stop := context.AfterFunc(ctx, client.Close)
	closeClient := func() {
		stop()
		client.Close()
	}
	desc, _, err := client.Describe(address)
	if err == nil {
		err = client.SetupAll(desc.BaseURL, desc.Medias)
	}
	if err != nil {
		closeClient()
		return nil, nil, nil, err
	}
	return client, desc, closeClient, nil
}

// relayHEVC inspects the first video track, matching HLS's -map 0:v:0.
func relayHEVC(desc *description.Session) (*description.Media, *format.H265) {
	for _, media := range desc.Medias {
		if media.Type == description.MediaTypeVideo && len(media.Formats) > 0 {
			codec, _ := media.Formats[0].(*format.H265)
			return media, codec
		}
	}
	return nil, nil
}

// Some cameras omit VPS from SDP and send it with keyframes. Cache the
// complete parameter sets before the MP4 muxer initializes the video track.
func collectHEVCParams(codec *format.H265) (<-chan struct{}, func(*rtp.Packet)) {
	vps, sps, pps := codec.SafeParams()
	if len(vps) != 0 && len(sps) != 0 && len(pps) != 0 {
		return nil, nil
	}
	decoder, err := codec.CreateDecoder()
	if err != nil {
		return nil, nil
	}
	ready := make(chan struct{})
	return ready, func(packet *rtp.Packet) {
		if decoder == nil {
			return
		}
		units, err := decoder.Decode(packet)
		if err != nil {
			return
		}
		for _, unit := range units {
			if len(unit) < 2 {
				continue
			}
			switch (unit[0] >> 1) & 0x3f {
			case 32:
				vps = bytes.Clone(unit)
			case 33:
				sps = bytes.Clone(unit)
			case 34:
				pps = bytes.Clone(unit)
			}
		}
		if len(vps) != 0 && len(sps) != 0 && len(pps) != 0 {
			codec.SafeSetParams(vps, sps, pps)
			close(ready)
			decoder = nil
		}
	}
}

func (r *streamRelay) prepareHLS(ctx context.Context, route string) (hevc, copyAudio bool, err error) {
	r.mu.Lock()
	output, _ := r.output(route)
	r.mu.Unlock()
	if output == nil {
		return false, false, errors.New("Relay video belum siap")
	}
	select {
	case <-output.source.ready:
	case <-ctx.Done():
		return false, false, ctx.Err()
	}
	r.mu.RLock()
	if r.outputs[route] != output || output.source.desc == nil {
		r.mu.RUnlock()
		return false, false, errors.New("Relay video belum siap")
	}
	_, codec := relayHEVC(output.source.desc)
	for _, media := range output.source.desc.Medias {
		if media.Type == description.MediaTypeAudio && len(media.Formats) != 0 {
			audio, ok := media.Formats[0].(*format.MPEG4Audio)
			copyAudio = ok && !audio.LATM && audio.Config != nil &&
				audio.Config.Type == mpeg4audio.ObjectTypeAACLC && audio.Config.ExtensionType == 0
			break
		}
	}
	ready := output.source.hevcReady
	r.mu.RUnlock()
	if ready != nil {
		select {
		case <-ready:
		case <-ctx.Done():
			return false, false, ctx.Err()
		}
	}
	return codec != nil, copyAudio, nil
}

func (r *streamRelay) recordingAudioTags(ctx context.Context, route string) ([]string, error) {
	r.mu.Lock()
	output, _ := r.output(route)
	r.mu.Unlock()
	if output == nil {
		return nil, errors.New("relay rekaman belum siap")
	}
	select {
	case <-output.source.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	r.mu.RLock()
	if r.outputs[route] != output || output.source.desc == nil {
		r.mu.RUnlock()
		return nil, errors.New("relay rekaman belum siap")
	}
	tags := matroskaAudioTags(output.source.desc)
	hevcReady := output.source.hevcReady
	r.mu.RUnlock()

	// Some HEVC cameras send the missing VPS only in RTP. Let the relay
	// finish the SDP before FFmpeg tries to write the first MKV header.
	if len(tags) > 0 && hevcReady != nil {
		select {
		case <-hevcReady:
		case <-ctx.Done():
			// FFmpeg may still find the parameter sets in the RTP stream.
		}
	}
	return tags, nil
}

func matroskaAudioTags(desc *description.Session) []string {
	hasMuLaw := false
	for _, media := range desc.Medias {
		if media.Type != description.MediaTypeAudio || len(media.Formats) == 0 {
			continue
		}
		codec, ok := media.Formats[0].(*format.G711)
		if !ok || !codec.MULaw {
			return nil
		}
		hasMuLaw = true
	}
	if hasMuLaw {
		// FFmpeg's segment muxer needs the WAVE tag for G.711 mu-law.
		return []string{"-tag:a", "0x0007"}
	}
	return nil
}

// output is called with the relay lock held.
func (r *streamRelay) output(path string) (*relayOutput, base.StatusCode) {
	address, ok := r.routes[path]
	if !ok {
		return nil, base.StatusNotFound
	}
	if r.liveRetry[path].blocked(time.Now()) {
		return nil, base.StatusServiceUnavailable
	}
	if output := r.outputs[path]; output != nil {
		output.touched = time.Now()
		return output, base.StatusOK
	}
	source := r.sources[address]
	if source != nil && len(source.outputs) == 0 {
		// The old client is closing before another connection may start.
		return nil, base.StatusServiceUnavailable
	}
	if source == nil {
		ctx, cancel := context.WithCancel(r.ctx)
		source = &relaySource{
			url: address, cancel: cancel, ready: make(chan struct{}), outputs: make(map[*relayOutput]struct{}),
		}
		r.sources[address] = source
		go r.pull(ctx, source)
	}
	output := &relayOutput{source: source, touched: time.Now()}
	source.outputs[output] = struct{}{}
	r.outputs[path] = output
	return output, base.StatusOK
}

func (r *streamRelay) serve(path string, conn *gortsplib.ServerConn, req *base.Request, session *gortsplib.ServerSession) (*base.Response, *gortsplib.ServerStream, error) {
	path = strings.TrimPrefix(path, "/")
	if strings.HasSuffix(path, "-ai") {
		remote, ok := conn.NetConn().RemoteAddr().(*net.TCPAddr)
		if !ok || !remote.IP.IsLoopback() {
			return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
		}
	}
	if !conn.VerifyCredentials(req, relayUser, r.password(path)) {
		return &base.Response{StatusCode: base.StatusUnauthorized}, nil, liberrors.ErrServerAuth{}
	}
	r.mu.Lock()
	output, code := r.output(path)
	r.mu.Unlock()
	if output == nil {
		return &base.Response{StatusCode: code}, nil, nil
	}
	select {
	case <-output.source.ready:
	case <-time.After(9 * time.Second):
		return &base.Response{StatusCode: base.StatusServiceUnavailable}, nil, nil
	case <-r.ctx.Done():
		return &base.Response{StatusCode: base.StatusServiceUnavailable}, nil, nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.outputs[path] != output || output.source.desc == nil {
		return &base.Response{StatusCode: base.StatusServiceUnavailable}, nil, nil
	}
	if output.stream == nil {
		stream := &gortsplib.ServerStream{Server: r.server, Desc: output.source.desc}
		if err := stream.Initialize(); err != nil {
			return &base.Response{StatusCode: base.StatusServiceUnavailable}, nil, nil
		}
		output.stream = stream
	}
	if session != nil && r.sessions[session] == nil {
		r.sessions[session] = output
		output.readers++
	}
	return &base.Response{StatusCode: base.StatusOK}, output.stream, nil
}

func (r *streamRelay) OnDescribe(ctx *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return r.serve(ctx.Path, ctx.Conn, ctx.Request, nil)
}

func (r *streamRelay) OnSetup(ctx *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return r.serve(ctx.Path, ctx.Conn, ctx.Request, ctx.Session)
}

func (r *streamRelay) OnPlay(_ *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func (r *streamRelay) OnSessionClose(ctx *gortsplib.ServerHandlerOnSessionCloseCtx) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if output := r.sessions[ctx.Session]; output != nil {
		delete(r.sessions, ctx.Session)
		output.readers--
		output.touched = time.Now()
	}
}
