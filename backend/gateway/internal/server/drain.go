package server

import (
	"sync"
	"time"
)

// drainer tracks in-flight streaming requests during graceful shutdown
// (data-plane-gateway §8): after SIGTERM the gateway reports not-ready and
// rejects new /v1 requests, lets in-flight requests finish for DrainTimeout,
// then force-cancels the remaining streams (each records an interrupted
// metering event).
type drainer struct {
	mu           sync.Mutex
	draining     bool
	drainTimeout time.Duration
	next         uint64
	streams      map[uint64]chan struct{}
	wg           sync.WaitGroup
}

func newDrainer(timeout time.Duration) *drainer {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &drainer{drainTimeout: timeout, streams: map[uint64]chan struct{}{}}
}

// Draining reports whether graceful shutdown has begun.
func (d *drainer) Draining() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.draining
}

// begin marks the gateway as draining and, when streams are in flight,
// schedules force-cancellation after the drain timeout. It is idempotent.
func (d *drainer) begin() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.draining = true
}

// waitForStreams waits until every registered stream finishes or, after the
// drain timeout, force-cancels the remaining ones and waits for them to record
// their interrupted metering event (data-plane-gateway §8).
func (d *drainer) waitForStreams() {
	if d == nil {
		return
	}
	d.begin()
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return
	case <-time.After(d.drainTimeout):
		d.forceCancel()
		<-done
	}
}

// activeStreams returns the number of in-flight streams (tests/observability).
func (d *drainer) activeStreams() int {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.streams)
}

// forceCancel closes the cancel channel of every in-flight stream.
func (d *drainer) forceCancel() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, ch := range d.streams {
		close(ch)
		delete(d.streams, id)
	}
}

// registerStream adds an in-flight stream and returns its force-cancel channel
// and a cleanup func. ok is false when the gateway is already draining: the
// caller must reject the new request.
func (d *drainer) registerStream() (ch <-chan struct{}, done func(), ok bool) {
	if d == nil {
		return nil, func() {}, true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.draining {
		return nil, func() {}, false
	}
	d.next++
	id := d.next
	c := make(chan struct{})
	d.streams[id] = c
	d.wg.Add(1)
	return c, func() {
		d.mu.Lock()
		delete(d.streams, id)
		d.mu.Unlock()
		d.wg.Done()
	}, true
}
