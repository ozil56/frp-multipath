package multipath

import (
	"context"
	"io"
	"sync"
	"time"
)

const maxVisitorsPerTarget = 32
const announceVisitsEvery = 10 * time.Second

type relayPathKey struct {
	role  relayRole
	visit visitID
}

// A publishing connection watches one relay branch. Each admitted access has
// its own separately paired publishing connection on that branch.
type visitRegistry struct {
	mu      sync.Mutex
	active  map[visitID]int
	watcher *visitWatcher
}

type visitWatcher struct {
	wake   chan struct{}
	cancel context.CancelFunc
}

func (r *visitRegistry) admit(id visitID, publisher bool) (func(), bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if publisher {
		return func() {}, r.active[id] != 0
	}
	if r.active[id] == 0 && len(r.active) >= maxVisitorsPerTarget {
		return nil, false
	}
	if r.active == nil {
		r.active = make(map[visitID]int)
	}
	r.active[id]++
	if r.watcher != nil {
		select {
		case r.watcher.wake <- struct{}{}:
		default:
		}
	}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.active[id]--
		if r.active[id] == 0 {
			delete(r.active, id)
		}
	}, true
}

type visitWatchStream interface {
	io.ReadWriter
	SetWriteDeadline(time.Time) error
}

func (r *visitRegistry) watch(ctx context.Context, stream visitWatchStream) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	watcher := &visitWatcher{wake: make(chan struct{}, 1), cancel: cancel}
	r.mu.Lock()
	if r.watcher != nil {
		r.watcher.cancel()
	}
	r.watcher = watcher
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.watcher == watcher {
			r.watcher = nil
		}
	}()
	go func() {
		var unexpected [1]byte
		_, _ = stream.Read(unexpected[:])
		cancel()
	}()
	write := func(data []byte) bool {
		_ = stream.SetWriteDeadline(time.Now().Add(4 * time.Second))
		n, err := stream.Write(data)
		return err == nil && n == len(data)
	}
	if !write([]byte(pairReady)) {
		return
	}
	tick := time.NewTicker(announceVisitsEvery)
	defer tick.Stop()
	for {
		r.mu.Lock()
		ids := make([]visitID, 0, len(r.active))
		for id := range r.active {
			ids = append(ids, id)
		}
		r.mu.Unlock()
		for _, id := range ids {
			if ctx.Err() != nil || !write(id[:]) {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-watcher.wake:
		case <-tick.C:
		}
	}
}
