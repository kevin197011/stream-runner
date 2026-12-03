// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"errors"
	"fmt"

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
