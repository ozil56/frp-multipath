//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/fatedier/frp/pkg/multipath"
	"golang.org/x/sys/windows"
)

func TestNativeRelayPanel(t *testing.T) {
	root := t.TempDir()
	cfg := releaseConfig{Version: 1, CAFile: "certs/ca.pem", Relays: []multipath.Relay{
		{Name: "第一台", Address: "127.0.0.1:7001", ServerName: "one.test"},
	}, Targets: []targetConfig{
		{Name: "桌面", Role: "ingress", Local: "127.0.0.1:16386", CertFile: "certs/home.pem", KeyFile: "certs/home.key"},
		{Name: "办公室", Role: "ingress", Local: "127.0.0.1:16387", CertFile: "certs/office.pem", KeyFile: "certs/office.key"},
	}}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "config.example.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	status := fmt.Sprintf(`{"at":%q,"pid":123,"targets":[{"name":"桌面","role":"ingress","local":"127.0.0.1:16386","paths":[{"name":"第一台","relay":"第一台","endpoint":"198.51.100.5:6500","transport":"quic","ready":true,"datagramRx":6},{"name":"第一台/tcp","relay":"第一台","endpoint":"198.51.100.6:6501","transport":"tcp","ready":false,"lastDialError":{"reason":"test offline"}}],"traffic":{"tcpActive":1,"udpActive":2}},{"name":"办公室","role":"ingress","local":"127.0.0.1:16387","phase":"idle","paths":[{"name":"第二台","relay":"第二台","endpoint":"203.0.113.7:6502","transport":"quic","ready":false}]}]}`, time.Now().UTC().Format(time.RFC3339Nano))
	p := endpointPanel{file: filepath.Join(root, "config.json")}
	stop, err := serveStatus(context.Background(), p.file, func(w io.Writer) { _, _ = io.WriteString(w, status+"\n") })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	var failure error
	p.testReady = func(z *endpointPanel) {
		failure = exercisePanel(z, cfg)
		// Exit through the same WM_COMMAND used by the native tray menu.
		z.dirty = false
		win("PostMessageW").Call(z.hw, 0x111, panelQuit, 0)
	}
	if err := p.run(); err != nil {
		t.Fatal(err)
	}
	if failure != nil {
		t.Fatal(failure)
	}
	if p.trayAdded {
		t.Fatal("notification area entry survived exit")
	}
}

func exercisePanel(p *endpointPanel, initial releaseConfig) error {
	command := func(id int) { win("SendMessageW").Call(p.hw, 0x111, uintptr(id), 0) }
	if !p.trayAdded {
		return errors.New("Explorer did not register the notification icon")
	}
	count, _, _ := win("SendMessageW").Call(p.table, 0x1004, 0, 0)
	if count != 2 || !strings.Contains(textOf(p.headline), "1 / 2") || !strings.Contains(textOf(p.details), "test offline") {
		return fmt.Errorf("live status table: %d %s %s", count, textOf(p.headline), textOf(p.details))
	}
	header, _, _ := win("SendMessageW").Call(p.table, 0x101f, 0, 0)
	if columns, _, _ := win("SendMessageW").Call(header, 0x1200, 0, 0); columns != 3 {
		return fmt.Errorf("live status panel has %d columns, expected 3", columns)
	}
	relayCell := func(i int) string {
		var buffer [80]uint16
		row := item{sub: 0, text: &buffer[0], max: int32(len(buffer))}
		win("SendMessageW").Call(p.table, 0x1073, uintptr(i), uintptr(unsafe.Pointer(&row)))
		return windows.UTF16ToString(buffer[:])
	}
	for i, expected := range []string{"198.51.100.5:6500", "198.51.100.6:6501"} {
		if got := relayCell(i); got != expected {
			return fmt.Errorf("relay row %d shows %q, expected %q", i, got, expected)
		}
	}
	configPath := p.file
	p.file = filepath.Join(filepath.Dir(configPath), "frpc-access.toml")
	for _, fixture := range []struct {
		toml string
		want [2]string
	}{
		{"[[relays]]\nname = \"第一台\"\nendpoint = \"one.test:6500\"\n", [2]string{"第一台", "第一台"}},
		{"[[relays]]\nendpoint = \"one.test:6500\"\n", [2]string{"198.51.100.5:6500", "198.51.100.6:6501"}},
	} {
		if err := os.WriteFile(p.file, []byte(fixture.toml), 0600); err != nil {
			return err
		}
		p.refreshRelayNames()
		p.renderBranches(0)
		for i, expected := range fixture.want {
			if got := relayCell(i); got != expected {
				return fmt.Errorf("relay row %d shows %q, expected %q", i, got, expected)
			}
		}
	}
	p.file = configPath
	if targets, _, _ := win("SendMessageW").Call(p.targetTable, 0x1004, 0, 0); targets != 2 {
		return fmt.Errorf("expected two selectable forwarding targets, got %d", targets)
	}
	// Drive the native control so its LVN_ITEMCHANGED notification takes
	// the same path as a mouse click or keyboard selection.
	second := item{state: 3, stateMask: 3}
	win("SendMessageW").Call(p.targetTable, 0x102b, 1, uintptr(unsafe.Pointer(&second)))
	checkOffice := func() error {
		count, _, _ := win("SendMessageW").Call(p.table, 0x1004, 0, 0)
		if count != 1 || relayCell(0) != "203.0.113.7:6502" ||
			!strings.Contains(textOf(p.headline), "办公室") || strings.Contains(textOf(p.details), "test offline") {
			return fmt.Errorf("office selection did not filter paths and diagnostics: %d %s", count, textOf(p.headline))
		}
		return nil
	}
	if err := checkOffice(); err != nil {
		return err
	}
	p.refreshStatus()
	if err := checkOffice(); err != nil {
		return fmt.Errorf("refresh did not retain target selection: %w", err)
	}
	win("SendMessageW").Call(p.hw, 0x10, 0, 0)
	visible, _, _ := win("IsWindowVisible").Call(p.hw)
	if visible != 0 {
		return errors.New("closing window failed to hide to tray")
	}
	win("SendMessageW").Call(p.hw, panelTrayEvent, 0, 0x202)
	if v, _, _ := win("IsWindowVisible").Call(p.hw); v == 0 {
		return errors.New("tray activation did not open panel")
	}
	if err := checkPanelMenu(p); err != nil {
		return err
	}
	win("SendMessageW").Call(p.hw, 0x10, 0, 0)
	if err := runPanel(p.file); err != nil {
		return fmt.Errorf("second launch: %w", err)
	}
	var queued wmsg
	if found, _, _ := win("PeekMessageW").Call(uintptr(unsafe.Pointer(&queued)), p.hw, panelShow, panelShow, 1); found == 0 {
		return errors.New("second launch did not notify the existing panel")
	}
	win("DispatchMessageW").Call(uintptr(unsafe.Pointer(&queued)))
	if v, _, _ := win("IsWindowVisible").Call(p.hw); v == 0 {
		return errors.New("second launch left panel hidden")
	}
	command(panelSettings)
	if !p.canEdit || textOf(p.controls[panelQUIC]) != initial.Relays[0].Address {
		return errors.New("first-run template did not load")
	}
	command(panelAdd)
	txt(p.controls[panelName], "第二台")
	txt(p.controls[panelQUIC], "127.0.0.1:7002")
	txt(p.controls[panelTCP], "127.0.0.1:7012")
	txt(p.controls[panelSAN], "two.test")
	command(panelSave)
	saved, original, err := readPanelConfig(p.file)
	if err != nil || len(saved.Relays) != 2 || saved.Relays[1].TCPAddress != "127.0.0.1:7012" || !reflect.DeepEqual(saved.Targets, initial.Targets) || saved.CAFile != initial.CAFile {
		return fmt.Errorf("GUI add or template preservation failed: %v %s", err, textOf(p.feedback))
	}
	txt(p.controls[panelTCP], "")
	txt(p.controls[panelName], "更新名称")
	command(panelSave)
	saved, _, err = readPanelConfig(p.file)
	if err != nil || saved.Relays[1].TCPAddress != "" || saved.Relays[1].Name != "更新名称" {
		return errors.New("row edit failed")
	}
	command(panelDelete)
	command(panelSave)
	saved, original, err = readPanelConfig(p.file)
	if err != nil || !reflect.DeepEqual(saved, initial) {
		return errors.New("deleting selected row changed another field")
	}
	txt(p.controls[panelQUIC], "bad address")
	command(panelSave)
	b, _ := os.ReadFile(p.file)
	if !bytes.Equal(b, original) || !strings.Contains(textOf(p.feedback), "无效") {
		return errors.New("invalid address accepted")
	}
	external := append(append([]byte(nil), original...), ' ')
	if err = os.WriteFile(p.file, external, 0600); err != nil {
		return err
	}
	txt(p.controls[panelQUIC], "127.0.0.1:9555")
	command(panelSave)
	b, _ = os.ReadFile(p.file)
	if !bytes.Equal(b, external) || !strings.Contains(textOf(p.feedback), "其他窗口") {
		return errors.New("conflicting external save overwritten")
	}
	return nil
}

// Inspect the actual popup created by the notification area's right-click
// callback. Only inspect the popup owned by this window's OS thread.
func checkPanelMenu(p *endpointPanel) error {
	tid, _, _ := win("GetWindowThreadProcessId").Call(p.hw, 0)
	checked := make(chan bool, 1)
	go func() {
		end := time.Now().Add(2 * time.Second)
		for time.Now().Before(end) {
			var last uintptr
			for {
				h, _, _ := win("FindWindowExW").Call(0, last, waddr("#32768"), 0)
				if h == 0 {
					break
				}
				last = h
				owner, _, _ := win("GetWindowThreadProcessId").Call(h, 0)
				if owner != tid {
					continue
				}
				menu, _, _ := win("SendMessageW").Call(h, 0x1e1, 0, 0)
				if menu == 0 {
					continue
				}
				a, _, _ := win("GetMenuItemID").Call(menu, 0)
				b, _, _ := win("GetMenuItemID").Call(menu, 1)
				c, _, _ := win("GetMenuItemID").Call(menu, 3)
				win("PostMessageW").Call(p.hw, 0x1f, 0, 0)
				checked <- a == panelStatus && b == panelSettings && c == panelQuit
				return
			}
			time.Sleep(12 * time.Millisecond)
		}
		win("PostMessageW").Call(p.hw, 0x1f, 0, 0)
		checked <- false
	}()
	win("SendMessageW").Call(p.hw, panelTrayEvent, 0, 0x7b)
	if !<-checked {
		return errors.New("did not observe the status/settings/exit commands in the tray popup")
	}
	return nil
}
