// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"bytes"
	"testing"
	"time"

	"github.com/bluenviron/gortmplib/pkg/codecs"
	"github.com/bluenviron/gortmplib/pkg/message"
)

// 1920x1080 baseline, the sample gortmplib itself unmarshals.
var sampleSPS = []byte{
	0x67, 0x42, 0xc0, 0x28, 0xd9, 0x00, 0x78, 0x02,
	0x27, 0xe5, 0x84, 0x00, 0x00, 0x03, 0x00, 0x04,
	0x00, 0x00, 0x03, 0x00, 0xf0, 0x3c, 0x60, 0xc9, 0x20,
}

var samplePPS = []byte{0x68, 0xce, 0x38, 0x80}

type captureConn struct {
	msgs []message.Message
	err  error
}

func (c *captureConn) BytesReceived() uint64 { return 0 }
func (c *captureConn) BytesSent() uint64     { return 0 }
func (c *captureConn) Read() (message.Message, error) {
	return nil, bytes.ErrTooLarge
}
func (c *captureConn) Write(msg message.Message) error {
	if c.err != nil {
		return c.err
	}
	c.msgs = append(c.msgs, msg)
	return nil
}

func TestApplyH264ParamsRewritesHeader(t *testing.T) {
	codec := &codecs.H264{SPS: []byte{0x67, 0x01}, PPS: []byte{0x68, 0x01}}
	sps := bytes.Clone(sampleSPS)
	pps := bytes.Clone(samplePPS)
	conn := &captureConn{}
	dts := 1500 * time.Millisecond

	updated, err := applyH264Params(codec, [][]byte{sps, pps}, dts, conn)
	if err != nil || !updated {
		t.Fatalf("apply: updated=%v err=%v", updated, err)
	}
	if len(conn.msgs) != 1 {
		t.Fatalf("writes: %d", len(conn.msgs))
	}
	video, ok := conn.msgs[0].(*message.Video)
	if !ok {
		t.Fatalf("message %T", conn.msgs[0])
	}
	if video.PacketType != message.VideoPacketTypeConfig || video.Codec != message.CodecH264 {
		t.Fatalf("packet type %d codec %d", video.PacketType, video.Codec)
	}
	if video.DTS != dts {
		t.Fatalf("dts %s", video.DTS)
	}
	got := video.AVCConfig.SequenceParameterSets[0].NALUnit
	if !bytes.Equal(got, sampleSPS) || !bytes.Equal(video.AVCConfig.PictureParameterSets[0].NALUnit, samplePPS) {
		t.Fatal("config parameter sets")
	}
	sps[1] = 0
	if codec.SPS[1] != sampleSPS[1] || bytes.Equal(codec.SPS, sps) {
		t.Fatal("latched SPS aliases the access unit")
	}

	again, err := applyH264Params(codec, [][]byte{bytes.Clone(sampleSPS), bytes.Clone(samplePPS)}, dts, conn)
	if err != nil || again || len(conn.msgs) != 1 {
		t.Fatalf("repeat: updated=%v err=%v writes=%d", again, err, len(conn.msgs))
	}
}

func TestApplyH264ParamsKeepsLatchedHalf(t *testing.T) {
	codec := &codecs.H264{SPS: []byte{0x67, 0x01}, PPS: bytes.Clone(samplePPS)}
	conn := &captureConn{}
	updated, err := applyH264Params(codec, [][]byte{bytes.Clone(sampleSPS)}, time.Second, conn)
	if err != nil || !updated {
		t.Fatalf("apply: updated=%v err=%v", updated, err)
	}
	video := conn.msgs[0].(*message.Video)
	if !bytes.Equal(video.AVCConfig.PictureParameterSets[0].NALUnit, samplePPS) {
		t.Fatal("pps was dropped")
	}
	if !bytes.Equal(codec.PPS, samplePPS) || !bytes.Equal(codec.SPS, sampleSPS) {
		t.Fatal("codec not latched")
	}
}
