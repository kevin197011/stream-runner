// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"bytes"
	"errors"
	"time"

	"github.com/abema/go-mp4"
	"github.com/bluenviron/gortmplib"
	"github.com/bluenviron/gortmplib/pkg/codecs"
	"github.com/bluenviron/gortmplib/pkg/message"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
)

// applyH264Params writes one AVC sequence header on the publish connection and
// latches the new parameter sets. gortmplib only emits that header from
// Writer.Initialize, and calling Initialize again starts a second reader.
func applyH264Params(codec *codecs.H264, au [][]byte, dts time.Duration, conn gortmplib.Conn) (bool, error) {
	sps, pps, changed := nextH264Params(codec, au)
	if !changed {
		return false, nil
	}
	if err := writeH264Sequence(conn, sps, pps, dts); err != nil {
		return false, err
	}
	codec.SPS = bytes.Clone(sps)
	codec.PPS = bytes.Clone(pps)
	return true, nil
}

func writeH264Sequence(conn gortmplib.Conn, sps, pps []byte, dts time.Duration) error {
	if len(sps) == 0 || len(pps) == 0 || len(sps) > 0xFFFF || len(pps) > 0xFFFF {
		return errors.New("h264 parameter set missing or too large")
	}
	cfg, err := h264DecoderConfig(sps, pps)
	if err != nil {
		return err
	}
	return conn.Write(&message.Video{
		ChunkStreamID:   message.VideoChunkStreamID,
		MessageStreamID: 0x1000000,
		DTS:             dts,
		FrameType:       message.VideoFrameTypeKeyFrame,
		Codec:           message.CodecH264,
		PacketType:      message.VideoPacketTypeConfig,
		AVCConfig:       cfg,
	})
}

func h264DecoderConfig(sps, pps []byte) (*mp4.AVCDecoderConfiguration, error) {
	var parsed h264.SPS
	if err := parsed.Unmarshal(sps); err != nil {
		return nil, err
	}
	return &mp4.AVCDecoderConfiguration{
		AnyTypeBox: mp4.AnyTypeBox{
			Type: mp4.BoxTypeAvcC(),
		},
		ConfigurationVersion:       1,
		Profile:                    parsed.ProfileIdc,
		ProfileCompatibility:       sps[2],
		Level:                      parsed.LevelIdc,
		Reserved:                   0b111111,
		LengthSizeMinusOne:         3,
		Reserved2:                  0b111,
		NumOfSequenceParameterSets: 1,
		SequenceParameterSets: []mp4.AVCParameterSet{{
			Length:  uint16(len(sps)),
			NALUnit: sps,
		}},
		NumOfPictureParameterSets: 1,
		PictureParameterSets: []mp4.AVCParameterSet{{
			Length:  uint16(len(pps)),
			NALUnit: pps,
		}},
	}, nil
}
