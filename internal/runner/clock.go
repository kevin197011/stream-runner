// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import "time"

const (
	// maxDTSJump is a forward gap that still passes through. Larger gaps and any
	// backward step are treated as a broken timeline, not a real pause.
	maxDTSJump = 10 * time.Second
	// avSkewWarn is when to log that audio and video PTS have drifted apart.
	avSkewWarn = 500 * time.Millisecond
)

// mediaClock keeps one offset for every track. Video DTS is the master.
// A small forward gap is copied. A backward step or a jump past maxDTSJump
// shifts the offset so the output DTS stays monotonic. Audio uses that same
// offset, so the relay does not add its own lip-sync error.
type mediaClock struct {
	have    bool
	lastSrc time.Duration
	lastOut time.Duration
	off     time.Duration

	haveV    bool
	haveA    bool
	lastV    time.Duration
	lastA    time.Duration
	lastWarn time.Time
}

// mapTS returns output PTS/DTS. skew is non-zero at most once every 10s when
// the mapped audio and video PTS differ by more than avSkewWarn.
func (c *mediaClock) mapTS(video bool, pts, dts time.Duration, now time.Time) (time.Duration, time.Duration, time.Duration) {
	if video {
		switch {
		case !c.have:
			c.have = true
			c.off = 0
			c.lastSrc = dts
			c.lastOut = dts
		case dts < c.lastSrc || dts-c.lastSrc > maxDTSJump:
			c.lastOut += time.Millisecond
			c.off = c.lastOut - dts
			c.lastSrc = dts
		default:
			c.lastSrc = dts
			c.lastOut = dts + c.off
		}
	}
	outDTS := dts + c.off
	outPTS := pts + c.off
	if video {
		c.haveV = true
		c.lastV = outPTS
	} else {
		c.haveA = true
		c.lastA = outPTS
	}
	if !c.haveV || !c.haveA {
		return outPTS, outDTS, 0
	}
	delta := c.lastV - c.lastA
	if delta < 0 {
		delta = -delta
	}
	if delta <= avSkewWarn {
		return outPTS, outDTS, 0
	}
	if !c.lastWarn.IsZero() && now.Sub(c.lastWarn) < 10*time.Second {
		return outPTS, outDTS, 0
	}
	c.lastWarn = now
	return outPTS, outDTS, delta
}
