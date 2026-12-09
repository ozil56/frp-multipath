//go:build windows

package main

import (
	"golang.org/x/sys/windows"
	"runtime"
	"sync"
	"unsafe"
)

var u32 = windows.NewLazySystemDLL("user32.dll")
var gdi = windows.NewLazySystemDLL("gdi32.dll")
var shell = windows.NewLazySystemDLL("shell32.dll")
var comctl = windows.NewLazySystemDLL("comctl32.dll")

func win(n string) *windows.LazyProc { return u32.NewProc(n) }
func wz(s string) *uint16            { p, _ := windows.UTF16PtrFromString(s); return p }

var constWide sync.Map

func waddr(s string) uintptr {
	p, _ := constWide.LoadOrStore(s, wz(s))
	return uintptr(unsafe.Pointer(p.(*uint16)))
}

type cls struct {
	size, style                   uint32
	proc                          uintptr
	a, b                          int32
	instance, icon, cursor, brush uintptr
	menu, class                   *uint16
	small                         uintptr
}
type wmsg struct {
	hw      uintptr
	msg     uint32
	wp, lp  uintptr
	at      uint32
	x, y    int32
	private uint32
}
type notification struct {
	size                uint32
	hw                  uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, mask         uint32
	info                [256]uint16
	version             uint32
	title               [64]uint16
	infoFlags           uint32
	guid                windows.GUID
	balloon             uintptr
}
type column struct {
	mask, fmt, width                        int32
	text                                    *uint16
	max, sub, image, order, min, def, ideal int32
}
type item struct {
	mask             uint32
	i, sub           int32
	state, stateMask uint32
	text             *uint16
	max, image       int32
	param            uintptr
	indent, group    int32
	cols             uint32
	pcols, pfmt      uintptr
	iGroup           int32
}

func note(cmd uintptr, n *notification) bool {
	r, _, _ := shell.NewProc("Shell_NotifyIconW").Call(cmd, uintptr(unsafe.Pointer(n)))
	return r != 0
}
func createTrayIcon(color [3]byte) uintptr {
	const n = 32
	var and [n * n / 8]byte
	var pix [n * n * 4]byte
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			d := (x-15)*(x-15) + (y-15)*(y-15)
			i := (y*n + x) * 4
			if d > 202 {
				and[y*4+x/8] |= byte(0x80 >> uint(x%8))
				continue
			}
			c := color
			if (x >= 7 && x <= 10 && y >= 17 && y <= 22) || (x >= 13 && x <= 16 && y >= 12 && y <= 22) || (x >= 19 && x <= 22 && y >= 8 && y <= 22) {
				c = [3]byte{255, 255, 255}
			}
			pix[i] = c[2]
			pix[i+1] = c[1]
			pix[i+2] = c[0]
			pix[i+3] = 255
		}
	}
	h, _, _ := win("CreateIcon").Call(0, n, n, 1, 32, uintptr(unsafe.Pointer(&and[0])), uintptr(unsafe.Pointer(&pix[0])))
	return h
}

func txt(h uintptr, s string) {
	p := wz(s)
	win("SetWindowTextW").Call(h, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
}
func font(height int, bold bool) uintptr {
	w := 400
	if bold {
		w = 600
	}
	h, _, _ := gdi.NewProc("CreateFontW").Call(uintptr(int64(-height)), 0, 0, 0, uintptr(w), 0, 0, 0, 1, 0, 0, 5, 0, waddr("Microsoft YaHei UI"))
	return h
}
func useFont(h, f uintptr) { win("SendMessageW").Call(h, 0x30, f, 1) }

func rows(h uintptr, data [][]string) {
	count, _, _ := win("SendMessageW").Call(h, 0x1004, 0, 0)
	rebuild := int(count) != len(data)
	win("SendMessageW").Call(h, 0xb, 0, 0)
	if rebuild {
		win("SendMessageW").Call(h, 0x1009, 0, 0)
	}
	for i, row := range data {
		for j, text := range row {
			v := item{mask: 1, i: int32(i), sub: int32(j), text: wz(text)}
			m := uintptr(0x1074)
			id := uintptr(i)
			if rebuild && j == 0 {
				m = 0x104d
				id = 0
			}
			win("SendMessageW").Call(h, m, id, uintptr(unsafe.Pointer(&v)))
		}
	}
	win("SendMessageW").Call(h, 0xb, 1, 0)
	win("InvalidateRect").Call(h, 0, 1)
}

func textOf(h uintptr) string {
	n, _, _ := win("GetWindowTextLengthW").Call(h)
	if n > 65536 {
		return ""
	}
	b := make([]uint16, n+1)
	win("GetWindowTextW").Call(h, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	return windows.UTF16ToString(b)
}
