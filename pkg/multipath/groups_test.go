package multipath

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestExplicitCertificatePairs(t *testing.T) {
	f := newFixture(t)
	_, file, cfg := f.relay("relay.test")
	legacy, _, err := relayConfig(file)
	requireOK(t, err)
	if legacy.partners[homeIdentity] != backendIdentity {
		t.Fatal("legacy pair missing")
	}
	for _, input := range []string{
		"null", "[]", "[{}]",
		`[{"ingressIdentity":"a.test","backendIdentity":"A.TEST"}]`,
		`[{"ingressIdentity":"*.test","backendIdentity":"b.test"}]`,
		`[{"ingressIdentity":"a.test","backendIdentity":"b.test"},{"ingressIdentity":"c.test","backendIdentity":"A.TEST"}]`,
		`[{"ingressIdentity":"a.test","backendIdentity":"b.test","backendIdent":"b.test"}]`,
	} {
		raw, err := json.Marshal(cfg)
		requireOK(t, err)
		var wire map[string]json.RawMessage
		requireOK(t, json.Unmarshal(raw, &wire))
		wire["pairs"] = json.RawMessage(input)
		raw, err = json.Marshal(wire)
		requireOK(t, err)
		requireOK(t, os.WriteFile(file, raw, 0600))
		if CheckServerConfig(file) == nil {
			t.Fatalf("accepted invalid explicit pairs %s", input)
		}
	}
}

func TestMultipleIsolatedPairs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newFixture(t)
	relay, file, cfg := f.relay("relay.test")
	cfg.TCPListen = addr(localPort(t, false))
	relay.TCPAddress = cfg.TCPListen
	cfg.Pairs = []EndpointPair{
		{Name: "a", IngressIdentity: "front-a.test", BackendIdentity: "back-a.test"},
		{Name: "b", IngressIdentity: "front-b.test", BackendIdentity: "back-b.test"},
	}
	raw, err := json.Marshal(cfg)
	requireOK(t, err)
	writeFixture(t, file, raw)
	l, err := Listen(ctx, file)
	requireOK(t, err)
	defer l.Close()
	relays := []Relay{relay}
	ctxA, stopA := context.WithCancel(ctx)
	defer stopA()
	aHome, aIn := f.client(ctxA, "front-a.test", relays)
	bBack, bOut := f.client(ctx, "back-b.test", relays)
	unknown, _ := f.client(ctx, homeIdentity, relays)
	// Having one half of each distinct pair cannot make either path ready.
	time.Sleep(150 * time.Millisecond)
	if len(aHome.Ready()) != 0 || len(bBack.Ready()) != 0 {
		t.Fatal("mismatched halves became ready")
	}
	aBack, aOut := f.client(ctx, "back-a.test", relays)
	bHome, bIn := f.client(ctx, "front-b.test", relays)
	until(t, func() bool {
		return len(aHome.Ready()) == 2 && len(aBack.Ready()) == 2 && len(bHome.Ready()) == 2 && len(bBack.Ready()) == 2
	})
	exchange := func() {
		for _, udp := range []bool{false, true} {
			checkDelivery(t, aHome, aOut, 2, udp)
			checkDelivery(t, bHome, bOut, 2, udp)
			checkDelivery(t, aBack, aIn, 2, udp)
			checkDelivery(t, bBack, bIn, 2, udp)
		}
	}
	exchange()
	stopA()
	until(t, func() bool { return len(aBack.Ready()) == 0 })
	for _, udp := range []bool{false, true} {
		checkDelivery(t, bBack, bIn, 2, udp)
	}
	aHome, aIn = f.client(ctx, "front-a.test", relays)
	until(t, func() bool { return len(aHome.Ready()) == 2 && len(aBack.Ready()) == 2 })
	exchange()
	for _, c := range []*Client{bHome, bBack} {
		for _, path := range c.Stats() {
			if path.Reconnects != 0 {
				t.Fatal("unrelated certificate pair was reconnected")
			}
		}
	}
	if len(unknown.Ready()) != 0 {
		t.Fatal("explicit configuration authorized an unlisted legacy identity")
	}
}
