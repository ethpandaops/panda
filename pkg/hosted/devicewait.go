package hosted

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	maxDeviceWaiters        = 1000
	maxDeviceWaitersPerCode = 4
	deviceWaitPollInterval  = 2 * time.Second
)

var errTooManyWaiters = errors.New("too many agents are waiting")

type deviceWaits struct {
	ctx     context.Context
	decided func(ctx context.Context, waitID string) (bool, error)
	poll    time.Duration

	mu    sync.Mutex
	total int
	codes map[string]*deviceWait
}

type deviceWait struct {
	waiters int
	done    chan struct{}
	closed  bool
	stop    context.CancelFunc
}

func newDeviceWaits(ctx context.Context, decided func(context.Context, string) (bool, error)) *deviceWaits {
	return &deviceWaits{ctx: ctx, decided: decided, poll: deviceWaitPollInterval, codes: map[string]*deviceWait{}}
}

func (d *deviceWaits) join(waitID string) (*deviceWait, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.total >= maxDeviceWaiters {
		return nil, errTooManyWaiters
	}

	w, ok := d.codes[waitID]
	if !ok {
		ctx, stop := context.WithCancel(d.ctx)
		w = &deviceWait{done: make(chan struct{}), stop: stop}
		d.codes[waitID] = w

		go d.watch(ctx, waitID, w, d.poll)
	}

	if w.waiters >= maxDeviceWaitersPerCode {
		return nil, errTooManyWaiters
	}

	w.waiters++
	d.total++

	return w, nil
}

func (d *deviceWaits) leave(waitID string, w *deviceWait) {
	d.mu.Lock()
	defer d.mu.Unlock()

	w.waiters--
	d.total--

	if w.waiters == 0 {
		w.stop()

		if d.codes[waitID] == w {
			delete(d.codes, waitID)
		}
	}
}

func (d *deviceWaits) notify(waitID string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if w, ok := d.codes[waitID]; ok {
		d.closeLocked(w)
	}
}

func (d *deviceWaits) closeLocked(w *deviceWait) {
	if !w.closed {
		w.closed = true
		close(w.done)
	}
}

func (d *deviceWaits) waiting(waitID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	w, ok := d.codes[waitID]

	return ok && w.waiters > 0
}

func (d *deviceWaits) size() (codes, waiters int) {
	d.mu.Lock()
	defer d.mu.Unlock()

	return len(d.codes), d.total
}

func (d *deviceWaits) watch(ctx context.Context, waitID string, w *deviceWait, poll time.Duration) {
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-w.done:
			return
		case <-ticker.C:
		}

		if decided, err := d.decided(ctx, waitID); err == nil && decided {
			d.mu.Lock()
			d.closeLocked(w)
			d.mu.Unlock()

			return
		}
	}
}
