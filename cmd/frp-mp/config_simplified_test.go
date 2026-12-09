package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/fatedier/frp/pkg/multipath"
)

func TestSimplifiedEndpointConfig(t *testing.T) {
	file := filepath.Join(t.TempDir(), "frpc-multipath.toml")
	raw := `[[relays]]
endpoint = "relay.example.net:6500"

[[relays]]
udpAddress = "[2001:db8::1]:6501"
tcpAddress = "[2001:db8::1]:6502"

[[targets]]
name = "desktop"
localPort = 3389
credential = "` + strings.Repeat("ab12", 16) + `"
`
	if err := os.WriteFile(file, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := readPanelConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := resolveLayout(cfg, roleForExecutable("frpc-multipath.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if dst.Targets[0].Role != "backend" || dst.Targets[0].Local != "127.0.0.1:3389" {
		t.Fatalf("unexpected publisher defaults: role=%s local=%s", dst.Targets[0].Role, dst.Targets[0].Local)
	}
	if dst.Relays[0].Name != "relay.example.net:6500" || dst.Relays[0].Address != dst.Relays[0].TCPAddress ||
		dst.Relays[1].Address != "[2001:db8::1]:6501" || dst.Relays[1].TCPAddress != "[2001:db8::1]:6502" {
		t.Fatalf("unexpected relay routes: %+v", dst.Relays)
	}
	live, err := prepareConfig(context.Background(), file, dst)
	if err != nil || len(live[0].paths.Stats()) != 4 {
		t.Fatalf("client could not use the four paths: %v", err)
	}
	reencoded, err := marshalPanelConfig(file, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"version =", "\naddress =", "\nrole =", "\nlocal ="} {
		if strings.Contains(string(reencoded), field) {
			t.Fatalf("compact TOML reintroduced %s", field)
		}
	}
	if err := os.WriteFile(file, reencoded, 0o600); err != nil {
		t.Fatal(err)
	}
	roundtrip, _, err := readPanelConfig(file)
	if err != nil || !reflect.DeepEqual(cfg, roundtrip) {
		t.Fatalf("TOML round trip failed: %v", err)
	}
}

func TestLegacyAndLocalAddresses(t *testing.T) {
	cfg := releaseConfig{
		Version: 1,
		Relays:  []multipath.Relay{{Name: "old", Address: "relay.example.net:6500"}},
		Targets: []targetConfig{{Name: "desktop", Role: "backend", Local: "192.168.1.50:3389", Credential: strings.Repeat("abcd", 16)}},
	}
	legacy, err := resolveLayout(cfg, roleForExecutable("frpc-access.exe"))
	if err != nil || legacy.Relays[0].TCPAddress != "" || legacy.Targets[0].Role != "backend" {
		t.Fatalf("legacy address or role changed: %v", err)
	}
	live, err := prepareConfig(context.Background(), "legacy.toml", legacy)
	if err != nil || len(live[0].paths.Stats()) != 1 {
		t.Fatalf("UDP-only configuration did not stay UDP-only: %v", err)
	}
	cfg.Targets[0].Role = ""
	if _, err := resolveLayout(cfg, roleForExecutable("frpc-access.exe")); err == nil {
		t.Fatal("access client accepted non-loopback listen address")
	}
	if _, err := resolveLayout(cfg, roleForExecutable("frpc.exe")); err != nil {
		t.Fatal("publisher rejected a LAN destination")
	}
	cfg.Targets[0].Local = "0.0.0.0:3389"
	if _, err := resolveLayout(cfg, roleForExecutable("frpc.exe")); err == nil {
		t.Fatal("publisher accepted a wildcard destination")
	}
	cfg.Targets[0].Local = ""
	cfg.Targets[0].LocalPort = 16388
	access, err := resolveLayout(cfg, roleForExecutable("frpc-access.exe"))
	if err != nil || access.Targets[0].Role != "ingress" || access.Targets[0].Local != "127.0.0.1:16388" {
		t.Fatalf("access client did not select loopback: %v", err)
	}
	cfg.Relays[0].Endpoint = "relay.example.net:6500"
	if _, err := resolveLayout(cfg, "backend"); err == nil {
		t.Fatal("accepted both endpoint and an explicit transport address")
	}
}
