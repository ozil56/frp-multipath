package multipath

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

// Exercise actual QUIC stream flow control, withhold the receive window on one
// connection, and keep that same connection's datagram lane active throughout.
func TestStreamStallKeepsDatagramLaneAndSibling(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	f := newFixture(t)
	release := make(chan struct{})
	startRelay := func(name string, slow bool) Relay {
		r, _, cfg := f.relay(name)
		tc, err := loadTLS(cfg.CAFile, cfg.CertFile, cfg.KeyFile)
		requireOK(t, err)
		tc.ClientAuth = tls.RequireAndVerifyClientCert
		qc := quicConfig()
		qc.InitialStreamReceiveWindow = 8192
		qc.MaxStreamReceiveWindow = 8192
		l, err := quic.ListenAddr(r.Address, tc, qc)
		requireOK(t, err)
		t.Cleanup(func() { l.Close() })
		go func() {
			c, err := l.Accept(ctx)
			if err != nil {
				return
			}
			defer c.CloseWithError(0, "test complete")
			after := context.AfterFunc(ctx, func() { c.CloseWithError(0, "test complete") })
			defer after()
			stream, err := c.AcceptStream(ctx)
			if err != nil || expectMarker(stream, pathHello) != nil {
				return
			}
			if _, err = io.WriteString(stream, pairReady); err != nil {
				return
			}
			go func() {
				for {
					b, err := c.ReceiveDatagram(ctx)
					if err != nil {
						return
					}
					if c.SendDatagram(b) != nil {
						return
					}
				}
			}()
			if slow {
				select {
				case <-release:
				case <-ctx.Done():
					return
				}
			}
			_, _ = io.Copy(stream, stream)
		}()
		return r
	}
	relays := []Relay{startRelay("slow.frp.test", true), startRelay("fast.frp.test", false)}
	cert, key := f.leaf(homeIdentity, x509.ExtKeyUsageClientAuth)
	reliable, datagrams := make(chan []byte, 128), make(chan []byte, 16)
	client, err := NewClient(ClientConfig{Relays: relays, CAFile: f.caFile, CertFile: cert, KeyFile: key}, func(data []byte, d bool) {
		if d {
			datagrams <- data
		} else {
			reliable <- data
		}
	})
	requireOK(t, err)
	client.Start(ctx)
	until(t, func() bool { return len(client.Ready()) == 2 })
	var records [][]byte
	for i := 0; i < 16; i++ {
		b := bytes.Repeat([]byte{byte(i + 1)}, 16384)
		binary.BigEndian.PutUint32(b, uint32(i))
		records = append(records, b)
		if client.Broadcast(b, false) != 2 {
			t.Fatal("missing reliable enqueue")
		}
	}
	checkRecords := func() {
		t.Helper()
		for _, want := range records {
			select {
			case b := <-reliable:
				if !bytes.Equal(want, b) {
					t.Fatal("corrupt reliable frame after partial write")
				}
			case <-ctx.Done():
				t.Fatal("stream unavailable")
			}
		}
	}
	checkRecords() // healthy sibling has already delivered everything
	// Use elapsed time so exactly this regression can also run against the
	// previous transport, which does not have a write-stall measurement.
	windowEnd := time.Now().Add(4500 * time.Millisecond)
	until(t, func() bool { return time.Now().After(windowEnd) || !client.Stats()[0].Ready })
	for _, p := range client.Stats() {
		if !p.Ready || p.Reconnects != 0 {
			t.Fatalf("path closed under stream-only backpressure: %+v", p)
		}
	}
	payload := []byte("datagram during stream stall")
	if client.Broadcast(payload, true) != 2 {
		t.Fatal("TCP stall disabled datagrams")
	}
	for i := 0; i < 2; i++ {
		select {
		case b := <-datagrams:
			if !bytes.Equal(b, payload) {
				t.Fatal("corrupt datagram")
			}
		case <-ctx.Done():
			t.Fatal("datagram stalled")
		}
	}
	close(release)
	checkRecords() // original connection resumes at the exact remaining byte
}
