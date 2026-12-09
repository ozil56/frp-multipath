package multipath

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagementCreatesAndImportsLocalTarget(t *testing.T) {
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
	firstRelay, first, config := start(&ManagementConfig{StateFile: filepath.Join(t.TempDir(), "state.json")})
	firstRelay.Name = "first"
	secondRelay, second, _ := start(&ManagementConfig{StateFile: filepath.Join(t.TempDir(), "state.json")})
	secondRelay.Name = "second"
	relays := []Relay{firstRelay, secondRelay}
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

	post := func(listener *RelayListener, suffix string, value any) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(value)
		requireOK(t, err)
		r := httptest.NewRequest(http.MethodPost, managementAPI+suffix, strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		listener.Dashboard().ServeHTTP(w, r)
		return w
	}
	w := post(first, "", map[string]string{"name": "new-pc"})
	if w.Code != http.StatusOK {
		t.Fatalf("create returned HTTP %d", w.Code)
	}
	var issued managedTarget
	requireOK(t, json.Unmarshal(w.Body.Bytes(), &issued))
	if _, exists := second.admin.active.Load().credentials[issued.Name]; exists {
		t.Fatal("creation changed another relay")
	}
	for range 2 {
		if w := post(second, "/import", issued); w.Code != http.StatusNoContent {
			t.Fatalf("paste returned HTTP %d", w.Code)
		}
	}
	wrong := managedTarget{Name: issued.Name, Credential: strings.Repeat("cd34", 16)}
	if w := post(second, "/import", wrong); w.Code != http.StatusConflict {
		t.Fatalf("different key returned HTTP %d", w.Code)
	}
	listed := httptest.NewRecorder()
	second.Dashboard().ServeHTTP(listed, httptest.NewRequest(http.MethodGet, managementAPI, nil))
	if !strings.Contains(listed.Body.String(), issued.Name) || strings.Contains(listed.Body.String(), issued.Credential) {
		t.Fatal("target listing did not return only target metadata")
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
