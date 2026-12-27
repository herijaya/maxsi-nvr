package main

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bluenviron/gortsplib/v4"
	"github.com/bluenviron/gortsplib/v4/pkg/base"
	"github.com/bluenviron/gortsplib/v4/pkg/description"
	"github.com/bluenviron/gortsplib/v4/pkg/format"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

type webRTCServer struct {
	api   *webrtc.API
	slots chan struct{}
}

func startWebRTC(ctx context.Context, listen, advertised string) (*webRTCServer, error) {
	ip := net.ParseIP(advertised)
	if ip == nil || ip.To4() == nil {
		return nil, errors.New("WebRTC memerlukan alamat IPv4 untuk ICE")
	}
	socket, err := net.ListenPacket("udp4", listen)
	if err != nil {
		return nil, err
	}
	mux := webrtc.NewICEUDPMux(nil, socket)
	context.AfterFunc(ctx, func() { _ = mux.Close() })
	var settings webrtc.SettingEngine
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetICEUDPMux(mux)
	settings.SetNAT1To1IPs([]string{ip.String()}, webrtc.ICECandidateTypeHost)
	return &webRTCServer{api: webrtc.NewAPI(webrtc.WithSettingEngine(settings)), slots: make(chan struct{}, 24)}, nil
}

func (s *webRTCServer) offer(grant context.Context, w http.ResponseWriter, r *http.Request, source string, authorize func() bool) {
	if s == nil {
		sendJSON(w, 503, map[string]string{"error": "WebRTC belum tersedia"})
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/sdp") {
		sendJSON(w, 415, map[string]string{"error": "Format sesi WebRTC tidak valid"})
		return
	}
	offer, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
	if err != nil {
		sendJSON(w, 400, map[string]string{"error": "Data sesi WebRTC tidak valid"})
		return
	}
	select {
	case s.slots <- struct{}{}:
	default:
		sendJSON(w, 503, map[string]string{"error": "Kapasitas penonton WebRTC penuh"})
		return
	}
	w = playbackResponse(w)
	ctx, cancel := context.WithCancel(grant)
	stopRequest := context.AfterFunc(r.Context(), cancel)
	defer stopRequest()
	err = s.negotiate(ctx, cancel, w, source, string(offer), authorize)
	if err != nil {
		cancel()
		<-s.slots
		sendJSON(w, 503, map[string]string{"error": err.Error()})
	}
}

func (s *webRTCServer) negotiate(ctx context.Context, cancel context.CancelFunc, w http.ResponseWriter, source, offer string, authorize func() bool) error {
	peer, err := s.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return errors.New("Sesi WebRTC tidak dapat dibuat")
	}
	handedOff := false
	defer func() {
		if !handedOff {
			_ = peer.Close()
		}
	}()
	connected := make(chan struct{}, 1)
	peer.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			select {
			case connected <- struct{}{}:
			default:
			}
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateDisconnected:
			cancel()
		}
	})
	if err := peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return errors.New("Penawaran WebRTC tidak valid")
	}
	address, err := base.ParseURL(source)
	if err != nil {
		return errors.New("Sumber relay tidak valid")
	}
	transport := gortsplib.TransportTCP
	client := &gortsplib.Client{Transport: &transport, ReadTimeout: 12 * time.Second, WriteTimeout: 5 * time.Second}
	if err := client.Start(address.Scheme, address.Host); err != nil {
		return errors.New("Relay video tidak tersedia")
	}
	stopClient := context.AfterFunc(ctx, client.Close)
	defer func() {
		if !handedOff {
			stopClient()
			client.Close()
		}
	}()
	desc, _, err := client.Describe(address)
	if err != nil {
		return errors.New("Relay video belum siap")
	}
	var codec *format.H264
	media := desc.FindFormat(&codec)
	if media == nil {
		return errors.New("Keluaran WebRTC ini memerlukan sumber Live H.264")
	}
	if _, err := client.Setup(desc.BaseURL, media, 0, 0); err != nil {
		return errors.New("Video tidak dapat disiapkan")
	}
	sps, _ := codec.SafeParams()
	fmtp := "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"
	if len(sps) >= 4 {
		fmtp = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=" + hex.EncodeToString(sps[1:4])
	}
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: fmtp,
	}, "video", "maxsi-nvr")
	if err != nil {
		return errors.New("Track WebRTC tidak dapat dibuat")
	}
	sender, err := peer.AddTrack(track)
	if err != nil {
		return errors.New("Track video tidak cocok dengan browser")
	}
	decoder, err := codec.CreateDecoder()
	if err != nil {
		return errors.New("Paket H.264 tidak dapat dibaca")
	}
	encoder, err := codec.CreateEncoder()
	if err != nil {
		return errors.New("Paket H.264 tidak dapat dikirim")
	}
	encoder.PacketizationMode = 1
	encoder.PayloadMaxSize = 1150
	client.OnPacketRTP(media, codec, func(packet *rtp.Packet) {
		units, err := decoder.Decode(packet)
		if err != nil {
			return
		}
		for _, unit := range units {
			if len(unit) > 0 && unit[0]&31 == 5 {
				sps, pps := codec.SafeParams()
				if len(sps) > 0 && len(pps) > 0 {
					units = append([][]byte{sps, pps}, units...)
				}
				break
			}
		}
		packets, err := encoder.Encode(units)
		if err != nil {
			return
		}
		for _, item := range packets {
			item.Timestamp = packet.Timestamp
			_ = track.WriteRTP(item)
		}
	})
	senders := []*webrtc.RTPSender{sender}
	for _, transceiver := range peer.GetTransceivers() {
		if transceiver.Kind() != webrtc.RTPCodecTypeAudio || transceiver.Direction() != webrtc.RTPTransceiverDirectionSendonly {
			continue
		}
		if audio := addWebRTCAudio(peer, client, desc, transceiver.Receiver().GetParameters().Codecs); audio != nil {
			senders = append(senders, audio)
		} else {
			_ = transceiver.Stop()
			for _, media := range desc.Medias {
				if media.Type == description.MediaTypeAudio {
					w.Header().Set("X-Maxsi-Audio", "mse")
					break
				}
			}
		}
		break
	}
	answer, err := peer.CreateAnswer(nil)
	if err != nil {
		return errors.New("Browser dan sumber video tidak memiliki codec yang sama")
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(answer); err != nil {
		return errors.New("Jawaban sesi WebRTC tidak dapat dibuat")
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		return errors.New("Sesi WebRTC terputus")
	case <-time.After(4 * time.Second):
		return errors.New("Alamat WebRTC tidak dapat disiapkan")
	}
	if _, err := client.Play(nil); err != nil {
		return errors.New("Relay tidak dapat memulai video")
	}
	handedOff = true
	go func() {
		defer func() {
			cancel()
			stopClient()
			client.Close()
			_ = peer.Close()
			<-s.slots
		}()
		upstreamDone := make(chan struct{})
		go func() {
			_ = client.Wait()
			close(upstreamDone)
		}()
		for _, sender := range senders {
			go func() {
				buffer := make([]byte, 1500)
				for {
					if _, _, err := sender.Read(buffer); err != nil {
						return
					}
				}
			}()
		}
		select {
		case <-connected:
			waitForWebRTC(ctx, upstreamDone, authorize)
		case <-ctx.Done():
		case <-upstreamDone:
		case <-time.After(20 * time.Second):
		}
	}()
	sendFile(w, 200, "application/sdp", []byte(peer.LocalDescription().SDP))
	return nil
}

func addWebRTCAudio(peer *webrtc.PeerConnection, client *gortsplib.Client, desc *description.Session, offered []webrtc.RTPCodecParameters) *webrtc.RTPSender {
	for _, media := range desc.Medias {
		for _, codec := range media.Formats {
			capability, ok := webRTCAudioCodec(codec)
			if !ok || !slices.ContainsFunc(offered, func(other webrtc.RTPCodecParameters) bool {
				return strings.EqualFold(other.MimeType, capability.MimeType) && other.ClockRate == capability.ClockRate
			}) {
				continue
			}
			track, err := webrtc.NewTrackLocalStaticRTP(capability, "audio", "maxsi-nvr")
			if err != nil {
				continue
			}
			sender, err := peer.AddTrack(track)
			if err != nil {
				continue
			}
			if _, err := client.Setup(desc.BaseURL, media, 0, 0); err != nil {
				_ = peer.RemoveTrack(sender)
				return nil
			}
			client.OnPacketRTP(media, codec, func(packet *rtp.Packet) { _ = track.WriteRTP(packet) })
			return sender
		}
	}
	return nil
}

func webRTCAudioCodec(codec format.Format) (webrtc.RTPCodecCapability, bool) {
	switch codec := codec.(type) {
	case *format.G711:
		if codec.SampleRate == 8000 && codec.ChannelCount == 1 {
			mime := webrtc.MimeTypePCMA
			if codec.MULaw {
				mime = webrtc.MimeTypePCMU
			}
			return webrtc.RTPCodecCapability{MimeType: mime, ClockRate: 8000}, true
		}
	case *format.Opus:
		if codec.ChannelCount <= 2 {
			return webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, true
		}
	}
	return webrtc.RTPCodecCapability{}, false
}

func waitForWebRTC(ctx context.Context, upstreamDone <-chan struct{}, authorize func() bool) {
	var check <-chan time.Time
	if authorize != nil {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		check = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-upstreamDone:
			return
		case <-check:
			if !authorize() {
				return
			}
		}
	}
}
