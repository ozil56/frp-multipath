package multipath

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

type publishedVisits struct {
	mu     sync.Mutex
	active map[visitID]*publishedVisit
}

type publishedVisit struct {
	paths  *Client
	cancel context.CancelFunc
	seen   time.Time
}

// StartPublisher keeps the legacy paths available and listens for independent
// access sessions. Each session gets a separate set of forwarding paths and an
// application callback scoped to those paths.
func (c *Client) StartPublisher(ctx context.Context, accept func(context.Context, *Client) func([]byte, bool, string)) {
	c.Start(ctx)
	if c.publisher == nil {
		return
	}
	visits := c.publisher
	announce := func(id visitID) {
		visits.mu.Lock()
		defer visits.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if current := visits.active[id]; current != nil {
			current.seen = time.Now()
			return
		}
		if len(visits.active) >= maxVisitorsPerTarget {
			return
		}
		childCtx, cancel := context.WithCancel(ctx)
		child := &Client{visit: id}
		for _, path := range c.paths {
			child.paths = append(child.paths, path.concurrentPath())
		}
		child.receive = accept(childCtx, child)
		visits.active[id] = &publishedVisit{paths: child, cancel: cancel, seen: time.Now()}
		child.Start(childCtx)
	}
	for _, path := range c.paths {
		go path.concurrentPath().watchVisits(ctx, announce)
	}
	go visits.expire(ctx)
}

func (v *publishedVisits) expire(ctx context.Context) {
	tick := time.NewTicker(announceVisitsEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			v.mu.Lock()
			for id, visit := range v.active {
				if now.Sub(visit.seen) >= 4*announceVisitsEvery {
					visit.cancel()
					delete(v.active, id)
				}
			}
			v.mu.Unlock()
		}
	}
}

func (p *clientPath) concurrentPath() *clientPath {
	tc := p.tlsConfig.Clone()
	tc.NextProtos = []string{concurrentALPN}
	if p.protocol == "tcp" {
		tc.NextProtos = []string{concurrentTCPALPN}
	}
	return &clientPath{relay: p.relay, tlsConfig: tc, credential: p.credential, name: p.name, protocol: p.protocol, backend: true}
}

func (p *clientPath) watchVisits(ctx context.Context, announce func(visitID)) {
	for ctx.Err() == nil {
		if p.protocol == "tcp" {
			p.watchTCP(ctx, announce)
		} else {
			p.watchQUIC(ctx, announce)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (p *clientPath) watchTCP(ctx context.Context, announce func(visitID)) {
	dial := net.Dialer{Timeout: 6 * time.Second, KeepAliveConfig: tcpKeepalive}
	raw, err := dial.DialContext(ctx, "tcp", p.relay.TCPAddress)
	if err != nil {
		return
	}
	defer raw.Close()
	defer context.AfterFunc(ctx, func() { raw.Close() })()
	conn := tls.Client(raw, p.tlsConfig)
	conn.SetDeadline(time.Now().Add(7 * time.Second))
	if conn.HandshakeContext(ctx) != nil || conn.ConnectionState().NegotiatedProtocol != concurrentTCPALPN {
		return
	}
	if sendPathHello(conn, conn.ConnectionState(), p.credential, visitID{}) == nil && expectMarker(conn, pairReady) == nil {
		conn.SetDeadline(time.Time{})
		readVisits(conn, announce)
	}
}

func (p *clientPath) watchQUIC(ctx context.Context, announce func(visitID)) {
	conn, err := quic.DialAddr(ctx, p.relay.Address, p.tlsConfig, quicConfig())
	if err != nil {
		return
	}
	defer conn.CloseWithError(0, "publisher watch ended")
	defer context.AfterFunc(ctx, func() { conn.CloseWithError(0, "publisher stopped") })()
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return
	}
	stream.SetDeadline(time.Now().Add(7 * time.Second))
	if sendPathHello(stream, conn.ConnectionState().TLS, p.credential, visitID{}) == nil && expectMarker(stream, pairReady) == nil {
		stream.SetDeadline(time.Time{})
		readVisits(stream, announce)
	}
}

func readVisits(r io.Reader, announce func(visitID)) {
	for {
		var id visitID
		if _, err := io.ReadFull(r, id[:]); err != nil || id == (visitID{}) {
			return
		}
		announce(id)
	}
}
