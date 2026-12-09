package multipath

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

// Existing configurations without a pairs array retain their original identities.
const homeIdentity = "home.frp.test"
const backendIdentity = "wx.frp.test"

type ServerConfig struct {
	Listen      string            `json:"listen"`
	TCPListen   string            `json:"tcpListen,omitempty"`
	CAFile      string            `json:"caFile"`
	CertFile    string            `json:"certFile"`
	KeyFile     string            `json:"keyFile"`
	Pairs       []EndpointPair    `json:"pairs,omitempty"`
	Management  *ManagementConfig `json:"management,omitempty"`
	partners    map[string]string
	credentials map[string]string
}

// EndpointPair assigns two verified certificate DNS identities to one private bridge.
type EndpointPair struct {
	Name            string `json:"name,omitempty"`
	IngressIdentity string `json:"ingressIdentity,omitempty"`
	BackendIdentity string `json:"backendIdentity,omitempty"`
	Credential      string `json:"credential,omitempty"`
}

func pairPartners(pairs []EndpointPair) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, errors.New("multipath pairs must contain at least one pair")
	}
	partners := make(map[string]string, 2*len(pairs))
	names := make(map[string]bool)
	for i, p := range pairs {
		if p.Name != "" && names[p.Name] {
			return nil, fmt.Errorf("duplicate pair name at pairs[%d]", i)
		}
		names[p.Name] = true
		if p.Credential != "" {
			if p.IngressIdentity != "" || p.BackendIdentity != "" {
				return nil, fmt.Errorf("mixed credentials at pairs[%d]", i)
			}
			if err := ValidateCredential(p.Name, p.Credential); err != nil {
				return nil, fmt.Errorf("pairs[%d]: %w", i, err)
			}
			ingress, backend := credentialSlot(p.Name, "ingress"), credentialSlot(p.Name, "backend")
			partners[ingress], partners[backend] = backend, ingress
			continue
		}
		ingress, backend := strings.ToLower(p.IngressIdentity), strings.ToLower(p.BackendIdentity)
		for _, id := range []string{ingress, backend} {
			if !validIdentity(id) {
				return nil, fmt.Errorf("pairs[%d] requires concrete DNS SAN identities", i)
			}
			if _, used := partners[id]; used || ingress == backend {
				return nil, fmt.Errorf("duplicate endpoint identity at pairs[%d]", i)
			}
		}
		partners[ingress], partners[backend] = backend, ingress
	}
	return partners, nil
}

func validIdentity(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func relayConfig(file string) (ServerConfig, *tls.Config, error) {
	var cfg ServerConfig
	f, err := os.Open(file)
	if err != nil {
		return cfg, nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	// Preserve the difference between an omitted legacy field and an explicit
	// empty or null group list. Decode configured pairs into fresh zero values.
	wire := struct {
		*ServerConfig
		Pairs json.RawMessage `json:"pairs"`
	}{ServerConfig: &cfg}
	if err = dec.Decode(&wire); err != nil {
		return cfg, nil, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return cfg, nil, errors.New("invalid trailing relay configuration")
	}
	if wire.Pairs == nil {
		cfg.Pairs = []EndpointPair{{IngressIdentity: homeIdentity, BackendIdentity: backendIdentity}}
	} else {
		pairs := json.NewDecoder(bytes.NewReader(wire.Pairs))
		pairs.DisallowUnknownFields()
		if err := pairs.Decode(&cfg.Pairs); err != nil {
			return cfg, nil, err
		}
	}
	return prepareRelay(cfg)
}

func prepareRelay(cfg ServerConfig) (ServerConfig, *tls.Config, error) {
	if len(cfg.Pairs) == 0 && cfg.Management != nil {
		cfg.partners = make(map[string]string)
	} else {
		partners, err := pairPartners(cfg.Pairs)
		if err != nil {
			return cfg, nil, err
		}
		cfg.partners = partners
	}
	for _, addr := range []string{cfg.Listen, cfg.TCPListen} {
		if addr == "" && cfg.Listen != "" {
			continue
		}
		_, portText, err := net.SplitHostPort(addr)
		port, portErr := strconv.Atoi(portText)
		if err != nil || portErr != nil || port < 1 || port > 65535 {
			return cfg, nil, errors.New("explicit multipath listen address and port required")
		}
	}
	if (cfg.CertFile == "") != (cfg.KeyFile == "") {
		return cfg, nil, errors.New("configure certFile and keyFile together")
	}
	tc, err := loadTLS(cfg.CAFile, cfg.CertFile, cfg.KeyFile)
	if err != nil {
		return cfg, nil, err
	}
	cfg.credentials = make(map[string]string)
	usedSecrets := make(map[string]bool)
	for _, p := range cfg.Pairs {
		if p.Credential == "" {
			continue
		}
		if usedSecrets[p.Credential] {
			return cfg, nil, errors.New("each multipath target needs a distinct credential")
		}
		usedSecrets[p.Credential] = true
		cfg.credentials[p.Name] = p.Credential
	}
	legacy := len(cfg.credentials) != len(cfg.Pairs)
	if legacy && len(tc.Certificates) == 0 {
		return cfg, nil, errors.New("legacy multipath requires a TLS certificate")
	}
	leaves := make(map[string]*tls.Certificate)
	for name, secret := range cfg.credentials {
		if _, err := strongCredential(secret); err != nil {
			if len(tc.Certificates) == 0 {
				return cfg, nil, fmt.Errorf("target %q: %w", name, err)
			}
			continue
		}
		route := keyName(name)
		leaf, err := credentialTLSLeaf(route, secret)
		if err != nil {
			return cfg, nil, err
		}
		leaves[route] = leaf
	}
	if len(leaves) > 0 {
		tc.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name := strings.ToLower(hello.ServerName)
			if leaf := leaves[name]; leaf != nil {
				return leaf, nil
			}
			if strings.HasSuffix(name, keyNameSuffix) || len(tc.Certificates) == 0 {
				return nil, errors.New("unrecognized multipath TLS target")
			}
			return nil, nil
		}
	}
	if legacy && cfg.CAFile == "" {
		return cfg, nil, errors.New("legacy multipath client CA required")
	}
	switch {
	case !legacy:
		tc.NextProtos = []string{concurrentALPN, visitALPN, keyALPN}
		return cfg, tc, nil
	case len(cfg.credentials) > 0:
		tc.NextProtos = []string{concurrentALPN, visitALPN, keyALPN, alpn}
		tc.ClientAuth = tls.VerifyClientCertIfGiven
	default:
		tc.ClientAuth = tls.RequireAndVerifyClientCert
	}
	tc.VerifyConnection = func(state tls.ConnectionState) error {
		if state.NegotiatedProtocol == keyALPN || state.NegotiatedProtocol == keyTCPALPN || visitProtocol(state.NegotiatedProtocol) {
			return nil
		}
		if len(state.VerifiedChains) == 0 || len(state.PeerCertificates) == 0 {
			return errors.New("verified client identity required")
		}
		leaf := state.PeerCertificates[0]
		if len(leaf.DNSNames) != 1 || cfg.partners[strings.ToLower(leaf.DNSNames[0])] == "" {
			return errors.New("unrecognized endpoint identity")
		}
		return nil
	}
	return cfg, tc, nil
}

func legacySlot(leaf *x509.Certificate) string { return strings.ToLower(leaf.DNSNames[0]) }

func CheckServerConfig(path string) error {
	cfg, tc, err := relayConfig(path)
	if err != nil || cfg.Management == nil {
		return err
	}
	_, err = openManagement(cfg, tc)
	return err
}

type relayPeer struct {
	conn    *quic.Conn
	stream  *quic.Stream
	partner *relayPeer // protected by pairRegistry.mu
}

type pairRegistry struct {
	mu      sync.Mutex
	waiting map[relayPathKey]*relayPeer
	current func() *relaySnapshot
}

type RelayListener struct {
	*quic.Listener
	cancel context.CancelFunc
	tcp    net.Listener
	admin  *relayManagement
}

func (l *RelayListener) Close() error {
	l.cancel()
	if l.tcp != nil {
		l.tcp.Close()
	}
	return l.Listener.Close()
}

func (l *RelayListener) Dashboard() http.Handler {
	if l.admin == nil {
		return nil
	}
	return l.admin
}

func Listen(ctx context.Context, path string) (*RelayListener, error) {
	cfg, tc, err := relayConfig(path)
	if err != nil {
		return nil, err
	}
	initial := makeRelaySnapshot(tc, cfg.partners, cfg.credentials)
	initial.retainLeases(&relaySnapshot{})
	current := func() *relaySnapshot { return initial }
	var admin *relayManagement
	if cfg.Management != nil {
		admin, err = openManagement(cfg, tc)
		if err != nil {
			return nil, err
		}
		current = admin.active.Load
	}
	quicTLS := tc.Clone()
	quicTLS.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return current().quicTLS, nil
	}
	listener, err := quic.ListenAddr(cfg.Listen, quicTLS, quicConfig())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	var tcp net.Listener
	if cfg.TCPListen != "" {
		tcp, err = startTCPRelayWithState(ctx, cfg.TCPListen, current, admin != nil)
		if err != nil {
			cancel()
			listener.Close()
			return nil, err
		}
	}
	if admin != nil {
		admin.ports.UDP = listener.Addr().(*net.UDPAddr).Port
		if tcp != nil {
			admin.ports.TCP = tcp.Addr().(*net.TCPAddr).Port
		}
	}
	registry := &pairRegistry{waiting: make(map[relayPathKey]*relayPeer), current: current}
	go func() {
		defer cancel()
		defer listener.Close()
		for {
			conn, err := listener.Accept(ctx)
			if err != nil {
				return
			}
			go registry.register(ctx, conn)
		}
	}()
	return &RelayListener{Listener: listener, cancel: cancel, tcp: tcp, admin: admin}, nil
}

func (r *pairRegistry) register(runCtx context.Context, conn *quic.Conn) {
	stop := context.AfterFunc(runCtx, func() { conn.CloseWithError(0, "relay stopped") })
	defer stop()
	defer conn.CloseWithError(0, "path ended")
	if !conn.ConnectionState().SupportsDatagrams.Remote {
		return
	}
	ctx, cancel := context.WithTimeout(conn.Context(), 5*time.Second)
	defer cancel()
	stream, err := conn.AcceptStream(ctx)
	if err != nil {
		return
	}
	stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	snapshot := r.current()
	slot, visit, err := authenticatePath(stream, conn.ConnectionState().TLS, snapshot.credentials)
	if err != nil || snapshot.partners[slot] == "" {
		return
	}
	stream.SetReadDeadline(time.Time{})
	me := &relayPeer{conn: conn, stream: stream}
	role := snapshot.role(slot)
	end := func() { conn.CloseWithError(0, "target changed") }
	defer role.onRevoke(end)()
	oppositeRole := snapshot.role(snapshot.partners[slot])
	visitCtx, releaseVisit, admitted := context.Background(), func() {}, true
	var pairingVisit visitID
	if concurrentProtocol(conn.ConnectionState().TLS.NegotiatedProtocol) {
		visitors := &role.lease.quicVisitors
		if visit == (visitID{}) {
			visitors.watch(conn.Context(), stream)
			return
		}
		pairingVisit = visit
		releaseVisit, admitted = visitors.admit(visit, role.publisher())
	} else {
		visitCtx, releaseVisit, admitted = role.admitVisit(visit)
	}
	if !admitted {
		if pairingVisit == (visitID{}) {
			conn.CloseWithError(supersededCode, errVisitSuperseded.Error())
		}
		return
	}
	defer releaseVisit()
	stopVisit := context.AfterFunc(visitCtx, func() { conn.CloseWithError(supersededCode, errVisitSuperseded.Error()) })
	defer stopVisit()
	key := relayPathKey{role, pairingVisit}
	opposite := relayPathKey{oppositeRole, pairingVisit}
	r.mu.Lock()
	obsolete := r.waiting[key]
	if role.revoked() || visitCtx.Err() != nil || (obsolete != nil && visit == (visitID{})) {
		r.mu.Unlock()
		return
	}
	var formerPartner *relayPeer
	if obsolete != nil {
		formerPartner = obsolete.partner
		if formerPartner != nil && r.waiting[opposite] == formerPartner {
			delete(r.waiting, opposite)
		}
	}
	r.waiting[key] = me
	other := r.waiting[opposite]
	if other != nil {
		me.partner, other.partner = other, me
	}
	r.mu.Unlock()
	if obsolete != nil {
		obsolete.conn.CloseWithError(0, "path replaced")
	}
	if formerPartner != nil {
		formerPartner.conn.CloseWithError(0, "peer replaced")
	}
	if other != nil {
		go bridgePair(me, other)
	}
	<-conn.Context().Done()
	r.mu.Lock()
	var partner *relayPeer
	if r.waiting[key] == me {
		delete(r.waiting, key)
		if me.partner != nil && r.waiting[opposite] == me.partner {
			partner = me.partner
			delete(r.waiting, opposite)
		}
	}
	r.mu.Unlock()
	if partner != nil {
		partner.conn.CloseWithError(0, "peer disconnected")
	}
}

func bridgePair(a, b *relayPeer) {
	defer a.conn.CloseWithError(0, "peer disconnected")
	defer b.conn.CloseWithError(0, "peer disconnected")
	for _, peer := range []*relayPeer{a, b} {
		peer.stream.SetWriteDeadline(time.Now().Add(3 * time.Second))
		if _, err := fmt.Fprint(peer.stream, pairReady); err != nil {
			return
		}
		peer.stream.SetWriteDeadline(time.Time{})
	}
	done := make(chan struct{}, 4)
	for _, pair := range [][2]*relayPeer{{a, b}, {b, a}} {
		src, dst := pair[0], pair[1]
		go func() { defer func() { done <- struct{}{} }(); _, _ = io.Copy(dst.stream, src.stream) }()
		go func() {
			defer func() { done <- struct{}{} }()
			for {
				msg, err := src.conn.ReceiveDatagram(src.conn.Context())
				if err != nil {
					return
				}
				if len(msg) == 0 || len(msg) > maxDatagram {
					continue
				}
				if dst.conn.SendDatagram(msg) != nil {
					return
				}
			}
		}()
	}
	select {
	case <-done:
	case <-a.conn.Context().Done():
	case <-b.conn.Context().Done():
	}
}
