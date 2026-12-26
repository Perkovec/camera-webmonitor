package main

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph265"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// One RTSP session per active tile, shared by all viewers of that tile.
type source struct {
	url     string
	mu      sync.Mutex
	current *session
}

type session struct {
	viewers int // guarded by source.mu
	once    sync.Once
	client  *gortsplib.Client
	track   *webrtc.TrackLocalStaticRTP
	err     error
	done    chan struct{}
}

func (s *source) acquire() *session {
	s.mu.Lock()
	if s.current == nil {
		s.current = &session{done: make(chan struct{})}
	}
	current := s.current
	current.viewers++
	s.mu.Unlock()

	current.once.Do(func() {
		current.err = current.start(s.url)
		if current.err != nil {
			close(current.done)
			return
		}
		go func() {
			_ = current.client.Wait()
			close(current.done)
		}()
	})
	return current
}

func (s *source) release(current *session) {
	s.mu.Lock()
	current.viewers--
	last := current.viewers == 0
	if last {
		s.current = nil
	}
	s.mu.Unlock()
	if last && current.client != nil {
		current.client.Close()
	}
}

func (s *session) start(raw string) error {
	u, err := base.ParseURL(raw)
	if err != nil {
		return errors.New("invalid source")
	}
	tcp := gortsplib.ProtocolTCP
	c := &gortsplib.Client{
		Scheme: u.Scheme, Host: u.Host, Protocol: &tcp,
		ReadTimeout: 6 * time.Second, WriteTimeout: 5 * time.Second,
	}
	if err := c.Start(); err != nil {
		return errors.New("RTSP start failed")
	}
	s.client = c
	desc, _, err := c.Describe(u)
	if err != nil {
		return errors.New("RTSP DESCRIBE failed")
	}
	media, video, err := selectVideo(desc)
	if err != nil {
		return err
	}
	if _, err = c.Setup(
		desc.BaseURL,
		media,
		0,
		0,
	); err != nil {
		return errors.New("RTSP SETUP failed")
	}
	s.track, err = webrtc.NewTrackLocalStaticRTP(video.codec, "video", "camera")
	if err != nil {
		return errors.New("cannot create video track")
	}
	c.OnPacketRTP(media, video.format, func(pkt *rtp.Packet) {
		for _, out := range video.repacketize(pkt) {
			// Each peer has its own SRTP writer. A failed peer cleans up via ICE.
			_ = s.track.WriteRTP(out)
		}
	})
	if _, err := c.Play(nil); err != nil {
		return errors.New("RTSP PLAY failed")
	}
	return nil
}

// These codecs only unpack and repack RTP payloads. Encoded picture data
// and 90 kHz timestamps pass through unchanged.
type videoBridge struct {
	format   format.Format
	codec    webrtc.RTPCodecCapability
	unpack   func(*rtp.Packet) ([][]byte, uint32, error)
	pack     func([][]byte) ([]*rtp.Packet, error)
	keyFrame func([][]byte) bool
	params   [][]byte
}

func selectVideo(desc *description.Session) (*description.Media, *videoBridge, error) {
	var avc *format.H264
	var hevc *format.H265
	v := &videoBridge{}
	v.codec.ClockRate = 90000
	if media := desc.FindFormat(&avc); media != nil {
		dec, err := avc.CreateDecoder()
		if err != nil {
			return nil, nil, err
		}
		enc := &rtph264.Encoder{PayloadMaxSize: 1150, PacketizationMode: 1}
		if err := enc.Init(); err != nil {
			return nil, nil, err
		}
		v.codec.MimeType = webrtc.MimeTypeH264
		profile := "42e01f"
		if len(avc.SPS) >= 4 {
			profile = fmt.Sprintf("%x", avc.SPS[1:4])
		}
		v.codec.SDPFmtpLine = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=" + profile
		v.format, v.unpack, v.pack = avc, dec.Decode2, enc.Encode
		v.keyFrame, v.params = h264.IsRandomAccess, [][]byte{avc.SPS, avc.PPS}
		return media, v, nil
	}
	if media := desc.FindFormat(&hevc); media != nil {
		dec, err := hevc.CreateDecoder()
		if err != nil {
			return nil, nil, err
		}
		enc := &rtph265.Encoder{PayloadMaxSize: 1150}
		if err := enc.Init(); err != nil {
			return nil, nil, err
		}
		v.codec.MimeType = webrtc.MimeTypeH265
		v.codec.SDPFmtpLine = "profile-id=1;tier-flag=0;tx-mode=SRST"
		var sps h265.SPS
		if len(hevc.SPS) > 0 && sps.Unmarshal(hevc.SPS) == nil {
			p := sps.ProfileTierLevel
			v.codec.SDPFmtpLine = fmt.Sprintf(
				"profile-id=%d;tier-flag=%d;tx-mode=SRST;level-id=%d",
				p.GeneralProfileIdc,
				p.GeneralTierFlag,
				p.GeneralLevelIdc,
			)
		}
		v.format, v.unpack, v.pack = hevc, dec.Decode2, enc.Encode
		v.keyFrame, v.params = h265.IsRandomAccess, [][]byte{hevc.VPS, hevc.SPS, hevc.PPS}
		return media, v, nil
	}
	return nil, nil, errors.New("expected H.264 or H.265")
}

func (v *videoBridge) repacketize(pkt *rtp.Packet) []*rtp.Packet {
	au, ts, err := v.unpack(pkt)
	if err != nil || len(au) == 0 {
		return nil
	}
	// Parameter sets can be present in SDP only, or change in band.
	// Send the latest set with every random access point for late joiners.
	frame := make([][]byte, 0, len(au))
	for _, nalu := range au {
		if len(nalu) < 2 {
			continue
		}
		index := int(nalu[0]&31) - 7
		if v.codec.MimeType == webrtc.MimeTypeH265 {
			index = int((nalu[0]>>1)&63) - 32
		}
		if index >= 0 && index < len(v.params) {
			v.params[index] = append([]byte{}, nalu...)
			continue
		}
		frame = append(frame, nalu)
	}
	if len(frame) == 0 {
		return nil
	}
	if v.keyFrame(frame) {
		withParams := make([][]byte, 0, len(v.params)+len(frame))
		for _, p := range v.params {
			if len(p) > 0 {
				withParams = append(withParams, p)
			}
		}
		frame = append(withParams, frame...)
	}
	packets, err := v.pack(frame)
	if err != nil {
		return nil
	}
	for _, out := range packets {
		out.Timestamp = ts
	}
	return packets
}
