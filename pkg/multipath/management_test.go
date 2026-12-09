package multipath

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestManagementIssuesAndSynchronizesLiveTarget(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	static := EndpointPair{Name: "existing", Credential: strings.Repeat("ab12", 16)}
	start := func(config *ManagementConfig) (Relay, *RelayListener, string) {
		t.Helper()
		relay := Relay{Name: "test", Address: addr(localPort(t, true)), TCPAddress: addr(localPort(t, false))}
		file := filepath.Join(t.TempDir(), "relay.json")
		raw, err := json.Marshal(ServerConfig{Listen: relay.Address, TCPListen: relay.TCPAddress, Pairs: []EndpointPair{static}, Management: config})
		requireOK(t, err)
		requireOK(t, os.WriteFile(file, raw, 0o600))
		listener, err := Listen(ctx, file)
		requireOK(t, err)
		t.Cleanup(func() { _ = listener.Close() })
		return relay, listener, file
	}
	peerRelay, peer, _ := start(&ManagementConfig{StateFile: filepath.Join(t.TempDir(), "state.json"), ControllerURL: "https://controller.test"})
	peerRelay.Name = "peer"
	var reachable atomic.Bool
	peerHTTP := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		if !reachable.Load() || user != "test-admin" || password != "test-password" {
			http.Error(w, "Peer unavailable", http.StatusUnauthorized)
			return
		}
		peer.Dashboard().ServeHTTP(w, r)
	}))
	t.Cleanup(peerHTTP.Close)
	leaderRelay, leader, config := start(&ManagementConfig{StateFile: filepath.Join(t.TempDir(), "state.json"),
		Peers: []ManagementPeer{{URL: peerHTTP.URL, User: "test-admin", Password: "test-password"}}})
	leaderRelay.Name = "leader"
	leader.admin.client = peerHTTP.Client()
	relays := []Relay{leaderRelay, peerRelay}
	endpoint := func(name, role, key string) (*Client, chan inbound) {
		t.Helper()
		data := make(chan inbound, 8)
		client, err := NewClient(ClientConfig{Relays: relays, Credential: key, Target: name, Role: role}, func(payload []byte, datagram bool) {
			data <- inbound{append([]byte(nil), payload...), datagram}
		})
		requireOK(t, err)
		client.Start(ctx)
		return client, data
	}
	oldBack, oldReceive := endpoint(static.Name, "backend", static.Credential)
	oldFront, _ := endpoint(static.Name, "ingress", static.Credential)
	until(t, func() bool { return len(oldBack.Ready()) == 4 && len(oldFront.Ready()) == 4 })
	checkDelivery(t, oldFront, oldReceive, 4, false)

	create := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, managementAPI, strings.NewReader(`{"name":"new-pc"}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		leader.Dashboard().ServeHTTP(w, r)
		return w
	}
	if w := create(); w.Code != http.StatusBadGateway {
		t.Fatalf("offline peer returned HTTP %d", w.Code)
	}
	stored, err := os.ReadFile(leader.admin.base.Management.StateFile)
	requireOK(t, err)
	var pending []managedTarget
	requireOK(t, json.Unmarshal(stored, &pending))
	if len(pending) != 1 || pending[0].Synced {
		t.Fatal("pending operation did not preserve the generated key")
	}
	reachable.Store(true)
	w := create()
	if w.Code != http.StatusOK {
		t.Fatalf("retry returned HTTP %d", w.Code)
	}
	var issued managedTarget
	requireOK(t, json.Unmarshal(w.Body.Bytes(), &issued))
	if !issued.Synced || issued.Credential != pending[0].Credential || peer.admin.active.Load().credentials[issued.Name] != issued.Credential {
		t.Fatal("credential was not synchronized with the peer")
	}
	listed := httptest.NewRecorder()
	leader.Dashboard().ServeHTTP(listed, httptest.NewRequest(http.MethodGet, managementAPI, nil))
	if strings.Contains(listed.Body.String(), issued.Credential) {
		t.Fatal("target listing disclosed its credential")
	}
	newBack, newReceive := endpoint(issued.Name, "backend", issued.Credential)
	newFront, _ := endpoint(issued.Name, "ingress", issued.Credential)
	until(t, func() bool { return len(newBack.Ready()) == 4 && len(newFront.Ready()) == 4 })
	checkDelivery(t, newFront, newReceive, 4, true)
	checkDelivery(t, oldFront, oldReceive, 4, false)
	for _, path := range oldFront.Stats() {
		if path.Reconnects != 0 {
			t.Fatal("creating a target reconnected an existing session")
		}
	}
	base, tc, err := relayConfig(config)
	requireOK(t, err)
	reloaded, err := openManagement(base, tc)
	requireOK(t, err)
	if reloaded.active.Load().credentials[issued.Name] != issued.Credential {
		t.Fatal("credential was lost on reload")
	}
}
