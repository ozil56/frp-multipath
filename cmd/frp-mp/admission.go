package main

import (
	"encoding/binary"
	"net"
	"time"
)

// A flow ID may outlive all bounded deduplication caches while in a stalled
// reliable underlay. Opening a backend socket requires proof from the ingress
// flow's current owner. Each ingress flow grants exactly one backend nonce.
type admission struct {
	kind, service byte
	id, nonce     uint64
	created, last time.Time
	frames        []packet
	bytes         int
	flushing      bool
}

func (e *endpoint) control(kind byte, a *admission) {
	frame := encode(kind, a.service, a.id, a.nonce, []byte{a.kind})
	e.send(frame, false)
	e.send(frame, true)
}

// The initial UDP request (including fragments) is held while the challenge
// crosses the link. No cached or queued application payload can authorize itself.
func (e *endpoint) needsGrant(p packet) bool {
	e.mu.Lock()
	a := e.pending[p.id]
	if a == nil {
		if e.tcp[p.id] != nil || e.udp[p.id] != nil {
			e.mu.Unlock()
			return false
		}
		if old, closed := e.retired[p.id]; closed {
			if p.kind == udpFrame && old.udpOwner != 0 && time.Since(old.revokeAt) > time.Second {
				old.revokeAt = time.Now()
				e.retired[p.id] = old
				e.mu.Unlock()
				e.control(revokeFrame, &admission{kind: udpFrame, service: old.service, id: p.id, nonce: old.udpOwner})
				return true
			}
			e.mu.Unlock()
			return false
		}
		if len(e.pending) >= maxTCP+maxUDP || len(e.retired) >= maxTombs {
			e.mu.Unlock()
			return true
		}
		a = &admission{kind: p.kind, service: p.service, id: p.id, nonce: randomID(), created: time.Now()}
		e.pending[p.id] = a
	}
	if a.kind != p.kind || a.service != p.service {
		e.mu.Unlock()
		return true
	}
	same := false
	for _, old := range a.frames {
		if old.seq == p.seq && (p.kind == openFrame || old.data[0] == p.data[0]) {
			same = true
			break
		}
	}
	if same {
		if p.kind == udpFrame {
			e.count[p.service].udpDuplicateFragments.Add(1)
		}
	} else if len(a.frames) < 256 && a.bytes+len(p.data) <= 128*1024 {
		a.frames = append(a.frames, p)
		a.bytes += len(p.data)
	}
	now := time.Now()
	send := !a.flushing && now.Sub(a.last) > 250*time.Millisecond
	if send {
		a.last = now
	}
	e.mu.Unlock()
	if send {
		e.control(challengeFrame, a)
	}
	return true
}

func (e *endpoint) admissionControl(p packet) {
	if p.seq == 0 || (len(p.data) != 1 && !(p.kind == declineFrame && len(p.data) == 9)) || (p.data[0] != openFrame && p.data[0] != udpFrame) {
		return
	}
	if p.kind == revokeFrame && !e.backend && p.data[0] == udpFrame {
		e.mu.Lock()
		if f := e.udp[p.id]; f != nil && f.service == p.service && f.granted == p.seq {
			if e.sources[f.source] == f {
				delete(e.sources, f.source)
			}
			delete(e.udp, p.id)
			e.retired[p.id] = retired{at: time.Now(), service: p.service}
		}
		e.mu.Unlock()
		return
	}
	if p.kind == challengeFrame && !e.backend {
		e.mu.Lock()
		var granted *uint64
		if p.data[0] == openFrame {
			if f := e.tcp[p.id]; f != nil && f.service == p.service {
				granted = &f.granted
			}
		} else if f := e.udp[p.id]; f != nil && f.service == p.service {
			granted = &f.granted
		}
		ok := granted != nil && (*granted == 0 || *granted == p.seq)
		if ok {
			*granted = p.seq
		}
		var owner uint64
		if !ok && p.data[0] == udpFrame && granted != nil {
			owner = *granted
		}
		e.mu.Unlock()
		// An out-of-order challenge alone cannot revoke a healthy mapping.
		// Ask the backend to verify that its challenge is still outstanding.
		if owner != 0 {
			data := make([]byte, 9)
			data[0] = udpFrame
			binary.BigEndian.PutUint64(data[1:], owner)
			frame := encode(declineFrame, p.service, p.id, p.seq, data)
			e.send(frame, false)
			e.send(frame, true)
			return
		}
		response := byte(declineFrame)
		if ok {
			response = grantFrame
		}
		e.control(response, &admission{kind: p.data[0], service: p.service, id: p.id, nonce: p.seq})
		return
	}
	if (p.kind != grantFrame && p.kind != declineFrame) || !e.backend {
		return
	}
	e.mu.Lock()
	a := e.pending[p.id]
	if a == nil || a.flushing || a.nonce != p.seq || a.kind != p.data[0] || a.service != p.service {
		e.mu.Unlock()
		return
	}
	if p.kind == declineFrame {
		delete(e.pending, p.id)
		var owner uint64
		if a.kind == udpFrame && len(p.data) == 9 {
			owner = binary.BigEndian.Uint64(p.data[1:])
		}
		if len(e.retired) < maxTombs {
			e.retired[p.id] = retired{at: time.Now(), service: p.service, udpOwner: owner, revokeAt: time.Now()}
		}
		e.mu.Unlock()
		if owner != 0 {
			e.control(revokeFrame, &admission{kind: udpFrame, service: p.service, id: p.id, nonce: owner})
		}
		return
	}
	if a.kind == openFrame {
		if len(e.tcp) >= maxTCP {
			delete(e.pending, p.id)
			e.mu.Unlock()
			return
		}
		f := e.newStream(p.id, p.service)
		go f.run(nil)
	} else {
		if len(e.udp) >= maxUDP {
			delete(e.pending, p.id)
			e.mu.Unlock()
			return
		}
		var socket *net.UDPConn
		if p.service == rdp {
			target, err := net.ResolveUDPAddr("udp", e.local)
			if err != nil {
				delete(e.pending, p.id)
				e.mu.Unlock()
				return
			}
			socket, err = net.DialUDP("udp", nil, target)
			if err != nil {
				delete(e.pending, p.id)
				e.mu.Unlock()
				return
			}
		}
		f := e.newUDP(p.id, p.service)
		f.granted = a.nonce
		f.socket = socket
		if socket != nil {
			go f.readBackend()
		}
	}
	a.flushing = true
	for len(a.frames) > 0 {
		batch := a.frames
		a.frames = nil
		a.bytes = 0
		e.mu.Unlock()
		for _, frame := range batch {
			e.dispatch(frame, frame.kind == udpFrame)
		}
		e.mu.Lock()
	}
	delete(e.pending, p.id)
	e.mu.Unlock()
}
