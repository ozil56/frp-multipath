package main

import (
	"bytes"
	"time"
)

const (
	reconnectGrace       = 30 * time.Second
	startupDatagramAge   = 3 * time.Second
	startupDatagramLimit = 32
	startupDatagramBytes = 256 << 10
)

type queuedDatagram struct {
	flow     *udpFlow
	payload  []byte
	enqueued time.Time
}

type endpointDemand struct {
	set      func(bool)
	rearm    func() bool
	taken    func() bool
	active   bool
	until    time.Time
	packets  []queuedDatagram
	bytes    int
	flushing bool
}

func (e *endpoint) admitLocalVisit() {
	if e.demand.rearm != nil && e.demand.rearm() {
		e.closeSupersededStreams()
	}
}

func (e *endpoint) onSuperseded() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.demand.taken != nil && e.demand.taken() {
		e.closeSupersededStreams()
	}
}

func (e *endpoint) closeSupersededStreams() {
	for _, f := range e.tcp {
		select {
		case <-f.superseded:
		default:
			close(f.superseded)
		}
	}
	e.demand.packets = nil
	e.demand.bytes = 0
}

// TCP lifetime is tracked independently of traffic. UDP activity and the
// closing of the last TCP stream both extend the same reconnect deadline.
// Callers hold the endpoint lock when updating this state.
func (e *endpoint) touchDemand(now time.Time) {
	if e.demand.set == nil {
		return
	}
	e.demand.until = now.Add(reconnectGrace)
	e.updateDemand(now)
}

func (e *endpoint) updateDemand(now time.Time) {
	if e.demand.set == nil {
		return
	}
	active := len(e.tcp) > 0 || now.Before(e.demand.until)
	if active != e.demand.active {
		e.demand.active = active
		e.demand.set(active)
	}
}

func (e *endpoint) phase() string {
	if e.demand.set == nil {
		return "publisher"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.demand.taken != nil && e.demand.taken() {
		return "superseded"
	}
	if !e.demand.active {
		return "idle"
	}
	if len(e.tcp) > 0 {
		return "active"
	}
	return "grace"
}

// Preserve the first UDP datagrams while the first relay path opens. This
// queue exists only during connection setup and is bounded in time and size.
func (e *endpoint) queueDatagram(flow *udpFlow, payload []byte, now time.Time) {
	d := &e.demand
	if len(d.packets) >= startupDatagramLimit || d.bytes+len(payload) > startupDatagramBytes {
		e.count[flow.service].udpDrops.Add(1)
		return
	}
	d.packets = append(d.packets, queuedDatagram{flow, bytes.Clone(payload), now})
	d.bytes += len(payload)
	if !d.flushing {
		d.flushing = true
		go e.flushDatagrams()
	}
}

func (e *endpoint) flushDatagrams() {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case now := <-ticker.C:
			e.mu.Lock()
			d := &e.demand
			for len(d.packets) > 0 && now.Sub(d.packets[0].enqueued) >= startupDatagramAge {
				packet := d.packets[0]
				e.count[packet.flow.service].udpDrops.Add(1)
				d.bytes -= len(packet.payload)
				d.packets[0] = queuedDatagram{}
				d.packets = d.packets[1:]
			}
			if len(d.packets) > 0 && !e.ready() {
				e.mu.Unlock()
				continue
			}
			ready := d.packets
			d.packets = nil
			d.bytes = 0
			d.flushing = false
			e.mu.Unlock()
			for _, packet := range ready {
				packet.flow.broadcast(packet.payload)
			}
			return
		}
	}
}
