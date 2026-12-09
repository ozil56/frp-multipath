package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/fatedier/frp/pkg/multipath"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type planTarget struct {
	Name    string `json:"name"`
	Listen  string `json:"listen"`
	Backend string `json:"backend"`
}
type profilePlan struct {
	Relays  []multipath.Relay `json:"relays"`
	Targets []planTarget      `json:"targets"`
}

var labelPattern = regexp.MustCompile("^[a-z][a-z0-9-]{0,47}$")

func safeLabel(s string) bool {
	return labelPattern.MatchString(s) && filepath.IsLocal(s) && !strings.HasSuffix(s, "-")
}
func initProfiles(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	spec := fs.String("spec", "deployment.example.json", "deployment profile description")
	out := fs.String("out", "", "new private output directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" || fs.NArg() != 0 {
		return errors.New("init -spec deployment.example.json -out NEW_DIRECTORY")
	}
	f, err := os.Open(*spec)
	if err != nil {
		return err
	}
	defer f.Close()
	var plan profilePlan
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err = dec.Decode(&plan); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("unexpected second JSON value")
	}
	ingress := releaseConfig{Relays: plan.Relays}
	relayDirs := make([]string, len(plan.Relays))
	usedDirs := make(map[string]bool)
	for i, relay := range plan.Relays {
		r, err := relay.Normalize()
		if err != nil {
			return err
		}
		if r.Name != "" && !safeLabel(r.Name) {
			return fmt.Errorf("invalid relay name %q", r.Name)
		}
		dir := fmt.Sprintf("relay-%d", i+1)
		if r.Name != "" {
			dir = "relay-" + r.Name
		}
		if usedDirs[dir] {
			return fmt.Errorf("duplicate relay directory %q", dir)
		}
		usedDirs[dir] = true
		relayDirs[i] = dir
		r.ServerName = ""
		ingress.Relays[i] = r
	}
	for _, t := range plan.Targets {
		if !safeLabel(t.Name) {
			return fmt.Errorf("invalid target name %q", t.Name)
		}
		if err = validBackendAddress(t.Backend); err != nil {
			return err
		}
		var key [32]byte
		if _, err = rand.Read(key[:]); err != nil {
			return err
		}
		ingress.Targets = append(ingress.Targets, targetConfig{Name: t.Name, Role: "ingress", Local: t.Listen, Credential: hex.EncodeToString(key[:])})
	}
	if _, err = resolveLayout(ingress, "ingress"); err != nil {
		return err
	}
	// Exclusively create this directory, then restrict it before writing keys.
	if err = os.Mkdir(*out, 0700); err != nil {
		return err
	}
	if err = protectProfiles(*out); err != nil {
		return err
	}
	write := func(dir, name string, data []byte) error {
		path := filepath.Join(*out, dir)
		if e := os.MkdirAll(path, 0700); e != nil {
			return e
		}
		file, e := os.OpenFile(filepath.Join(path, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		_, e = file.Write(data)
		return errors.Join(e, file.Close())
	}
	writeJSON := func(dir, name string, v any) error {
		b, e := json.MarshalIndent(v, "", "  ")
		if e != nil {
			return e
		}
		return write(dir, name, append(b, '\n'))
	}

	writeEndpoint := func(dir, name string, v releaseConfig) error {
		v.Targets = slices.Clone(v.Targets)
		for i := range v.Targets {
			target := &v.Targets[i]
			target.Role = ""
			host, port, _ := net.SplitHostPort(target.Local)
			if host == "127.0.0.1" {
				target.LocalPort, _ = strconv.Atoi(port)
				target.Local = ""
			}
		}
		ext := filepath.Ext(name)
		v.Log.To = "log/" + strings.TrimSuffix(name, ext) + ".log"
		b, e := marshalPanelConfig(name, v)
		if e != nil {
			return e
		}
		return write(dir, name, b)
	}
	if err = writeEndpoint("access", "frpc-access.toml", ingress); err != nil {
		return err
	}
	var pairs []multipath.EndpointPair
	for i, t := range plan.Targets {
		pairs = append(pairs, multipath.EndpointPair{Name: t.Name, Credential: ingress.Targets[i].Credential})
		dir := "publisher-" + t.Name
		pub := ingress
		dest := ingress.Targets[i]
		dest.Role = "backend"
		dest.Local = t.Backend
		pub.Targets = []targetConfig{dest}
		if err = writeEndpoint(dir, "frpc.toml", pub); err != nil {
			return err
		}

	}
	for i, r := range ingress.Relays {
		dir := relayDirs[i]
		_, port, _ := net.SplitHostPort(r.Address)
		cfg := map[string]any{"listen": net.JoinHostPort("0.0.0.0", port), "pairs": pairs}
		if r.TCPAddress != "" {
			_, port, _ = net.SplitHostPort(r.TCPAddress)
			cfg["tcpListen"] = net.JoinHostPort("0.0.0.0", port)
		}
		if err = writeJSON(dir, "relay.json", cfg); err != nil {
			return err
		}
		var secret [32]byte
		if _, err = rand.Read(secret[:]); err != nil {
			return err
		}
		toml := fmt.Sprintf("bindAddr = \"127.0.0.1\"\nbindPort = 7000\nproxyBindAddr = \"127.0.0.1\"\nauth.method = \"token\"\nauth.token = \"%s\"\n", hex.EncodeToString(secret[:]))
		if err = write(dir, "frps.toml", []byte(toml)); err != nil {
			return err
		}
	}
	return nil
}
