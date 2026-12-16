// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/bluenviron/gortmplib/pkg/codecs"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
)

const (
	// maxCorruptAUs is consecutive invalid video AUs before the relay exits.
	maxCorruptAUs = 32
	maxNALUBytes  = h264.MaxAccessUnitSize
)

// errBitstreamFault means outbound video looked corrupt; worker should reconnect.
var errBitstreamFault = errors.New("corrupt bitstream")

// errParamChanged is the H265 path. An enhanced sequence header cannot carry a
// DTS from outside gortmplib, so that relay reconnects. H264 rewrites in place.
var errParamChanged = errors.New("parameter set changed")

// mediaGate holds media until the first H264/H265 random-access AU, and trips
// the relay after a streak of invalid NAL headers (black-screen class faults).
type mediaGate struct {
	open bool
	bad  int
}

func newMediaGate(needRAP bool) *mediaGate {
	return &mediaGate{open: !needRAP}
}

func (g *mediaGate) opened() bool { return g.open }

func (g *mediaGate) noteGood() { g.bad = 0 }

func (g *mediaGate) noteBad() error {
	g.bad++
	if g.bad >= maxCorruptAUs {
		return fmt.Errorf("%w: %d consecutive invalid AUs", errBitstreamFault, g.bad)
	}
	return nil
}

// acceptH264 returns whether to write this AU, or a terminal fault error.
func (g *mediaGate) acceptH264(au [][]byte) (bool, error) {
	if err := validateH264AU(au); err != nil {
		return false, g.noteBad()
	}
	g.noteGood()
	if !g.open {
		if !h264.IsRandomAccess(au) {
			return false, nil
		}
		g.open = true
	}
	return true, nil
}

// acceptH265 is the H265 counterpart of acceptH264.
func (g *mediaGate) acceptH265(au [][]byte) (bool, error) {
	if err := validateH265AU(au); err != nil {
		return false, g.noteBad()
	}
	g.noteGood()
	if !g.open {
		if !h265.IsRandomAccess(au) {
			return false, nil
		}
		g.open = true
	}
	return true, nil
}

// acceptOtherVideo opens the gate on the first frame of non-AVC/HEVC video.
func (g *mediaGate) acceptOtherVideo() bool {
	g.open = true
	g.noteGood()
	return true
}

func validateH264AU(au [][]byte) error {
	if len(au) == 0 {
		return errors.New("empty AU")
	}
	total := 0
	for _, nalu := range au {
		if len(nalu) == 0 {
			return errors.New("empty NALU")
		}
		total += len(nalu)
		if total > maxNALUBytes {
			return errors.New("AU too large")
		}
		// forbidden_zero_bit must be 0 (ITU-T H.264).
		if nalu[0]&0x80 != 0 {
			return errors.New("forbidden_zero_bit set")
		}
		typ := h264.NALUType(nalu[0] & 0x1F)
		if typ == 0 {
			return errors.New("NALU type 0")
		}
	}
	return nil
}

func h264ParamChanged(codec *codecs.H264, au [][]byte) bool {
	_, _, changed := nextH264Params(codec, au)
	return changed
}

// nextH264Params pairs a new SPS or PPS with the set latched at connect.
// A repeat of the same bytes is not a change. No parameter NAL is not a change.
func nextH264Params(codec *codecs.H264, au [][]byte) (sps, pps []byte, changed bool) {
	gotS, gotP := firstH264Params(au)
	if gotS == nil && gotP == nil {
		return nil, nil, false
	}
	sps, pps = codec.SPS, codec.PPS
	if gotS != nil {
		sps = gotS
	}
	if gotP != nil {
		pps = gotP
	}
	if bytes.Equal(sps, codec.SPS) && bytes.Equal(pps, codec.PPS) {
		return nil, nil, false
	}
	return sps, pps, true
}

func firstH264Params(au [][]byte) (sps, pps []byte) {
	for _, nalu := range au {
		if len(nalu) == 0 {
			continue
		}
		switch h264.NALUType(nalu[0] & 0x1F) {
		case h264.NALUTypeSPS:
			if sps == nil {
				sps = nalu
			}
		case h264.NALUTypePPS:
			if pps == nil {
				pps = nalu
			}
		}
	}
	return sps, pps
}

func h265ParamChanged(codec *codecs.H265, au [][]byte) bool {
	vps, sps, pps := firstH265Params(au)
	if vps != nil && !bytes.Equal(vps, codec.VPS) {
		return true
	}
	if sps != nil && !bytes.Equal(sps, codec.SPS) {
		return true
	}
	return pps != nil && !bytes.Equal(pps, codec.PPS)
}

func firstH265Params(au [][]byte) (vps, sps, pps []byte) {
	for _, nalu := range au {
		if len(nalu) < 2 {
			continue
		}
		switch h265.NALUType((nalu[0] >> 1) & 0x3F) {
		case h265.NALUType_VPS_NUT:
			if vps == nil {
				vps = nalu
			}
		case h265.NALUType_SPS_NUT:
			if sps == nil {
				sps = nalu
			}
		case h265.NALUType_PPS_NUT:
			if pps == nil {
				pps = nalu
			}
		}
	}
	return vps, sps, pps
}

func validateH265AU(au [][]byte) error {
	if len(au) == 0 {
		return errors.New("empty AU")
	}
	total := 0
	for _, nalu := range au {
		if len(nalu) == 0 {
			return errors.New("empty NALU")
		}
		total += len(nalu)
		if total > maxNALUBytes {
			return errors.New("AU too large")
		}
		if nalu[0]&0x80 != 0 {
			return errors.New("forbidden_zero_bit set")
		}
	}
	return nil
}
