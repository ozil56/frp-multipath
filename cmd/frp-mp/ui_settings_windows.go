//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/fatedier/frp/pkg/multipath"
)

func (p *endpointPanel) createEditor() {
	useFont(p.label("中继服务器", 20, 65, 340, 35), p.titlefont)
	p.control(panelList, "LISTBOX", "", 20, 111, 228, 202, 0x10000|0x200000|0x100|1, 0x200)
	p.button(panelAdd, "添加中继", 20, 324, 108)
	p.button(panelDelete, "移除所选", 139, 324, 109)
	fields := []struct {
		id    int
		label string
	}{{panelName, "显示名称"}, {panelQUIC, "QUIC 地址（主机:端口）"},
		{panelTCP, "TCP/TLS 地址（可留空）"}, {panelSAN, "服务器证书名称（仅 CA 模式使用）"}}
	for i, v := range fields {
		y := 102 + i*60
		p.label(v.label, 270, y, 402, 23)
		p.control(v.id, "EDIT", "", 270, y+24, 407, 27, 0x10000|0x80, 0x200)
	}
	p.certInfo = p.label("", 20, 370, 653, 40)
	p.feedback = p.label("", 20, 413, 650, 49)
	p.button(panelReload, "重新载入", 423, 465, 115)
	p.button(panelSave, "保存设置", 549, 465, 128)
}
func (p *endpointPanel) loadEditor() {
	cfg, raw, err := readPanelConfig(p.file)
	firstRun := os.IsNotExist(err)
	if firstRun {
		example := strings.TrimSuffix(p.file, filepath.Ext(p.file)) + ".example" + filepath.Ext(p.file)
		if !isTOML(p.file) {
			example = filepath.Join(filepath.Dir(p.file), "config.example.json")
		}
		cfg, _, err = readPanelConfig(example)
		if os.IsNotExist(err) {
			role, local := "ingress", "127.0.0.1:16386"
			if exe, e := os.Executable(); e == nil && strings.HasPrefix(strings.ToLower(filepath.Base(exe)), "frpc") {
				role, local = "backend", "127.0.0.1:3389"
			}
			cfg = releaseConfig{Version: 1, Relays: []multipath.Relay{{}},
				Targets: []targetConfig{{Name: "desktop", Role: role, Local: local}}}
			err = nil
		}
	}
	p.cfg, p.initial = cfg, raw
	p.canEdit = err == nil
	p.dirty = false
	if err == nil {
		txt(p.certInfo, fmt.Sprintf("转发目标 %d 个\r\n%s", len(cfg.Targets), p.file))
		txt(p.feedback, "")
		if firstRun {
			txt(p.feedback, "填写中继设置前，请先在配置中填写目标的共享密钥。")
		}
	} else {
		txt(p.certInfo, p.file)
		txt(p.feedback, "无法载入配置："+err.Error())
	}
	on := uintptr(0)
	if p.canEdit {
		on = 1
	}
	for _, id := range []int{panelSave, panelAdd, panelList} {
		win("EnableWindow").Call(p.controls[id], on)
	}
	p.fill(0)
}
func (p *endpointPanel) stash() {
	if p.selected < 0 || p.selected >= len(p.cfg.Relays) {
		return
	}
	r := &p.cfg.Relays[p.selected]
	r.Name = strings.TrimSpace(textOf(p.controls[panelName]))
	r.Address = strings.TrimSpace(textOf(p.controls[panelQUIC]))
	r.TCPAddress = strings.TrimSpace(textOf(p.controls[panelTCP]))
	r.ServerName = strings.TrimSpace(textOf(p.controls[panelSAN]))
}
func (p *endpointPanel) fill(sel int) {
	p.filling = true
	defer func() { p.filling = false }()
	list := p.controls[panelList]
	win("SendMessageW").Call(list, 0x184, 0, 0)
	for _, r := range p.cfg.Relays {
		title := r.Name
		if title == "" {
			title = "新中继"
		}
		s := wz(title)
		win("SendMessageW").Call(list, 0x180, 0, uintptr(unsafe.Pointer(s)))
		runtime.KeepAlive(s)
	}
	if sel >= len(p.cfg.Relays) {
		sel = len(p.cfg.Relays) - 1
	}
	p.selected = sel
	var r multipath.Relay
	on := uintptr(0)
	if sel >= 0 {
		r = p.cfg.Relays[sel]
		win("SendMessageW").Call(list, 0x186, uintptr(sel), 0)
		if p.canEdit {
			on = 1
		}
	}
	for i, s := range []string{r.Name, r.Address, r.TCPAddress, r.ServerName} {
		h := p.controls[[]int{panelName, panelQUIC, panelTCP, panelSAN}[i]]
		txt(h, s)
		win("EnableWindow").Call(h, on)
	}
	win("EnableWindow").Call(p.controls[panelDelete], on)
}
func (p *endpointPanel) editorCommand(id, code int) {
	if !p.editing || p.filling {
		return
	}
	if id == panelReload {
		if p.discard() {
			p.loadEditor()
		}
		return
	}
	if !p.canEdit {
		return
	}
	switch id {
	case panelName, panelQUIC, panelTCP, panelSAN:
		if code == 0x300 {
			p.dirty = true
		}
	case panelList:
		if code == 1 {
			v, _, _ := win("SendMessageW").Call(p.controls[panelList], 0x188, 0, 0)
			p.stash()
			p.fill(int(int32(v)))
		}
	case panelAdd:
		p.stash()
		p.cfg.Relays = append(p.cfg.Relays, multipath.Relay{})
		p.dirty = true
		p.fill(len(p.cfg.Relays) - 1)
		win("SetFocus").Call(p.controls[panelName])
	case panelDelete:
		if p.selected >= 0 {
			p.cfg.Relays = append(p.cfg.Relays[:p.selected], p.cfg.Relays[p.selected+1:]...)
			p.dirty = true
			p.fill(p.selected)
		}
	case panelSave:
		p.stash()
		if err := savePanelConfig(p.file, p.initial, p.cfg); err != nil {
			txt(p.feedback, err.Error())
			return
		}
		sel := p.selected
		p.loadEditor()
		if p.canEdit {
			p.fill(sel)
			txt(p.feedback, "设置已保存。可在「连接状态」查看各分支。")
		}
	}
}
