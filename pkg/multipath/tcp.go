package multipath

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"
)

const tcpALPN = "frp-rdp-multipath-tcp/1"
const tcpDatagramBit uint32 = 1 << 31

// TCP is deliberately a second authenticated connection, never a request to
// change the transport carrying a live QUIC session.
var tcpKeepalive = net.KeepAliveConfig{Enable: true, Idle: 12 * time.Second, Interval: 3 * time.Second, Count: 3}

type tcpPeer struct {
	identity  relayPathKey
	conn      *tls.Conn
	done      chan struct{}
	closeOnce sync.Once
	partner   *tcpPeer // protected by tcpRegistry.mu
	pairTimer *time.Timer
}

func (p *tcpPeer) close() {
	p.closeOnce.Do(func() {
		// Close the underlying socket immediately instead of waiting for a TLS
		// close_notify write on a stalled partner.
		p.conn.NetConn().Close()
		close(p.done)
	})
}

func (p *tcpPeer) abort() {
	if tcp, ok := p.conn.NetConn().(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
	p.close()
}

type tcpRegistry struct {
	mu    sync.Mutex
	roles map[relayPathKey]*tcpPeer
}

func makeRelaySnapshot(base *tls.Config, partners, credentials map[string]string) *relaySnapshot {
	tc := base.Clone()
	tc.NextProtos = nil
	for _, protocol := range base.NextProtos {
		switch protocol {
		case concurrentALPN:
			tc.NextProtos = append(tc.NextProtos, concurrentTCPALPN)
		case visitALPN:
			tc.NextProtos = append(tc.NextProtos, visitTCPALPN)
		case keyALPN:
			tc.NextProtos = append(tc.NextProtos, keyTCPALPN)
		default:
			tc.NextProtos = append(tc.NextProtos, tcpALPN)
		}
	}
	return &relaySnapshot{quicTLS: base, tcpTLS: tc, partners: partners, credentials: credentials}
}

func startTCPRelay(ctx context.Context, addr string, base *tls.Config, partners, credentials map[string]string) (net.Listener, error) {
	snapshot := makeRelaySnapshot(base, partners, credentials)
	snapshot.retainLeases(&relaySnapshot{})
	return startTCPRelayWithState(ctx, addr, func() *relaySnapshot { return snapshot }, false)
}

func startTCPRelayWithState(ctx context.Context, addr string, current func() *relaySnapshot, managed bool) (net.Listener, error) {
	lc := net.ListenConfig{KeepAliveConfig: tcpKeepalive}
	l, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	reg := &tcpRegistry{roles: make(map[relayPathKey]*tcpPeer)}
	go func() {
		stop := context.AfterFunc(ctx, func() { l.Close() })
		defer stop()
		// Leave admission capacity for replacements while all configured roles are connected.
		capacity := 64 + len(current().partners)
		if managed {
			capacity += 2 * maxManagedTargets
		}
		limit := make(chan struct{}, capacity)
		for {
			raw, err := l.Accept()
			if err != nil {
				return
			}
			if err := setTCPUserTimeout(raw, 20*time.Second); err != nil {
				raw.Close()
				continue
			}
			select {
			case limit <- struct{}{}:
				go func() {
					defer func() { <-limit }()
					snapshot := current()
					reg.serve(ctx, tls.Server(raw, snapshot.tcpTLS), snapshot)
				}()
			default:
				raw.Close()
			}
		}
	}()
	return l, nil
}

func (r *tcpRegistry) serve(ctx context.Context, c *tls.Conn, snapshot *relaySnapshot) {
	me := &tcpPeer{conn: c, done: make(chan struct{})}
	defer me.close()
	stop := context.AfterFunc(ctx, me.close)
	defer stop()
	c.SetDeadline(time.Now().Add(7 * time.Second))
	if c.HandshakeContext(ctx) != nil {
		return
	}
	state := c.ConnectionState()
	if state.NegotiatedProtocol != tcpALPN && state.NegotiatedProtocol != keyTCPALPN && !visitProtocol(state.NegotiatedProtocol) {
		return
	}
	slot, visit, err := authenticatePath(c, state, snapshot.credentials)
	if err != nil || snapshot.partners[slot] == "" {
		return
	}
	c.SetDeadline(time.Time{})
	role := snapshot.role(slot)
	defer role.onRevoke(me.abort)()
	visitCtx, releaseVisit, admitted := context.Background(), func() {}, true
	var pairingVisit visitID
	if concurrentProtocol(state.NegotiatedProtocol) {
		visitors := &role.lease.tcpVisitors
		if visit == (visitID{}) {
			visitors.watch(ctx, c)
			return
		}
		pairingVisit = visit
		releaseVisit, admitted = visitors.admit(visit, role.publisher())
	} else {
		visitCtx, releaseVisit, admitted = role.admitVisit(visit)
	}
	if !admitted {
		if pairingVisit == (visitID{}) {
			c.SetWriteDeadline(time.Now().Add(time.Second))
			_, _ = io.WriteString(c, supersededMarker)
		}
		return
	}
	defer releaseVisit()
	stopVisit := context.AfterFunc(visitCtx, me.abort)
	defer stopVisit()
	me.identity = relayPathKey{role, pairingVisit}
	opposite := relayPathKey{snapshot.role(snapshot.partners[slot]), pairingVisit}
	var obsolete, formerPartner *tcpPeer
	r.mu.Lock()
	if role.revoked() || visitCtx.Err() != nil {
		r.mu.Unlock()
		return
	}
	if obsolete = r.roles[me.identity]; obsolete != nil {
		// Authentication has completed. A new socket for this fixed role
		// replaces the old generation without waiting for kernel retransmits.
		// Detach the old partner too: a byte stream cannot be spliced halfway
		// through an application frame. The opposite endpoint re-pairs cleanly.
		formerPartner = obsolete.partner
		if formerPartner != nil && r.roles[opposite] == formerPartner {
			delete(r.roles, opposite)
		}
	}
	r.roles[me.identity] = me
	other := r.roles[opposite]
	if other != nil {
		me.partner, other.partner = other, me
		if other.pairTimer != nil {
			other.pairTimer.Stop()
		}
	} else if pairingVisit != (visitID{}) {
		me.pairTimer = time.AfterFunc(20*time.Second, me.abort)
		defer me.pairTimer.Stop()
	}
	r.mu.Unlock()
	if obsolete != nil {
		obsolete.abort()
	}
	if formerPartner != nil {
		formerPartner.abort()
	}
	if other != nil {
		go r.bridge(me, other)
	}
	<-me.done
	r.mu.Lock()
	if r.roles[me.identity] == me {
		delete(r.roles, me.identity)
	}
	r.mu.Unlock()
}

func (r *tcpRegistry) bridge(a, b *tcpPeer) {
	defer func() {
		r.mu.Lock()
		if r.roles[a.identity] == a {
			delete(r.roles, a.identity)
		}
		if r.roles[b.identity] == b {
			delete(r.roles, b.identity)
		}
		r.mu.Unlock()
		a.abort()
		b.abort()
	}()
	for _, p := range []*tcpPeer{a, b} {
		p.conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
		if _, err := io.WriteString(p.conn, pairReady); err != nil {
			return
		}
		p.conn.SetWriteDeadline(time.Time{})
	}
	done := make(chan struct{}, 2)
	for _, s := range [][2]*tls.Conn{{a.conn, b.conn}, {b.conn, a.conn}} {
		go func() { io.Copy(progressWriter{s[1], 15 * time.Second}, s[0]); done <- struct{}{} }()
	}
	select {
	case <-done:
	case <-a.done:
	case <-b.done:
	}
}

// A slow TLS write may block this one TCP branch, never admission of a
// replacement or progress on the independent QUIC connection.
type progressWriter struct {
	conn    net.Conn
	timeout time.Duration
}

func (w progressWriter) Write(data []byte) (int, error) {
	if err := w.conn.SetWriteDeadline(time.Now().Add(w.timeout)); err != nil {
		return 0, err
	}
	return w.conn.Write(data)
}

func (p *clientPath) joinTCP(ctx context.Context, visit visitID, supersede func(), receive func([]byte, bool)) bool {
	fail := func(stage string, err error) bool {
		p.lastDialError.Store(&pathEvent{time.Now().UTC(), stage + ": " + err.Error()})
		return false
	}
	dial := net.Dialer{Timeout: 6 * time.Second, KeepAliveConfig: tcpKeepalive}
	raw, err := dial.DialContext(ctx, "tcp", p.relay.TCPAddress)
	if err != nil {
		return fail("TCP dial", err)
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	c := tls.Client(raw, p.tlsConfig)
	c.SetDeadline(time.Now().Add(7 * time.Second))
	if err = c.HandshakeContext(ctx); err != nil {
		return fail("TCP TLS", err)
	}
	protocol := c.ConnectionState().NegotiatedProtocol
	if !slices.Contains(p.tlsConfig.NextProtos, protocol) {
		return fail("TCP TLS", errors.New("unexpected ALPN"))
	}
	if err = sendPathHello(c, c.ConnectionState(), p.credential, visit); err != nil {
		return fail("hello", err)
	}
	// A publisher waits for an on-demand visitor. Socket keepalive still
	// detects transport loss without cycling a healthy standby connection.
	if p.backend {
		c.SetDeadline(time.Time{})
	} else {
		c.SetDeadline(time.Now().Add(25 * time.Second))
	}
	remote := raw.RemoteAddr().String()
	p.remoteEndpoint.Store(&remote)
	defer p.remoteEndpoint.Store(nil)
	p.waiting.Store(true)
	err = expectPair(c)
	p.waiting.Store(false)
	if err != nil {
		if visitProtocol(protocol) && errors.Is(err, errVisitSuperseded) {
			supersede()
		}
		return fail("pair", err)
	}
	c.SetDeadline(time.Time{})
	q := &pathQueues{reliable: make(chan []byte, 128), datagrams: make(chan pendingDatagram, 128)}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	p.sessions.Add(1)
	p.lastReady.Store(&pathEvent{At: time.Now().UTC()})
	p.active.Store(q)
	ended := make(chan error, 2)
	go func() { ended <- p.writeTCP(runCtx, c, q) }()
	go func() { ended <- p.readTCP(c, receive) }()
	err = <-ended
	p.active.Store(nil)
	p.lastDisconnect.Store(&pathEvent{time.Now().UTC(), err.Error()})
	cancel()
	raw.Close()
	<-ended
	return true
}

func (p *clientPath) writeTCP(ctx context.Context, w io.Writer, q *pathQueues) error {
	var frame []byte
	for {
		var data []byte
		var dg bool
		select {
		case <-ctx.Done():
			return ctx.Err()
		case data = <-q.reliable:
		case pkt := <-q.datagrams:
			if time.Since(pkt.enqueued) > 200*time.Millisecond {
				p.drops.Add(1)
				continue
			}
			data, dg = pkt.data, true
		}
		size := 4 + len(data)
		if cap(frame) < size {
			frame = make([]byte, size)
		} else {
			frame = frame[:size]
		}
		length := uint32(len(data))
		if dg {
			length |= tcpDatagramBit
		}
		binary.BigEndian.PutUint32(frame, length)
		copy(frame[4:], data)
		n, err := w.Write(frame)
		if err != nil {
			return fmt.Errorf("TCP write: %w", err)
		}
		if n != len(frame) {
			return io.ErrShortWrite
		}
		if dg {
			p.dgramTx.Add(1)
		} else {
			p.streamTx.Add(1)
		}
	}
}

func (p *clientPath) readTCP(r io.Reader, receive func([]byte, bool)) error {
	var header [4]byte
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return fmt.Errorf("TCP read: %w", err)
		}
		flags := binary.BigEndian.Uint32(header[:])
		dg := flags&tcpDatagramBit != 0
		n := flags &^ tcpDatagramBit
		if n == 0 || n > maxReliable || (dg && n > maxDatagram) {
			return errors.New("invalid TCP frame size")
		}
		frame := make([]byte, n)
		if _, err := io.ReadFull(r, frame); err != nil {
			return fmt.Errorf("TCP payload: %w", err)
		}
		if dg {
			p.dgramRx.Add(1)
			p.lastDatagramRx.Store(time.Now().UnixMilli())
		} else {
			p.streamRx.Add(1)
			p.lastReliableRx.Store(time.Now().UnixMilli())
		}
		receive(frame, dg)
	}
}
