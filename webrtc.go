package main

import (
	"log"
	"net"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
)

type rtcServer struct {
	settings webrtc.SettingEngine
	close    func()
}

func newRTCServer(cfg config) (*rtcServer, error) {
	var settings webrtc.SettingEngine
	settings.SetLite(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetICETimeouts(6*time.Second, 12*time.Second, 2*time.Second)
	if cfg.WebRTCIP != "" {
		err := settings.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
			External:        []string{cfg.WebRTCIP},
			AsCandidateType: webrtc.ICECandidateTypeHost,
			Mode:            webrtc.ICEAddressRewriteReplace,
		})
		if err != nil {
			return nil, err
		}
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: int(cfg.WebRTCPort)})
	if err != nil {
		return nil, err
	}
	mux := webrtc.NewICEUDPMux(nil, conn)
	settings.SetICEUDPMux(mux)
	return &rtcServer{settings: settings, close: func() { _ = mux.Close() }}, nil
}

func (s *rtcServer) peer(track *webrtc.TrackLocalStaticRTP) (*webrtc.PeerConnection, error) {
	// Offer only the codec that the source actually sends.
	engine := &webrtc.MediaEngine{}
	params := webrtc.RTPCodecParameters{RTPCodecCapability: track.Codec(), PayloadType: 96}
	if err := engine.RegisterCodec(params, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(s.settings), webrtc.WithMediaEngine(engine))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, err
	}
	tx, err := pc.AddTransceiverFromTrack(track, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionSendonly,
	})
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	// Reading RTCP drives Pion feedback interceptors. Closing pc unblocks Read.
	go func(sender *webrtc.RTPSender) {
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}(tx.Sender())
	return pc, nil
}

func (s *rtcServer) serve(w http.ResponseWriter, r *http.Request, src *source) {
	upgrader := websocket.Upgrader{HandshakeTimeout: 5 * time.Second}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(64 << 10)
	current := src.acquire()
	defer src.release(current)
	_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if current.err != nil {
		log.Printf("%s: %v", r.URL.Path, current.err)
		_ = ws.WriteJSON(map[string]string{"error": "RTSP"})
		return
	}
	pc, err := s.peer(current.track)
	if err != nil {
		return
	}
	defer pc.Close()
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateDisconnected {
			_ = ws.Close()
		}
	})
	if err := signalPeer(ws, pc); err != nil {
		return
	}

	// The signalling socket also owns the viewer's lifetime.
	left := make(chan struct{})
	go func() {
		defer close(left)
		_ = ws.SetReadDeadline(time.Now().Add(45 * time.Second))
		ws.SetPongHandler(func(string) error { return ws.SetReadDeadline(time.Now().Add(45 * time.Second)) })
		_, _, _ = ws.NextReader()
	}()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-left:
			return
		case <-current.done:
			return
		case <-ping.C:
			if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(3*time.Second)) != nil {
				return
			}
		}
	}
}

func signalPeer(ws *websocket.Conn, pc *webrtc.PeerConnection) error {
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		return err
	}
	select {
	case <-gathered:
	case <-time.After(4 * time.Second):
		return net.ErrClosed
	}
	if err := ws.WriteJSON(pc.LocalDescription()); err != nil {
		return err
	}
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	var answer webrtc.SessionDescription
	if err := ws.ReadJSON(&answer); err != nil {
		return err
	}
	if answer.Type != webrtc.SDPTypeAnswer {
		return webrtc.ErrUnsupportedCodec
	}
	return pc.SetRemoteDescription(answer)
}
