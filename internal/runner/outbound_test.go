// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"bytes"
	"testing"
	"time"
)

func TestOutboundEnqueueDoesNotBlockWhenFull(t *testing.T) {
	o := newOutbound(func(write func() error) error { return write() })
	item := outItem{video: true, key: true, write: func() error { return nil }}
	for i := 0; i < outQueue; i++ {
		queued, began := o.enqueue(item)
		if !queued || began {
			t.Fatalf("fill %d queued=%v began=%v", i, queued, began)
		}
	}
	queued, began := o.enqueue(outItem{video: true, write: func() error { return nil }})
	if queued || !began {
		t.Fatalf("overflow queued=%v began=%v", queued, began)
	}
	skipped, beganSkip := o.enqueue(outItem{video: true, write: func() error { return nil }})
	if skipped || beganSkip {
		t.Fatalf("skip queued=%v began=%v", skipped, beganSkip)
	}
	o.start()
	o.closeAndWait()
}

func TestOutboundKeyframeClearsSkip(t *testing.T) {
	o := newOutbound(func(write func() error) error { return write() })
	o.start()
	defer o.closeAndWait()
	o.mu.Lock()
	o.skip = true
	o.mu.Unlock()
	queued, _ := o.enqueue(outItem{video: true, key: true, write: func() error { return nil }})
	if !queued {
		t.Fatal("keyframe not queued")
	}
	o.mu.Lock()
	skipping := o.skip
	o.mu.Unlock()
	if skipping {
		t.Fatal("keyframe left the queue skipping")
	}
}

func TestCloneAUKeepsSEIBytes(t *testing.T) {
	sei := []byte{0x06, 0x05, 0xdc, 0x45}
	idr := []byte{0x65, 0x88}
	au := [][]byte{sei, idr}
	cloned := cloneAU(au)
	sei[1] = 0
	if cloned[0][1] != 0x05 || !bytes.Equal(cloned[1], idr) {
		t.Fatal("cloned AU aliases the source or dropped the SEI")
	}
}

func TestMediaClockRepairsBackwardAndHugeJump(t *testing.T) {
	var c mediaClock
	now := time.Unix(0, 0)
	pts, dts, skew := c.mapTS(true, 100*time.Millisecond, 100*time.Millisecond, now)
	if pts != 100*time.Millisecond || dts != 100*time.Millisecond || skew != 0 {
		t.Fatalf("start %s %s %s", pts, dts, skew)
	}
	pts, dts, _ = c.mapTS(true, 180*time.Millisecond, 150*time.Millisecond, now)
	if pts != 180*time.Millisecond || dts != 150*time.Millisecond {
		t.Fatalf("cts %s %s", pts, dts)
	}
	_, dts, _ = c.mapTS(true, 10*time.Millisecond, 10*time.Millisecond, now)
	if dts != 151*time.Millisecond {
		t.Fatalf("backward out %s", dts)
	}
	_, dts, _ = c.mapTS(false, 10*time.Millisecond, 10*time.Millisecond, now)
	if dts != 151*time.Millisecond {
		t.Fatalf("audio did not share the offset: %s", dts)
	}
	_, dts, _ = c.mapTS(true, 30*time.Second, 30*time.Second, now)
	if dts != 152*time.Millisecond {
		t.Fatalf("huge jump out %s", dts)
	}
	_, dts, _ = c.mapTS(true, 30*time.Second+50*time.Millisecond, 30*time.Second+50*time.Millisecond, now)
	if dts != 202*time.Millisecond {
		t.Fatalf("step after jump %s", dts)
	}
}

func TestMediaClockKeepsSmallGapAndRateLimitsSkew(t *testing.T) {
	var c mediaClock
	now := time.Unix(0, 0)
	c.mapTS(true, 0, 0, now)
	_, dts, _ := c.mapTS(true, 2*time.Second, 2*time.Second, now)
	if dts != 2*time.Second {
		t.Fatalf("gap rewritten: %s", dts)
	}
	_, _, skew := c.mapTS(false, 0, 0, now)
	if skew != 2*time.Second {
		t.Fatalf("skew %s", skew)
	}
	_, _, skew = c.mapTS(false, 0, 0, now.Add(time.Second))
	if skew != 0 {
		t.Fatalf("skew logged again: %s", skew)
	}
	_, _, skew = c.mapTS(false, 0, 0, now.Add(11*time.Second))
	if skew != 2*time.Second {
		t.Fatalf("skew after quiet %s", skew)
	}
}
