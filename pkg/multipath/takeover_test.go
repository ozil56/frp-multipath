package multipath

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"testing"
	"time"
)

// Keep the authenticated old connections open and back up the TCP sender.
// This intentionally does not rely on a FIN/RST from the dead application
// reaching the relay, which was the failure mode observed in the pilot.
func TestTCPAuthenticatedTakeover(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newFixture(t)
	relay, file, _ := f.relay("takeover.frp.test")
	conf, tc, err := relayConfig(file)
	requireOK(t, err)
	l, err := startTCPRelay(ctx, "127.0.0.1:0", tc, conf.partners, conf.credentials)
	requireOK(t, err)
	defer l.Close()
	identity := func(name string) *tls.Config {
		cert, key := f.leaf(name, x509.ExtKeyUsageClientAuth)
		cfg, err := loadTLS(f.caFile, cert, key)
		requireOK(t, err)
		cfg.ServerName = relay.ServerName
		cfg.NextProtos = []string{tcpALPN}
		return cfg
	}
	home, wx := identity(homeIdentity), identity(backendIdentity)
	login := func(cfg *tls.Config) *tls.Conn {
		c, err := tls.Dial("tcp", l.Addr().String(), cfg)
		requireOK(t, err)
		t.Cleanup(func() { c.NetConn().Close() })
		c.SetDeadline(time.Now().Add(1800 * time.Millisecond))
		_, err = io.WriteString(c, pathHello)
		requireOK(t, err)
		return c
	}
	paired := func(a, b *tls.Conn) {
		t.Helper()
		requireOK(t, expectMarker(a, pairReady))
		requireOK(t, expectMarker(b, pairReady))
	}
	exchange := func(a, b *tls.Conn) {
		t.Helper()
		for _, s := range [][2]*tls.Conn{{a, b}, {b, a}} {
			want := bytes.Repeat([]byte("same role, new socket"), 50)
			_, err := s[0].Write(want)
			requireOK(t, err)
			got := make([]byte, len(want))
			_, err = io.ReadFull(s[1], got)
			requireOK(t, err)
			if !bytes.Equal(want, got) {
				t.Fatal("stale bridge forwarded data into the replacement")
			}
		}
	}
	oldHome, oldWX := login(home), login(wx)
	paired(oldHome, oldWX)
	exchange(oldHome, oldWX)
	// Completed TCP/TLS but invalid role must not evict an established pair.
	bad, err := tls.Dial("tcp", l.Addr().String(), identity("unauthorized.frp.test"))
	if err == nil {
		bad.SetDeadline(time.Now().Add(time.Second))
		_, _ = bad.Write([]byte(pathHello))
		if expectMarker(bad, pairReady) == nil {
			t.Fatal("unexpected unauthorized ready")
		}
		bad.NetConn().Close()
	}
	exchange(oldHome, oldWX)
	oldWX.NetConn().(*net.TCPConn).SetReadBuffer(4096)
	oldHome.SetWriteDeadline(time.Time{})
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		block := make([]byte, 65536)
		for {
			if _, err := oldHome.Write(block); err != nil {
				return
			}
		}
	}()
	time.Sleep(120 * time.Millisecond)
	select {
	case <-writerDone:
		t.Fatal("old sender already disconnected")
	default:
	}
	newHome := login(home)
	// Only the home side restarted. Its authenticated replacement must fence
	// both old halves. The still-running wx side can now observe loss and redial.
	select {
	case <-writerDone:
	case <-time.After(1600 * time.Millisecond):
		t.Fatal("authenticated replacement stayed fenced behind old pair")
	}
	newWX := login(wx)
	paired(newHome, newWX)
	exchange(newHome, newWX)
	// Replace from the other direction too, with the previous pair still open.
	wx3 := login(wx)
	home3 := login(home)
	paired(home3, wx3)
	exchange(home3, wx3)
	type attempt struct {
		role int
		conn *tls.Conn
		err  error
	}
	gate := make(chan struct{})
	out := make(chan attempt, 2)
	for idx, cfg := range []*tls.Config{home, wx} {
		go func() {
			<-gate
			c, err := tls.Dial("tcp", l.Addr().String(), cfg)
			if err == nil {
				c.SetDeadline(time.Now().Add(1800 * time.Millisecond))
				_, err = io.WriteString(c, pathHello)
			}
			out <- attempt{idx, c, err}
		}()
	}
	close(gate)
	var replacements [2]*tls.Conn
	for range replacements {
		result := <-out
		if result.conn != nil {
			t.Cleanup(func() { result.conn.NetConn().Close() })
		}
		requireOK(t, result.err)
		replacements[result.role] = result.conn
	}
	paired(replacements[0], replacements[1])
	exchange(replacements[0], replacements[1])
}
