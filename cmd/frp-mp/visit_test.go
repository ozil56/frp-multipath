package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fatedier/frp/pkg/multipath"
)

func TestConcurrentAccessToSameTarget(t *testing.T) {
	for _, mode := range []struct {
		name          string
		relays, paths int
		useTCP        bool
		hideUDP       bool
	}{
		{name: "three-relays", relays: 3, paths: 6, useTCP: true},
		{name: "quic-only", relays: 1, paths: 1},
		{name: "tcp-only-available", relays: 1, paths: 1, useTCP: true, hideUDP: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			dir := t.TempDir()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			port := func() string {
				t.Helper()
				sock, err := net.Listen("tcp4", "127.0.0.1:0")
				check(err)
				defer sock.Close()
				return sock.Addr().String()
			}
			wait := func(reason string, ok func() bool) {
				t.Helper()
				until := time.Now().Add(10 * time.Second)
				for !ok() {
					if time.Now().After(until) {
						t.Fatal(reason)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			key := strings.Repeat("21ab", 16)
			relays := make([]multipath.Relay, 0, mode.relays)
			for i := 0; i < mode.relays; i++ {
				reserved, err := net.ListenPacket("udp4", "127.0.0.1:0")
				check(err)
				cfg := multipath.ServerConfig{Listen: reserved.LocalAddr().String(),
					Pairs: []multipath.EndpointPair{{Name: "desktop", Credential: key}}}
				check(reserved.Close())
				if mode.useTCP {
					cfg.TCPListen = port()
				}
				file := filepath.Join(t.TempDir(), "relay.json")
				data, err := json.Marshal(cfg)
				check(err)
				check(os.WriteFile(file, data, 0600))
				relay, err := multipath.Listen(ctx, file)
				check(err)
				defer relay.Close()
				udp := relay.Addr().String()
				if mode.hideUDP {
					unreachable, err := net.ListenPacket("udp4", "127.0.0.1:0")
					check(err)
					defer unreachable.Close()
					udp = unreachable.LocalAddr().String()
				}
				relays = append(relays, multipath.Relay{UDPAddress: udp, TCPAddress: cfg.TCPListen})
			}
			echo, err := net.Listen("tcp4", "127.0.0.1:0")
			check(err)
			defer echo.Close()
			go func() {
				for {
					conn, err := echo.Accept()
					if err != nil {
						return
					}
					go func() {
						defer conn.Close()
						_, _ = io.Copy(conn, conn)
					}()
				}
			}()
			udpAddr, err := net.ResolveUDPAddr("udp4", echo.Addr().String())
			check(err)
			udpEcho, err := net.ListenUDP("udp4", udpAddr)
			check(err)
			defer udpEcho.Close()
			go func() {
				buf := make([]byte, 2048)
				for {
					n, source, err := udpEcho.ReadFromUDP(buf)
					if err != nil {
						return
					}
					_, _ = udpEcho.WriteToUDP(buf[:n], source)
				}
			}()
			start := func(role, local string) liveTarget {
				t.Helper()
				targets, err := prepareConfig(ctx, filepath.Join(dir, "config.toml"), releaseConfig{
					Relays:  relays,
					Targets: []targetConfig{{Name: "desktop", Role: role, Local: local, Credential: key}},
				})
				check(err)
				check((&generation{targets: targets}).start(ctx))
				return targets[0]
			}
			_ = start("backend", echo.Addr().String())
			a, b := start("ingress", port()), start("ingress", port())
			connect := func(target liveTarget) net.Conn {
				t.Helper()
				conn, err := net.DialTimeout("tcp", target.config.Local, 2*time.Second)
				check(err)
				t.Cleanup(func() { conn.Close() })
				wait("target did not join all available paths", func() bool { return len(target.paths.Ready()) == mode.paths })
				return conn
			}
			exchange := func(conn net.Conn, want string) {
				t.Helper()
				check(conn.SetDeadline(time.Now().Add(4 * time.Second)))
				_, err := io.WriteString(conn, want)
				check(err)
				data := make([]byte, len(want))
				_, err = io.ReadFull(conn, data)
				check(err)
				if string(data) != want {
					t.Fatalf("echo = %q, want %q", data, want)
				}
			}

			datagrams := func(target liveTarget, want string) {
				t.Helper()
				conn, err := net.Dial("udp4", target.config.Local)
				check(err)
				defer conn.Close()
				buf := make([]byte, 2048)
				until := time.Now().Add(5 * time.Second)
				for time.Now().Before(until) {
					check(conn.SetDeadline(time.Now().Add(350 * time.Millisecond)))
					_, err = io.WriteString(conn, want)
					check(err)
					n, err := conn.Read(buf)
					if err == nil {
						if string(buf[:n]) != want {
							t.Fatalf("datagram routed to wrong visit: %q", buf[:n])
						}
						return
					}
				}
				t.Fatal("datagram was not forwarded")
			}
			a1, b1 := connect(a), connect(b)
			exchange(a1, "client A existing stream")
			exchange(b1, "client B independent stream")
			datagrams(a, "UDP A")
			datagrams(b, "UDP B")
			check(a1.Close())
			a2 := connect(a)
			exchange(a2, "client A opens a new TCP connection")
			exchange(b1, "client B stays connected while A reconnects")
			check(b1.Close())
			b2 := connect(b)
			exchange(b2, "client B reconnects")
			exchange(a2, "client A stays connected while B reconnects")
		})
	}
}
