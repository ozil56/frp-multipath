package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestSustainedUDPWithRelayRejoin(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	home := newEndpoint(ctx, false, "")
	wx := newEndpoint(ctx, true, "")
	var mask atomic.Int32
	link := func(next *endpoint) func([]byte, bool) int {
		return func(frame []byte, d bool) int {
			m := mask.Load()
			if m&1 != 0 {
				next.receive(frame, d)
			}
			if m&2 != 0 {
				next.receive(frame, d)
			}
			return int(m)
		}
	}
	home.send = link(wx)
	wx.send = link(home)
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	ingress, err := net.ListenUDP("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ingress.Close()
	user, err := net.ListenUDP("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer user.Close()
	go home.readIngressUDP(ingress, echo)
	user.SetDeadline(time.Now().Add(10 * time.Second))
	dst := ingress.LocalAddr().(*net.UDPAddr)
	payload := make([]byte, 4096)
	received := make([]byte, 8192)
	count := 0
	for _, m := range []int32{3, 1, 3, 2, 3} {
		mask.Store(m)
		for i := 0; i < 200; i++ {
			count++
			binary.BigEndian.PutUint32(payload, uint32(count))
			if _, err = user.WriteToUDP(payload, dst); err != nil {
				t.Fatal(err)
			}
			n, err := user.Read(received)
			if err != nil || !bytes.Equal(payload, received[:n]) {
				t.Fatalf("packet %d mask %d: %v", count, m, err)
			}
		}
	}
	if wx.count[echo].udpLocalOut.Load() != 1000 || home.count[echo].udpLocalOut.Load() != 1000 {
		t.Fatal("unexpected number of delivered datagrams")
	}
}

func TestFreshFragmentedUDPUnderSustainedLoss(t *testing.T) {
	ep := newEndpoint(context.Background(), true, "")
	f := ep.newUDP(1, rdp)
	fragmentFor := func(seq uint64, index int) packet {
		size := fragment + 2
		if index == 1 {
			size = 12
		}
		data := make([]byte, size)
		data[0], data[1] = byte(index), 2
		return packet{kind: udpFrame, id: 1, seq: seq, data: data}
	}
	delivered := 0
	for i := uint64(1); i <= 10000; i++ {
		if _, ok := f.reassemble(fragmentFor(i, 0), 0, 2); ok {
			t.Fatal("partial UDP delivered")
		}
		if i%5 != 0 {
			continue
		}
		data, ok := f.reassemble(fragmentFor(i, 1), 1, 2)
		if !ok || len(data) != fragment+10 {
			t.Fatalf("fresh UDP stalled behind incomplete packets at %d", i)
		}
		if _, ok = f.reassemble(fragmentFor(i, 1), 1, 2); ok {
			t.Fatal("duplicate UDP delivered")
		}
		delivered++
	}
	if len(f.partial) > 24 || delivered != 2000 || ep.count[rdp].udpDrops.Load() == 0 {
		t.Fatal("incorrect bounded datagram recovery")
	}
}

func TestSustainedProbeDuplexWithRelayRejoin(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newEndpoint(ctx, false, "")
	b := newEndpoint(ctx, true, "")
	var mask atomic.Int32
	mask.Store(3)
	link := func(dst *endpoint) func([]byte, bool) int {
		return func(frame []byte, d bool) int {
			alive := mask.Load()
			if alive&1 != 0 {
				dst.receive(frame, d)
			}
			if alive&2 != 0 {
				dst.receive(frame, d)
			}
			return int(alive)
		}
	}
	a.ready = func() bool { return mask.Load() != 0 }
	b.ready = a.ready
	a.send = link(b)
	b.send = link(a)
	user, local := net.Pipe()
	defer user.Close()
	a.mu.Lock()
	f := a.newStream(100, echo)
	a.mu.Unlock()
	go f.run(local)
	user.SetDeadline(time.Now().Add(35 * time.Second))
	payload := make([]byte, 2*1024*1024)
	for i := range payload {
		payload[i] = byte((i*87 + int(i/16384)*17) % 251)
	}
	for _, m := range []int32{3, 2, 3, 1, 3, 2, 3, 1} {
		mask.Store(m)
		out := make(chan error, 1)
		go func() { _, err := user.Write(payload); out <- err }()
		buf := make([]byte, len(payload))
		if n, err := io.ReadFull(user, buf); err != nil {
			t.Fatalf("mask %d: %d/%d bytes, %v", m, n, len(payload), err)
		}
		if err := <-out; err != nil || !bytes.Equal(payload, buf) {
			t.Fatalf("mask %d corrupt send/read: %v", m, err)
		}
	}
	if n := b.count[echo].tcpOpened.Load(); n != 1 {
		t.Errorf("%d backend sockets", n)
	}
}
