package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFirstUDPAndExpiredFlowReplay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := newEndpoint(ctx, false, ""), newEndpoint(ctx, true, "")
	f := a.newUDP(41, echo)
	f.source = "local-test"
	a.sources[f.source] = f
	payload := bytes.Repeat([]byte("start-RDP"), 7200)
	var original [][]byte
	var proof []byte
	var dropChallenge = true
	var echoes [][]byte
	a.send = func(x []byte, d bool) int {
		msg, _ := decode(x)
		if msg.kind == grantFrame {
			proof = append([]byte(nil), x...)
		} else {
			original = append(original, x)
		}
		b.receive(x, d)
		return 1
	}
	b.send = func(x []byte, d bool) int {
		msg, _ := decode(x)
		if msg.kind == revokeFrame {
			a.receive(x, d)
		} else if msg.kind == challengeFrame {
			if !dropChallenge {
				a.receive(x, d)
			}
		} else if msg.kind == udpFrame {
			echoes = append(echoes, msg.data[2:])
		}
		return 1
	}
	f.broadcast(payload)
	if len(b.udp) != 0 || len(echoes) != 0 {
		t.Fatal("delivered without owner proof")
	}
	// The first request, including all fragments, waits through a lost challenge.
	dropChallenge = false
	b.prune(time.Now().Add(2 * time.Second))
	if !bytes.Equal(bytes.Join(echoes, nil), payload) || b.count[echo].udpLocalOut.Load() != 1 {
		t.Fatal("initial UDP lost or corrupted")
	}
	if len(proof) == 0 {
		t.Fatal("no owner proof captured")
	}
	b.prune(time.Now().Add(121 * time.Second))
	b.prune(time.Now().Add(7 * time.Minute))
	if len(b.retired) != 0 || len(b.udp) != 0 {
		t.Fatal("test requires expired flow and tombstone")
	}
	for _, x := range original {
		b.receive(x, true)
	}
	b.receive(proof, false)
	if len(b.udp) != 0 || b.count[echo].udpLocalOut.Load() != 1 || a.sources[f.source] != nil {
		t.Fatal("stale UDP recreated a retired flow")
	}
}

func TestDelayedChallengeCannotRevokeLiveFlow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := newEndpoint(ctx, false, ""), newEndpoint(ctx, true, "")
	f := a.newUDP(71, echo)
	f.source = "before-delay"
	a.sources[f.source] = f
	var held []byte
	hold := true
	a.send = func(x []byte, d bool) int { b.receive(x, d); return 1 }
	b.send = func(x []byte, d bool) int {
		p, _ := decode(x)
		if p.kind == challengeFrame && hold {
			held = x
			return 1
		}
		if p.kind != udpFrame {
			a.receive(x, d)
		}
		return 1
	}
	f.broadcast([]byte("expired pending request"))
	if len(held) == 0 {
		t.Fatal("no challenge held")
	}
	b.prune(time.Now().Add(121 * time.Second))
	hold = false
	f.broadcast([]byte("current request"))
	if b.count[echo].udpLocalOut.Load() != 1 {
		t.Fatal("failed to establish current grant")
	}
	a.receive(held, true)
	if a.udp[f.id] != f || a.sources[f.source] != f {
		t.Fatal("late challenge revoked live owner")
	}
	f.broadcast([]byte("after delayed control copy"))
	if b.count[echo].udpLocalOut.Load() != 2 || len(b.udp) != 1 {
		t.Fatal("late control interrupted live flow")
	}
}

func TestHalfCloseAndExpiredOpenReplay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var dials atomic.Int64
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			dials.Add(1)
			go func() {
				defer c.Close()
				req, err := io.ReadAll(c)
				if err != nil {
					return
				}
				c.Write(append([]byte("reply-after-fin:"), req...))
				c.(*net.TCPConn).CloseWrite()
			}()
		}
	}()
	a, b := newEndpoint(ctx, false, ""), newEndpoint(ctx, true, l.Addr().String())
	a.ready = func() bool { return true }
	b.ready = a.ready
	var mu sync.Mutex
	var original [][]byte
	a.send = func(x []byte, d bool) int {
		mu.Lock()
		original = append(original, x)
		mu.Unlock()
		b.receive(x, d)
		return 1
	}
	b.send = func(x []byte, d bool) int { a.receive(x, d); return 1 }
	ingress, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ingress.Close()
	user, err := net.Dial("tcp4", ingress.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer user.Close()
	local, err := ingress.Accept()
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	flow := a.newStream(99, rdp)
	a.mu.Unlock()
	go flow.run(local)
	user.SetDeadline(time.Now().Add(6 * time.Second))
	req := bytes.Repeat([]byte("before-fin"), 8192)
	if _, err = user.Write(req); err != nil {
		t.Fatal(err)
	}
	if err = user.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(user)
	if err != nil || !bytes.Equal(got, append([]byte("reply-after-fin:"), req...)) {
		t.Fatal("TCP half-close truncated return data", err)
	}
	end := time.Now().Add(3 * time.Second)
	for {
		b.mu.Lock()
		empty := len(b.tcp) == 0 && len(b.retired) == 1
		b.mu.Unlock()
		if empty {
			break
		}
		if time.Now().After(end) {
			t.Fatal("TCP flow failed to retire")
		}
		time.Sleep(time.Millisecond)
	}
	b.prune(time.Now().Add(5 * time.Minute))
	mu.Lock()
	late := append([][]byte(nil), original...)
	mu.Unlock()
	for _, x := range late {
		b.receive(x, false)
	}
	time.Sleep(50 * time.Millisecond)
	if dials.Load() != 1 {
		t.Fatal("delayed OPEN or old grant redialled backend")
	}
}
