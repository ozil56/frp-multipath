package multipath

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
)

const supersededMarker = "OLD1"
const supersededCode = 1

var errVisitSuperseded = errors.New("access session was replaced by another client")

type visitID [16]byte

func newVisitID() (id visitID) {
	if _, err := rand.Read(id[:]); err != nil {
		panic(err)
	}
	return id
}

func visitProtocol(protocol string) bool {
	return protocol == visitALPN || protocol == visitTCPALPN || concurrentProtocol(protocol)
}

func concurrentProtocol(protocol string) bool {
	return protocol == concurrentALPN || protocol == concurrentTCPALPN
}

func (r relayRole) publisher() bool { return strings.HasSuffix(r.slot, "/backend") }

func expectPair(r io.Reader) error {
	var marker [4]byte
	if _, err := io.ReadFull(r, marker[:]); err != nil {
		return err
	}
	switch string(marker[:]) {
	case pairReady:
		return nil
	case supersededMarker:
		return errVisitSuperseded
	default:
		return errors.New("unexpected multipath handshake")
	}
}

type visitOwner struct {
	id     visitID
	ctx    context.Context
	cancel context.CancelFunc
	paths  int
}

// One target shares its visitor across its TCP and QUIC listeners. A dial retry
// carries the same ID as the original user attempt and cannot reclaim a slot it
// has already lost. Keep a bounded history of superseded visits.
type visitGate struct {
	mu      sync.Mutex
	current *visitOwner
	retired [64]visitID
	next    int
}

func (r relayRole) admitVisit(id visitID) (context.Context, func(), bool) {
	if r.lease == nil || !strings.HasPrefix(r.slot, "key/") || !strings.HasSuffix(r.slot, "/ingress") {
		return context.Background(), func() {}, true
	}
	return r.lease.visits.admit(id)
}

func (g *visitGate) admit(id visitID) (context.Context, func(), bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if id == (visitID{}) {
		return context.Background(), func() {}, g.current == nil || g.current.paths == 0
	}
	if slices.Contains(g.retired[:], id) {
		return nil, nil, false
	}
	if g.current == nil || g.current.id != id {
		if g.current != nil {
			g.retired[g.next] = g.current.id
			g.next = (g.next + 1) % len(g.retired)
			g.current.cancel()
		}
		ctx, cancel := context.WithCancel(context.Background())
		g.current = &visitOwner{id: id, ctx: ctx, cancel: cancel}
	}
	owner := g.current
	owner.paths++
	return owner.ctx, func() {
		g.mu.Lock()
		owner.paths--
		g.mu.Unlock()
	}, true
}
