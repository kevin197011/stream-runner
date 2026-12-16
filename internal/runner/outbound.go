// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"errors"
	"sync"
)

// outQueue bounds how many packets sit between the source read and the publish
// write. A full queue must not block the read loop.
const outQueue = 16

// errPublishStalled means a sequence header could not be queued. Media packets
// are dropped instead; a missed header has to reconnect.
var errPublishStalled = errors.New("publish queue full")

type outItem struct {
	header bool
	video  bool
	key    bool
	write  func() error
}

// outbound moves publish writes off the source-read goroutine.
type outbound struct {
	write func(func() error) error

	mu     sync.Mutex
	ch     chan outItem
	closed bool
	skip   bool

	done chan struct{}
}

func newOutbound(write func(func() error) error) *outbound {
	return &outbound{
		write: write,
		ch:    make(chan outItem, outQueue),
		done:  make(chan struct{}),
	}
}

func (o *outbound) start() {
	go func() {
		defer close(o.done)
		for item := range o.ch {
			if item.write == nil {
				continue
			}
			if err := o.write(item.write); err != nil {
				return
			}
		}
	}()
}

// enqueue never blocks. beganSkip is true only on the packet that filled the queue.
// A later video keyframe clears the skip. Headers are not skipped; if they do not
// fit, queued is false and the caller reconnects.
func (o *outbound) enqueue(item outItem) (queued, beganSkip bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return false, false
	}
	if o.skip && !item.header && !(item.video && item.key) {
		return false, false
	}
	select {
	case o.ch <- item:
		if item.video && item.key {
			o.skip = false
		}
		return true, false
	default:
		began := !o.skip
		o.skip = true
		return false, began
	}
}

func (o *outbound) closeAndWait() {
	o.mu.Lock()
	if !o.closed {
		o.closed = true
		close(o.ch)
	}
	o.mu.Unlock()
	<-o.done
}

func cloneAU(au [][]byte) [][]byte {
	out := make([][]byte, len(au))
	for i, nalu := range au {
		out[i] = append([]byte(nil), nalu...)
	}
	return out
}
