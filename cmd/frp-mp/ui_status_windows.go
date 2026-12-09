//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
	"unsafe"
)

type panelPath struct {
	Relay, Endpoint, Transport    string
	Ready, WaitingForPeer         bool
	LastDialError, LastDisconnect struct{ Reason string }
}

type panelTarget struct {
	Name, Local, Phase string
	Traffic            struct{ TCPActive, UDPActive int }
	Paths              []panelPath
}

type panelSnapshot struct {
	At      time.Time
	PID     int
	Error   string
	Targets []panelTarget
}

type listNotice struct {
	header struct {
		window, id uintptr
		code       int32
	}
	row, sub           int32
	state, old, change uint32
}

func (p *endpointPanel) createStatus() {
	useFont(p.label("本机转发目标", 20, 64, 260, 28), p.titlefont)
	p.updated = p.label("", 328, 68, 350, 24)
	p.targetTable = p.statusList(panelTargets, 98, 117,
		[]string{"目标", "本机监听", "状态"}, []int{178, 190, 259})

	p.headline = p.control(panelBranchesTitle, "STATIC", "", 20, 228, 658, 30, 0x80, 0)
	useFont(p.headline, p.titlefont)
	p.table = p.statusList(0, 269, 166,
		[]string{"中继", "公网传输", "状态"}, []int{290, 115, 222})
	p.details = p.control(0, "EDIT", "", 20, 449, 658, 62, 0x200000|0x10000|4|0x800|0x40, 0x200)
}

func (p *endpointPanel) statusList(id, y, height int, headers []string, widths []int) uintptr {
	table := p.control(id, "SysListView32", "", 20, y, 658, height, 1|4|8|0x8000|0x10000, 0x200)
	win("SendMessageW").Call(table, 0x1036, 0x10020, 0x10020)
	for i, label := range headers {
		c := column{mask: 6, width: int32(p.d(widths[i])), text: wz(label)}
		win("SendMessageW").Call(table, 0x1061, uintptr(i), uintptr(unsafe.Pointer(&c)))
	}
	return table
}

func (p *endpointPanel) targetSelectionChanged(event *listNotice) {
	if p.fillingTargets || event.header.window != p.targetTable || event.header.code != -101 ||
		event.state&2 == 0 || event.old&2 != 0 {
		return
	}
	i := int(event.row)
	if i < 0 || i >= len(p.status.Targets) {
		return
	}
	p.selectedTarget = p.status.Targets[i].Name
	p.renderBranches(i)
}

func (p *endpointPanel) statusStale() bool {
	return p.statusErr != nil || time.Since(p.status.At) > 8*time.Second
}

func (t panelTarget) readyCount() int {
	count := 0
	for _, path := range t.Paths {
		if path.Ready {
			count++
		}
	}
	return count
}

func (t panelTarget) summary(stale bool) string {
	switch {
	case stale:
		return "状态已过期"
	case len(t.Paths) == 0:
		return "无分支"
	case t.Phase == "idle":
		return "待命"
	case t.Phase == "superseded":
		return "已被其他访问端接管"
	default:
		return fmt.Sprintf("%d / %d 条分支就绪", t.readyCount(), len(t.Paths))
	}
}

func (p *endpointPanel) renderBranches(index int) {
	title := "请选择转发目标"
	var paths [][]string
	var details []string
	switch {
	case index >= 0 && index < len(p.status.Targets):
		t := p.status.Targets[index]
		stale := p.statusStale()
		title = t.Name + " 的分支 · " + t.summary(stale)
		details = append(details, fmt.Sprintf("活动 TCP %d / UDP %d", t.Traffic.TCPActive, t.Traffic.UDPActive))
		for _, v := range t.Paths {
			state := "连接中"
			switch {
			case stale:
				state = "历史快照"
			case t.Phase == "idle":
				state = "待命"
			case t.Phase == "superseded":
				state = "已被接管"
			case v.Ready:
				state = "已就绪"
			case v.WaitingForPeer:
				state = "等待配对"
			}
			transport := strings.ToUpper(v.Transport)
			if transport == "TCP" {
				transport = "TCP/TLS"
			}
			address := v.Endpoint
			if address == "" {
				address = v.Relay
			}
			label := address
			if _, named := p.namedRelays[v.Relay]; named {
				label = v.Relay
			}
			paths = append(paths, []string{label, transport, state})
			if !v.Ready && !v.WaitingForPeer && t.Phase != "idle" {
				reason := v.LastDialError.Reason
				if reason == "" {
					reason = v.LastDisconnect.Reason
				}
				if reason != "" {
					details = append(details, address+" · "+transport+"  "+reason)
				}
			}
		}
	case p.status.At.IsZero():
		title = "等候转发进程报告状态"
	}
	if p.statusErr != nil && !os.IsNotExist(p.statusErr) {
		details = append([]string{"无法读取状态：" + p.statusErr.Error()}, details...)
	} else if p.status.Error != "" {
		details = append([]string{p.status.Error}, details...)
	}
	txt(p.headline, title)
	rows(p.table, paths)
	message := strings.Join(details, "\r\n")
	if message != textOf(p.details) {
		txt(p.details, message)
	}
}

func (p *endpointPanel) refreshRelayNames() {
	info, err := os.Stat(p.file)
	if err != nil {
		return
	}
	if previous := p.relayConfigInfo; previous != nil && os.SameFile(previous, info) &&
		previous.Size() == info.Size() && previous.ModTime().Equal(info.ModTime()) {
		return
	}
	cfg, _, err := readPanelConfig(p.file)
	if err != nil {
		return
	}
	names := make(map[string]struct{}, len(cfg.Relays))
	for _, relay := range cfg.Relays {
		if relay.Name != "" {
			names[relay.Name] = struct{}{}
		}
	}
	p.namedRelays = names
	p.relayConfigInfo = info
}

func (p *endpointPanel) refreshStatus() {
	if p.targetTable == 0 {
		return
	}
	p.refreshRelayNames()
	var snap panelSnapshot
	ctx, cancel := context.WithTimeout(context.Background(), 160*time.Millisecond)
	p.statusErr = readStatus(ctx, p.file, &snap)
	cancel()
	if p.statusErr == nil {
		p.status = snap
	}
	stale := p.statusStale()
	selected := -1
	ready, total, idle := 0, 0, 0
	targets := make([][]string, 0, len(p.status.Targets))
	for i, t := range p.status.Targets {
		targets = append(targets, []string{t.Name, t.Local, t.summary(stale)})
		if t.Name == p.selectedTarget {
			selected = i
		}
		total += len(t.Paths)
		if t.Phase == "idle" {
			idle += len(t.Paths)
		} else {
			ready += t.readyCount()
		}
	}
	if selected < 0 && len(targets) != 0 {
		selected = 0
		p.selectedTarget = p.status.Targets[0].Name
	}
	p.fillingTargets = true
	rows(p.targetTable, targets)
	current, _, _ := win("SendMessageW").Call(p.targetTable, 0x100c, ^uintptr(0), 2)
	if selected >= 0 && int32(current) != int32(selected) {
		clear := item{stateMask: 3}
		win("SendMessageW").Call(p.targetTable, 0x102b, ^uintptr(0), uintptr(unsafe.Pointer(&clear)))
		focus := item{state: 3, stateMask: 3}
		win("SendMessageW").Call(p.targetTable, 0x102b, uintptr(selected), uintptr(unsafe.Pointer(&focus)))
		win("SendMessageW").Call(p.targetTable, 0x1013, uintptr(selected), 0)
	}
	p.fillingTargets = false
	p.renderBranches(selected)

	updated := "配置文件：" + p.file
	if !p.status.At.IsZero() {
		updated = fmt.Sprintf("更新于 %s", p.status.At.Local().Format("15:04:05"))
	}
	txt(p.updated, updated)
	tray, color := fmt.Sprintf("%d / %d 条分支就绪", ready, total-idle), 1
	switch {
	case p.statusErr != nil && p.status.At.IsZero():
		tray, color = "等候转发进程报告状态", 2
	case stale:
		tray, color = "转发状态已过期", 2
	case p.status.Error != "":
		tray = "配置加载遇到问题"
	case total == idle && idle > 0:
		tray, color = "待命 · 等待本地连接", 2
	case total > idle && total-idle == ready:
		color = 0
	}
	if idle > 0 && total > idle && !stale && p.status.Error == "" {
		tray += fmt.Sprintf(" · %d 条待命", idle)
	}
	p.notifyTray(color, tray)
}
