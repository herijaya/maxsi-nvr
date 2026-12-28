package main

import (
	"context"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v4"
	"github.com/bluenviron/gortsplib/v4/pkg/base"
	"github.com/bluenviron/gortsplib/v4/pkg/description"
	"github.com/bluenviron/gortsplib/v4/pkg/format"
	"github.com/pion/rtp"
)

func TestMatroskaAudioTagsOnlyTargetsMuLaw(t *testing.T) {
	desc := &description.Session{Medias: []*description.Media{
		{Type: description.MediaTypeVideo, Formats: []format.Format{&format.H265{}}},
		{Type: description.MediaTypeAudio, Formats: []format.Format{&format.G711{MULaw: true}}},
	}}
	if got, want := matroskaAudioTags(desc), []string{"-tag:a", "0x0007"}; !slices.Equal(got, want) {
		t.Fatalf("audio tags = %v, want %v", got, want)
	}
	desc.Medias = append(desc.Medias, &description.Media{
		Type: description.MediaTypeAudio, Formats: []format.Format{&format.MPEG4Audio{}},
	})
	if got := matroskaAudioTags(desc); len(got) != 0 {
		t.Fatalf("AAC must keep its automatic Matroska tag, got %v", got)
	}
}

type relayTestCamera struct {
	stream      *gortsplib.ServerStream
	pulls       atomic.Int32
	udpRequired bool
}

func (c *relayTestCamera) OnDescribe(_ *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	c.pulls.Add(1)
	return &base.Response{StatusCode: base.StatusOK}, c.stream, nil
}

func (c *relayTestCamera) OnSetup(ctx *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	if c.udpRequired && ctx.Transport != gortsplib.TransportUDP {
		return &base.Response{StatusCode: base.StatusUnsupportedTransport}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, c.stream, nil
}

func (c *relayTestCamera) OnPlay(_ *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func TestRelaySharesCameraConnectionAndStopsRecordReaders(t *testing.T) {
	t.Run("TCP", func(t *testing.T) { testRelaySharesCamera(t, false) })
	t.Run("UDP fallback", func(t *testing.T) { testRelaySharesCamera(t, true) })
}

func testRelaySharesCamera(t *testing.T, udpRequired bool) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	media := &description.Media{Type: description.MediaTypeVideo, Formats: []format.Format{
		&format.H264{PayloadTyp: 96, PacketizationMode: 1},
	}}
	upstream := &relayTestCamera{udpRequired: udpRequired}
	server := &gortsplib.Server{RTSPAddress: listener.Addr().String(), Handler: upstream,
		Listen: func(_, _ string) (net.Listener, error) { return listener, nil }}
	if udpRequired {
		server.UDPRTPAddress, server.UDPRTCPAddress = "127.0.0.1:8000", "127.0.0.1:8001"
		server.ListenPacket = func(network, _ string) (net.PacketConn, error) {
			return net.ListenPacket(network, "127.0.0.1:0")
		}
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	upstream.stream = &gortsplib.ServerStream{Server: server, Desc: &description.Session{Medias: []*description.Media{media}}}
	if err := upstream.stream.Initialize(); err != nil {
		t.Fatal(err)
	}
	defer upstream.stream.Close()

	ctx, cancel := context.WithCancel(context.Background())
	relay, err := startStreamRelay(ctx, "127.0.0.1:0", "", "", make([]byte, 32))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer func() {
		cancel()
		relay.server.Close()
	}()
	address := "rtsp://" + listener.Addr().String() + "/stream"
	configured := &camera{cameraConfig: cameraConfig{ID: "garasi", URL: address, LiveURL: address, Group: "gudang"}, enabled: true, liveEnabled: true}
	rec := &recorder{cameras: []*camera{configured}, byID: map[string]*camera{configured.ID: configured}, relay: relay}
	app := &application{rec: rec}
	rec.syncRelay(configured)

	dial := func(address string) (*gortsplib.Client, <-chan uint16, error) {
		transport := gortsplib.TransportTCP
		client := &gortsplib.Client{Transport: &transport, ReadTimeout: 4 * time.Second}
		parsed, err := base.ParseURL(address)
		if err != nil {
			return nil, nil, err
		}
		if err := client.Start(parsed.Scheme, parsed.Host); err != nil {
			return nil, nil, err
		}
		desc, _, err := client.Describe(parsed)
		if err == nil {
			err = client.SetupAll(desc.BaseURL, desc.Medias)
		}
		packets := make(chan uint16, 8)
		if err == nil {
			client.OnPacketRTPAny(func(_ *description.Media, _ format.Format, packet *rtp.Packet) {
				select {
				case packets <- packet.SequenceNumber:
				default:
				}
			})
			_, err = client.Play(nil)
		}
		if err != nil {
			client.Close()
			return nil, nil, err
		}
		return client, packets, nil
	}
	recordPath, livePath := "garasi-record", "garasi-live"
	for _, address := range []string{
		"rtsp://" + relay.local + "/" + recordPath,
		"rtsp://" + relayUser + ":" + relay.password(livePath) + "@" + relay.local + "/" + recordPath,
		"rtsp://user-1:" + relay.password(recordPath+"\x00user-1\x001") + "@" + relay.local + "/" + recordPath,
	} {
		if client, _, err := dial(address); err == nil {
			client.Close()
			t.Fatal("record stream accepted missing or incorrect credentials")
		}
	}
	clients := make([]*gortsplib.Client, 0, 3)
	readers := make([]<-chan uint16, 0, 3)
	for _, address := range []string{relay.localAddress(recordPath), relay.localAddress(recordPath), relay.localAddress(livePath)} {
		client, packets, err := dial(address)
		if err != nil {
			t.Fatalf("open relay output: %v", err)
		}
		defer client.Close()
		clients = append(clients, client)
		readers = append(readers, packets)
	}
	send := func(sequence uint16) {
		t.Helper()
		packet := &rtp.Packet{Header: rtp.Header{
			Version: 2, PayloadType: 96, SequenceNumber: sequence,
			SSRC: 1234, Marker: true, Timestamp: uint32(sequence) * 3000,
		}, Payload: []byte{0x65, 0x88, 0x80}}
		if err := upstream.stream.WritePacketRTP(media, packet); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(reader <-chan uint16, sequence uint16) {
		t.Helper()
		select {
		case got := <-reader:
			if got != sequence {
				t.Fatalf("RTP sequence = %d, want %d", got, sequence)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no RTP received")
		}
	}
	send(1)
	for _, reader := range readers {
		expect(reader, 1)
	}
	wantPulls := int32(1)
	if udpRequired {
		wantPulls++
	}
	if got := upstream.pulls.Load(); got != wantPulls {
		t.Fatalf("upstream opened %d times, want %d", got, wantPulls)
	}
	if found, err := app.control(ctx, configured.ID, "stop", userAccess{Superadmin: true}); err != nil || !found {
		t.Fatalf("Record OFF failed: %v", err)
	}
	for _, client := range clients[:2] {
		done := make(chan error, 1)
		go func() { done <- client.Wait() }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("Record OFF did not disconnect an active reader")
		}
	}
	if client, _, err := dial(relay.localAddress(recordPath)); err == nil {
		client.Close()
		t.Fatal("Record OFF accepted a new reader")
	}
	send(2)
	expect(readers[2], 2)
	if got := upstream.pulls.Load(); got != wantPulls {
		t.Fatalf("Live reopened the shared camera source %d times", got)
	}
}

func TestRelayCompletesHEVCParametersFromRTP(t *testing.T) {
	sps := []byte{0x42, 0x01, 0x01}
	pps := []byte{0x44, 0x01, 0x02}
	codec := &format.H265{PayloadTyp: 96, SPS: sps, PPS: pps}
	ready, collect := collectHEVCParams(codec)
	if ready == nil || collect == nil {
		t.Fatal("missing VPS should require in-band parameters")
	}
	select {
	case <-ready:
		t.Fatal("HEVC parameters became ready without a VPS")
	default:
	}
	payload := []byte{0x40, 0x01, 0x03}
	collect(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 96, Marker: true, SequenceNumber: 1}, Payload: payload})
	select {
	case <-ready:
	default:
		t.Fatal("in-band VPS did not complete the HEVC parameters")
	}
	payload[2] = 0
	vps, _, _ := codec.SafeParams()
	if len(vps) != 3 || vps[2] != 3 {
		t.Fatal("relay did not keep an independent copy of the VPS")
	}
	if ready, _ := collectHEVCParams(codec); ready != nil {
		t.Fatal("complete SDP parameters should be ready immediately")
	}
}
