// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestWaitPublishSlotSpacesHandshakes(t *testing.T) {
	publishMu.Lock()
	lastPublish = time.Time{}
	publishMu.Unlock()

	ctx := context.Background()
	started := make(chan time.Time, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := waitPublishSlot(ctx); err != nil {
				t.Errorf("waitPublishSlot: %v", err)
				return
			}
			started <- time.Now()
		}()
	}
	wg.Wait()
	close(started)

	var times []time.Time
	for ts := range started {
		times = append(times, ts)
	}
	if len(times) != 2 {
		t.Fatalf("got %d slots", len(times))
	}
	gap := times[1].Sub(times[0])
	if gap < 0 {
		gap = -gap
	}
	if gap < publishGapDuration-50*time.Millisecond {
		t.Fatalf("publish gap %v want >= ~%v", gap, publishGapDuration)
	}
}

func TestWaitPublishSlotRespectsCancel(t *testing.T) {
	publishMu.Lock()
	lastPublish = time.Now()
	publishMu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := waitPublishSlot(ctx)
	if err == nil {
		t.Fatal("expected ctx cancel error")
	}
}

func TestWorkerStartDelayBeforeFirstRelay(t *testing.T) {
	orig := relayOnce
	var starts []time.Time
	var mu sync.Mutex
	relayOnce = func(ctx context.Context, id, src, dst string) error {
		mu.Lock()
		starts = append(starts, time.Now())
		mu.Unlock()
		<-ctx.Done()
		return ctx.Err()
	}
	t.Cleanup(func() { relayOnce = orig })

	delay := 200 * time.Millisecond
	begun := time.Now()
	w := &StreamWorker{
		cfg:        StreamConfig{ID: "stagger", Src: "rtmp://a/live/x", Dst: "rtmp://b/live/x"},
		startDelay: delay,
	}
	w.Start()
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(starts)
		mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("relay did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	first := starts[0]
	mu.Unlock()
	if first.Sub(begun) < delay-30*time.Millisecond {
		t.Fatalf("first relay after %v want >= %v", first.Sub(begun), delay)
	}

	done := make(chan struct{})
	go func() {
		w.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop hung")
	}
}
