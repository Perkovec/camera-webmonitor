package main

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"
)

func TestVideoBridgeRepacketize(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		format  format.Format
		params  [][]byte
		picture []byte
	}{
		{
			"H264",
			&format.H264{PayloadTyp: 96, PacketizationMode: 1, SPS: []byte{0x67, 1}, PPS: []byte{0x68, 2}},
			[][]byte{{0x67, 1}, {0x68, 2}},
			[]byte{0x65, 1},
		},
		{
			"H265",
			&format.H265{PayloadTyp: 96, VPS: []byte{0x40, 1}, SPS: []byte{0x42, 1}, PPS: []byte{0x44, 1}},
			[][]byte{{0x40, 1}, {0x42, 1}, {0x44, 1}},
			[]byte{0x26, 1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			desc := &description.Session{Medias: []*description.Media{{
				Type: description.MediaTypeVideo, Formats: []format.Format{tc.format},
			}}}
			_, v, err := selectVideo(desc)
			if err != nil {
				t.Fatal(err)
			}
			_, receiver, err := selectVideo(desc)
			if err != nil {
				t.Fatal(err)
			}
			// A large random access NAL must survive fragmentation unchanged.
			picture := append(tc.picture, bytes.Repeat([]byte{0xab}, 3000)...)
			in := &rtp.Packet{Header: rtp.Header{Version: 2, Timestamp: 987654, Marker: true}, Payload: picture}
			packets := v.repacketize(in)
			if len(packets) < 3 {
				t.Fatalf("got %d packets", len(packets))
			}
			for i, p := range packets {
				last := i == len(packets)-1
				if len(p.Payload) > 1150 || p.Marker != last {
					t.Fatalf("invalid RTP fragment %d", i)
				}
				if p.Timestamp != in.Timestamp {
					t.Fatalf("timestamp changed: %d", p.Timestamp)
				}
				au, _, err := receiver.unpack(p)
				if last && (err != nil || !reflect.DeepEqual(au, append(tc.params, picture))) {
					t.Fatalf("encoded picture or parameter sets changed: %v", err)
				}
			}
		})
	}
}
