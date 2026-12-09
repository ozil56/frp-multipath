package multipath

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

type fixture struct {
	t           *testing.T
	dir, caFile string
	ca          *x509.Certificate
	key         *ecdsa.PrivateKey
}

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func writeFixture(t *testing.T, path string, payload []byte) string {
	t.Helper()
	requireOK(t, os.WriteFile(path, payload, 0600))
	return path
}
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir()}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	requireOK(t, err)
	f.key = key
	f.ca = &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "loopback test CA"}, IsCA: true, BasicConstraintsValid: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(4 * time.Hour), KeyUsage: x509.KeyUsageCertSign}
	raw, err := x509.CreateCertificate(rand.Reader, f.ca, f.ca, &key.PublicKey, key)
	requireOK(t, err)
	f.caFile = writeFixture(t, filepath.Join(f.dir, "ca.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))
	return f
}
func (f *fixture) leaf(name string, usage x509.ExtKeyUsage) (string, string) {
	t := f.t
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	requireOK(t, err)
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	requireOK(t, err)
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: f.ca.NotBefore, NotAfter: f.ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
	raw, err := x509.CreateCertificate(rand.Reader, cert, f.ca, &key.PublicKey, f.key)
	requireOK(t, err)
	k, err := x509.MarshalECPrivateKey(key)
	requireOK(t, err)
	return writeFixture(t, filepath.Join(f.dir, name+".pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})),
		writeFixture(t, filepath.Join(f.dir, name+".key"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: k}))
}

func localPort(t *testing.T, udp bool) int {
	t.Helper()
	if udp {
		sock, err := net.ListenPacket("udp4", "127.0.0.1:0")
		requireOK(t, err)
		defer sock.Close()
		return sock.LocalAddr().(*net.UDPAddr).Port
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	requireOK(t, err)
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
func addr(port int) string { return fmt.Sprintf("127.0.0.1:%d", port) }
func (f *fixture) relay(name string) (Relay, string, ServerConfig) {
	cert, key := f.leaf(name, x509.ExtKeyUsageServerAuth)
	cfg := ServerConfig{Listen: addr(localPort(f.t, true)), CAFile: f.caFile, CertFile: cert, KeyFile: key}
	raw, err := json.Marshal(cfg)
	requireOK(f.t, err)
	path := writeFixture(f.t, filepath.Join(f.dir, name+".json"), raw)
	return Relay{Name: name, Address: cfg.Listen, ServerName: name}, path, cfg
}

type inbound struct {
	data     []byte
	datagram bool
}

func (f *fixture) client(ctx context.Context, name string, relays []Relay) (*Client, chan inbound) {
	cert, key := f.leaf(name, x509.ExtKeyUsageClientAuth)
	sink := make(chan inbound, 64)
	c, err := NewClient(ClientConfig{Relays: relays, CAFile: f.caFile, CertFile: cert, KeyFile: key}, func(data []byte, datagram bool) { sink <- inbound{data, datagram} })
	requireOK(f.t, err)
	c.Start(ctx)
	return c, sink
}

func until(t *testing.T, condition func() bool) {
	t.Helper()
	end := time.Now().Add(12 * time.Second)
	for !condition() {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for ready state")
		}
		time.Sleep(30 * time.Millisecond)
	}
}
func checkDelivery(t *testing.T, src *Client, dst chan inbound, copies int, udp bool) {
	t.Helper()
	payload := make([]byte, 975)
	_, err := rand.Read(payload)
	requireOK(t, err)
	if n := src.Broadcast(payload, udp); n != copies {
		t.Fatalf("queued %d, expected %d", n, copies)
	}
	deadline := time.After(3 * time.Second)
	for i := 0; i < copies; i++ {
		select {
		case got := <-dst:
			if got.datagram != udp || !bytes.Equal(got.data, payload) {
				t.Fatal("corrupt or misrouted payload")
			}
		case <-deadline:
			t.Fatal("frame missing")
		}
	}
}

func TestTwoAuthenticatedRelays(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newFixture(t)
	r1, file1, _ := f.relay("one.frp.test")
	r2, file2, _ := f.relay("two.frp.test")
	s1, err := Listen(ctx, file1)
	requireOK(t, err)
	defer s1.Close()
	s2, err := Listen(ctx, file2)
	requireOK(t, err)
	defer s2.Close()
	relays := []Relay{r1, r2}
	a, inA := f.client(ctx, homeIdentity, relays)
	bad, _ := f.client(ctx, "unissued-role.frp.test", relays)
	b, inB := f.client(ctx, backendIdentity, relays)
	until(t, func() bool { return len(a.Ready()) == 2 && len(b.Ready()) == 2 })
	for _, udp := range []bool{false, true} {
		checkDelivery(t, a, inB, 2, udp)
		checkDelivery(t, b, inA, 2, udp)
	}
	s1.Close()
	until(t, func() bool { return len(a.Ready()) == 1 && len(b.Ready()) == 1 })
	for _, udp := range []bool{false, true} {
		checkDelivery(t, a, inB, 1, udp)
		checkDelivery(t, b, inA, 1, udp)
	}
	// QUIC keeps a closed path's socket briefly to drain in-flight packets.
	until(t, func() bool { s1, err = Listen(ctx, file1); return err == nil })
	defer s1.Close()
	until(t, func() bool { return len(a.Ready()) == 2 && len(b.Ready()) == 2 })
	for _, udp := range []bool{false, true} {
		checkDelivery(t, a, inB, 2, udp)
		checkDelivery(t, b, inA, 2, udp)
	}
	if len(bad.Ready()) != 0 || a.Stats()[0].Reconnects == 0 {
		t.Fatal("unexpected identity / recovery state")
	}
	t.Log("two-relay duplication, both directions, reliable and DATAGRAM; one-relay survival; reattachment; role rejection passed")
}

func TestRelayMutualTLS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	f := newFixture(t)
	r, file, _ := f.relay("mtls.frp.test")
	l, err := Listen(ctx, file)
	requireOK(t, err)
	defer l.Close()
	for _, kind := range []string{"wrong-server", "missing-client-cert", "unknown-client-role"} {
		t.Run(kind, func(t *testing.T) {
			identity := homeIdentity
			if kind == "unknown-client-role" {
				identity = "other.frp.test"
			}
			cert, key := f.leaf(identity, x509.ExtKeyUsageClientAuth)
			config, err := loadTLS(f.caFile, cert, key)
			requireOK(t, err)
			config.ServerName = r.ServerName
			if kind == "wrong-server" {
				config.ServerName = "different.frp.test"
			}
			if kind == "missing-client-cert" {
				config.Certificates = []tls.Certificate{}
			}
			c, err := quic.DialAddr(ctx, r.Address, config, quicConfig())
			if err != nil {
				if ctx.Err() != nil {
					t.Fatal("timeout establishing test handshake")
				}
				return
			}
			defer c.CloseWithError(0, "test ended")
			// With TLS 1.3 the client may return from Dial before the server has
			// checked its client certificate. A certificate alert closes that connection.
			select {
			case <-c.Context().Done():
			case <-time.After(2 * time.Second):
				t.Fatal("server retained an invalid authenticated session")
			}
		})
	}
}

func testProcess(t *testing.T, exe string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(exe, args...)
	var log bytes.Buffer
	cmd.Stdout = &log
	cmd.Stderr = &log
	requireOK(t, cmd.Start())
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
		if t.Failed() {
			t.Log(log.String())
		}
	})
	return cmd
}

func tomlPath(path string) string { return fmt.Sprintf("'%s'", path) }

// Runs against the packaged frps under test and release binaries byte-checked
// against their digest-verified release zip archives by verify-local.py.
func TestOfficialCoexistence(t *testing.T) {
	binary := os.Getenv("PILOT_FRPS")
	if binary == "" {
		t.Skip("set PILOT_FRPS for the external binary test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newFixture(t)
	relay, file, cfg := f.relay("stock.frp.test")
	cfg.TCPListen = addr(localPort(t, false))
	relay.TCPAddress = cfg.TCPListen
	raw, err := json.Marshal(cfg)
	requireOK(t, err)
	writeFixture(t, file, raw)
	control, quicPort, tcpMap, udpMap := localPort(t, false), localPort(t, true), localPort(t, false), localPort(t, true)
	serverText := fmt.Sprintf("bindAddr='127.0.0.1'\nproxyBindAddr='127.0.0.1'\nbindPort=%d\nquicBindPort=%d\ntransport.tls.force=true\ntransport.tls.certFile=%s\ntransport.tls.keyFile=%s\nauth.token='ephemeral-loopback-fixture'\n",
		control, quicPort, tomlPath(cfg.CertFile), tomlPath(cfg.KeyFile))
	serverFile := writeFixture(t, filepath.Join(f.dir, "server.toml"), []byte(serverText))
	testProcess(t, binary, "-c", serverFile, "--multipath-config", file)
	a, inA := f.client(ctx, homeIdentity, []Relay{relay})
	b, inB := f.client(ctx, backendIdentity, []Relay{relay})
	until(t, func() bool { return len(a.Ready()) == 2 && len(b.Ready()) == 2 })
	tcpEcho, err := net.Listen("tcp4", addr(0))
	requireOK(t, err)
	defer tcpEcho.Close()
	go func() {
		for {
			c, e := tcpEcho.Accept()
			if e != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	udpEcho, err := net.ListenPacket("udp4", addr(0))
	requireOK(t, err)
	defer udpEcho.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, e := udpEcho.ReadFrom(buf)
			if e != nil {
				return
			}
			udpEcho.WriteTo(buf[:n], from)
		}
	}()
	for _, sample := range []struct{ env, protocol string }{{"PILOT_STOCK_0711", "tcp"}, {"PILOT_STOCK_0711", "quic"}, {"PILOT_STOCK_0630", "tcp"}} {
		t.Run(sample.env+"-"+sample.protocol, func(t *testing.T) {
			port := control
			if sample.protocol == "quic" {
				port = quicPort
			}
			text := fmt.Sprintf("serverAddr='127.0.0.1'\nserverPort=%d\nauth.token='ephemeral-loopback-fixture'\ntransport.protocol='%s'\ntransport.tls.trustedCaFile=%s\ntransport.tls.serverName='%s'\n", port, sample.protocol, tomlPath(f.caFile), relay.ServerName)
			for _, proxy := range []struct {
				kind          string
				local, remote int
			}{{"tcp", tcpEcho.Addr().(*net.TCPAddr).Port, tcpMap}, {"udp", udpEcho.LocalAddr().(*net.UDPAddr).Port, udpMap}} {
				text += fmt.Sprintf("[[proxies]]\nname='%s-%s-%s'\ntype='%s'\nlocalIP='127.0.0.1'\nlocalPort=%d\nremotePort=%d\n", sample.env, sample.protocol, proxy.kind, proxy.kind, proxy.local, proxy.remote)
			}
			path := writeFixture(t, filepath.Join(f.dir, t.Name()[len("TestOfficialCoexistence/"):]+".toml"), []byte(text))
			testProcess(t, os.Getenv(sample.env), "-c", path)
			for _, probe := range []struct {
				network string
				port    int
			}{{"tcp4", tcpMap}, {"udp4", udpMap}} {
				payload := make([]byte, 535)
				_, err := rand.Read(payload)
				requireOK(t, err)
				until(t, func() bool {
					c, err := net.DialTimeout(probe.network, addr(probe.port), time.Second)
					if err != nil {
						return false
					}
					defer c.Close()
					c.SetDeadline(time.Now().Add(350 * time.Millisecond))
					if _, err = c.Write(payload); err != nil {
						return false
					}
					got := make([]byte, len(payload))
					_, err = io.ReadFull(c, got)
					return err == nil && bytes.Equal(payload, got)
				})
			}
			for _, udp := range []bool{false, true} {
				checkDelivery(t, a, inB, 2, udp)
				checkDelivery(t, b, inA, 2, udp)
			}
		})
		// Fresh ports ensure no old client can satisfy the next subtest's probe.
		tcpMap = localPort(t, false)
		udpMap = localPort(t, true)
	}
}
