// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"errors"
	"testing"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
)

func TestMediaGateWaitsForIDR(t *testing.T) {
	g := newMediaGate(true)
	nonIDR := [][]byte{{byte(h264.NALUTypeNonIDR), 0x01}}
	ok, err := g.acceptH264(nonIDR)
	if err != nil || ok {
		t.Fatalf("non-IDR before open: ok=%v err=%v", ok, err)
	}
	if g.opened() {
		t.Fatal("gate should stay closed")
	}
	idr := [][]byte{{byte(h264.NALUTypeIDR), 0x01}}
	ok, err = g.acceptH264(idr)
	if err != nil || !ok || !g.opened() {
		t.Fatalf("IDR: ok=%v err=%v open=%v", ok, err, g.opened())
	}
	ok, err = g.acceptH264(nonIDR)
	if err != nil || !ok {
		t.Fatalf("P after open: ok=%v err=%v", ok, err)
	}
}

func TestMediaGateCorruptStreak(t *testing.T) {
	g := newMediaGate(true)
	bad := [][]byte{{0x80 | byte(h264.NALUTypeIDR), 0x01}} // forbidden bit
	var err error
	var ok bool
	for i := 0; i < maxCorruptAUs-1; i++ {
		ok, err = g.acceptH264(bad)
		if ok || err != nil {
			t.Fatalf("iter %d: ok=%v err=%v", i, ok, err)
		}
	}
	ok, err = g.acceptH264(bad)
	if ok || !errors.Is(err, errBitstreamFault) {
		t.Fatalf("want bitstream fault, ok=%v err=%v", ok, err)
	}
}

func TestValidateH264AU(t *testing.T) {
	if err := validateH264AU(nil); err == nil {
		t.Fatal("empty AU")
	}
	if err := validateH264AU([][]byte{{}}); err == nil {
		t.Fatal("empty NALU")
	}
	if err := validateH264AU([][]byte{{0x00, 0x01}}); err == nil {
		t.Fatal("type 0")
	}
	if err := validateH264AU([][]byte{{byte(h264.NALUTypeSPS), 0x01}}); err != nil {
		t.Fatal(err)
	}
}

func TestPublishSettle(t *testing.T) {
	if d := publishSettle(connectedMin); d != publishSettleHealthy {
		t.Fatalf("healthy settle=%v", d)
	}
	if d := publishSettle(connectedMin - 1); d != publishSettleShort {
		t.Fatalf("short settle=%v", d)
	}
}
