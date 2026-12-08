// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"context"
	"sync"
	"time"
)

const (
	// publishGapDuration is the minimum wall time between destination
	// publisher handshakes process-wide. Overlapping publishes to the same
	// SRS were observed to leave zombie sessions and stuck DVR .tmp files.
	publishGapDuration = time.Second
	// startStaggerDuration spaces worker loop starts after reload/boot so
	// play+publish storms do not all hit the destination at once.
	startStaggerDuration = 500 * time.Millisecond
)

var (
	publishMu   sync.Mutex
	lastPublish time.Time
)

// waitPublishSlot serializes destination publishes with at least
// publishGapDuration between handshakes. Hold the lock while waiting so
// waiters queue instead of racing on the same lastPublish stamp.
func waitPublishSlot(ctx context.Context) error {
	publishMu.Lock()
	defer publishMu.Unlock()
	if !lastPublish.IsZero() {
		wait := publishGapDuration - time.Since(lastPublish)
		if wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	lastPublish = time.Now()
	return nil
}
