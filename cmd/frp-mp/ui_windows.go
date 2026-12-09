//go:build windows

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	panelStatus = 2201 + iota
	panelSettings
	panelQuit
	panelList
	panelAdd
	panelDelete
	panelSave
	panelReload
	panelName
	panelQUIC
	panelTCP
	panelSAN
	panelTargets
	panelBranchesTitle
	panelTrayEvent = 0x8000 + 61
	panelShow      = 0x8000 + 62
)

type endpointPanel struct {
	file                                                  string
	hw, inst, regfont, titlefont                          uintptr
	scale                                                 int
	taskbar                                               uintptr
	icons                                                 [3]uintptr
	trayAdded                                             bool
	tip                                                   string
	controls                                              map[int]uintptr
	statusPage, settingsPage                              []uintptr
	group                                                 *[]uintptr
	headline, table, details, updated, feedback, certInfo uintptr
	targetTable                                           uintptr
	status                                                panelSnapshot
	statusErr                                             error
	relayConfigInfo                                       os.FileInfo
	namedRelays                                           map[string]struct{}
	selectedTarget                                        string
	fillingTargets                                        bool
	cfg                                                   releaseConfig
	initial                                               []byte
	selected                                              int
	editing, dirty, filling, canEdit                      bool
	// The native window test drives actual controls after creating the window.
	testReady func(*endpointPanel)
}

func runPanel(configPath string) error { return (&endpointPanel{file: configPath}).run() }

func showStartError(err error) {
	msg := wz(err.Error())
	win("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), waddr("FRP 多中继连接"), 0x10)
	runtime.KeepAlive(msg)
}

func (p *endpointPanel) d(v int) uintptr { return uintptr(v * p.scale / 96) }

func (p *endpointPanel) control(id int, class, value string, x, y, w, h int, style, ex uintptr) uintptr {
	s := wz(value)
	hwnd, _, _ := win("CreateWindowExW").Call(ex, waddr(class), uintptr(unsafe.Pointer(s)), 0x50000000|style,
		p.d(x), p.d(y), p.d(w), p.d(h), p.hw, uintptr(id), p.inst, 0)
	runtime.KeepAlive(s)
	useFont(hwnd, p.regfont)
	if p.group != nil {
		*p.group = append(*p.group, hwnd)
	}
	if id != 0 {
		p.controls[id] = hwnd
	}
	return hwnd
}
func (p *endpointPanel) button(id int, title string, x, y, w int) uintptr {
	return p.control(id, "BUTTON", title, x, y, w, 30, 0x10000, 0)
}
func (p *endpointPanel) label(s string, x, y, w, h int) uintptr {
	return p.control(0, "STATIC", s, x, y, w, h, 0x80, 0)
}
func (p *endpointPanel) create() {
	p.controls = make(map[int]uintptr)
	p.regfont = font(int(p.d(15)), false)
	p.titlefont = font(int(p.d(23)), true)
	useFont(p.label("FRP 多中继连接", 18, 13, 305, 37), p.titlefont)
	p.button(panelStatus, "连接状态", 438, 15, 116)
	p.button(panelSettings, "连接设置", 563, 15, 116)
	p.group = &p.statusPage
	p.createStatus()
	p.group = &p.settingsPage
	p.createEditor()
	p.group = nil
	p.page(false)
}
func (p *endpointPanel) page(settings bool) {
	if settings && (!p.canEdit || !p.dirty) {
		p.loadEditor()
	}
	p.editing = settings
	for _, section := range []struct {
		controls []uintptr
		visible  bool
	}{{p.statusPage, !settings}, {p.settingsPage, settings}} {
		cmd := uintptr(0)
		if section.visible {
			cmd = 5
		}
		for _, h := range section.controls {
			win("ShowWindow").Call(h, cmd)
		}
	}
	p.refreshStatus()
}
func (p *endpointPanel) show() {
	if p.testReady != nil {
		win("ShowWindow").Call(p.hw, 4)
		return
	}
	win("ShowWindow").Call(p.hw, 9)
	win("SetForegroundWindow").Call(p.hw)
}
func (p *endpointPanel) notifyTray(index int, summary string) {
	n := notification{hw: p.hw, id: 1, flags: 1 | 2 | 4 | 128, callback: panelTrayEvent, icon: p.icons[index]}
	n.size = uint32(unsafe.Sizeof(n))
	tip, _ := windows.UTF16FromString("FRP 多中继 · " + summary)
	copy(n.tip[:127], tip)
	if !p.trayAdded {
		if note(0, &n) {
			p.trayAdded = true
			n.version = 4
			note(4, &n)
		}
	} else if p.tip != summary && !note(1, &n) {
		p.trayAdded = false
	}
	p.tip = summary
}
func (p *endpointPanel) hide() {
	if p.trayAdded {
		win("ShowWindow").Call(p.hw, 0)
	} else {
		p.exit()
	}
}
func (p *endpointPanel) discard() bool {
	if !p.dirty {
		return true
	}
	answer, _, _ := win("MessageBoxW").Call(p.hw, waddr("放弃尚未保存的中继设置？"), waddr("FRP 多中继连接"), 0x124)
	return answer == 6
}
func (p *endpointPanel) exit() {
	if p.discard() {
		win("DestroyWindow").Call(p.hw)
	}
}
func (p *endpointPanel) popup(wp uintptr) {
	menu, _, _ := win("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer win("DestroyMenu").Call(menu)
	win("AppendMenuW").Call(menu, 0, panelStatus, waddr("显示连接状态"))
	win("AppendMenuW").Call(menu, 0, panelSettings, waddr("连接设置…"))
	win("AppendMenuW").Call(menu, 0x800, 0, 0)
	win("AppendMenuW").Call(menu, 0, panelQuit, waddr("退出程序"))
	x, y := int32(int16(wp)), int32(int16(wp>>16))
	if wp == 0 || (x == -1 && y == -1) {
		var pt [2]int32
		win("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
		x, y = pt[0], pt[1]
	}
	win("SetForegroundWindow").Call(p.hw)
	id, _, _ := win("TrackPopupMenuEx").Call(menu, 0x100|0x80|2, uintptr(x), uintptr(y), p.hw, 0)
	win("PostMessageW").Call(p.hw, 0, 0, 0)
	if id != 0 {
		p.command(int(id), 0)
	}
}
func (p *endpointPanel) command(id, code int) {
	switch id {
	case panelStatus, panelSettings:
		p.page(id == panelSettings)
		p.show()
	case panelQuit:
		p.exit()
	default:
		p.editorCommand(id, code)
	}
}
func (p *endpointPanel) proc(h, m, wp, lp uintptr) uintptr {
	if p.hw == 0 {
		p.hw = h
	}
	if m == p.taskbar && p.taskbar != 0 {
		p.trayAdded = false
		p.refreshStatus()
		return 0
	}
	switch m {
	case panelTrayEvent:
		switch uint16(lp) {
		case 0x202, 0x203, 0x400, 0x401:
			p.show()
		case 0x205, 0x7b:
			p.popup(wp)
		}
		return 0
	case panelShow:
		p.show()
		return 0
	case 0x111:
		p.command(int(wp&65535), int((wp>>16)&65535))
		return 0
	case 0x4e:
		if lp != 0 {
			p.targetSelectionChanged((*listNotice)(unsafe.Pointer(lp)))
		}
		return 0
	case 0x113:
		p.refreshStatus()
		return 0
	case 0x10:
		p.hide()
		return 0
	case 0x11:
		return 1
	case 0x16:
		if wp != 0 {
			win("DestroyWindow").Call(h)
		}
		return 0
	case 2:
		if p.trayAdded {
			n := notification{hw: h, id: 1}
			n.size = uint32(unsafe.Sizeof(n))
			note(2, &n)
			p.trayAdded = false
		}
		win("PostQuitMessage").Call(0)
		return 0
	}
	v, _, _ := win("DefWindowProcW").Call(h, m, wp, lp)
	return v
}
func (p *endpointPanel) run() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	file, err := filepath.Abs(p.file)
	if err != nil {
		return err
	}
	p.file = file
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(file))))
	class := fmt.Sprintf("FRPMultiRoutePanel-%x", sum[:12])
	lock, err := windows.CreateMutex(nil, false, wz("Local\\"+class))
	if lock != 0 {
		defer windows.CloseHandle(lock)
	}
	if err == windows.ERROR_ALREADY_EXISTS {
		for i := 0; i < 20; i++ {
			h, _, _ := win("FindWindowW").Call(waddr(class), 0)
			if h != 0 {
				win("PostMessageW").Call(h, panelShow, 0, 0)
				return nil
			}
			time.Sleep(50 * time.Millisecond)
		}
		return fmt.Errorf("连接面板正在打开")
	}
	if err != nil {
		return err
	}
	if f := win("SetThreadDpiAwarenessContext"); f.Find() == nil {
		f.Call(^uintptr(3))
	}
	p.scale = 96
	if f := win("GetDpiForSystem"); f.Find() == nil {
		v, _, _ := f.Call()
		if v >= 96 && v <= 480 {
			p.scale = int(v)
		}
	}
	var wa [4]int32
	if ok, _, _ := win("SystemParametersInfoW").Call(0x30, 0, uintptr(unsafe.Pointer(&wa[0])), 0); ok != 0 {
		for p.scale > 64 && (int(p.d(716)) > int(wa[2]-wa[0]) || int(p.d(568)) > int(wa[3]-wa[1])) {
			p.scale -= 4
		}
	}
	p.inst, _, _ = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	p.taskbar, _, _ = win("RegisterWindowMessageW").Call(waddr("TaskbarCreated"))
	p.icons = [3]uintptr{createTrayIcon([3]byte{14, 116, 102}), createTrayIcon([3]byte{190, 112, 21}), createTrayIcon([3]byte{90, 103, 120})}
	defer func() {
		for _, icon := range p.icons {
			win("DestroyIcon").Call(icon)
		}
	}()
	init := struct{ Size, Classes uint32 }{8, 1}
	comctl.NewProc("InitCommonControlsEx").Call(uintptr(unsafe.Pointer(&init)))
	cur, _, _ := win("LoadCursorW").Call(0, 32512)
	cn := wz(class)
	wc := cls{proc: syscall.NewCallback(p.proc), instance: p.inst, icon: p.icons[0], small: p.icons[0], cursor: cur, brush: 16, class: cn}
	wc.size = uint32(unsafe.Sizeof(wc))
	if n, _, err := win("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc))); n == 0 {
		return err
	}
	defer win("UnregisterClassW").Call(uintptr(unsafe.Pointer(cn)), p.inst)
	p.hw, _, err = win("CreateWindowExW").Call(0x10000, uintptr(unsafe.Pointer(cn)), waddr("FRP 多中继连接"), 0x00ca0000,
		0x80000000, 0x80000000, p.d(716), p.d(568), 0, 0, p.inst, 0)
	if p.hw == 0 {
		return err
	}
	p.create()
	defer gdi.NewProc("DeleteObject").Call(p.regfont)
	defer gdi.NewProc("DeleteObject").Call(p.titlefont)
	win("SetTimer").Call(p.hw, 1, 1250, 0)
	p.show()
	if p.testReady != nil {
		p.testReady(p)
	}
	var msg wmsg
	for {
		v, _, err := win("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(v) == -1 {
			return err
		}
		if v == 0 {
			return nil
		}
		if handled, _, _ := win("IsDialogMessageW").Call(p.hw, uintptr(unsafe.Pointer(&msg))); handled == 0 {
			win("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
			win("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
}
