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

type panelSnapshot struct {
	At      time.Time
	PID     int
	Error   string
	Targets []struct {
		Name, Role, Local, Phase string
		Traffic                  struct{ TCPActive, UDPActive int }
		Paths                    []struct {
			Name, Relay, Transport                                     string
			Ready, WaitingForPeer                                      bool
			ReliableTx, ReliableRx, DatagramTx, DatagramRx, Reconnects uint64
			LastDialError, LastDisconnect                              struct{ Reason string }
		}
	}
}

func (p *endpointPanel) createStatus() {
	p.headline = p.label("", 20, 64, 656, 33)
	useFont(p.headline, p.titlefont)
	p.updated = p.label("", 20, 103, 656, 24)
	p.table = p.control(0, "SysListView32", "", 20, 136, 658, 221, 1|4|8|0x8000|0x10000, 0x200)
	win("SendMessageW").Call(p.table, 0x1036, 0x10020, 0x10020)
	headers := []string{"目标", "中继", "公网传输", "状态", "流帧 收 / 发", "数据报 收 / 发", "重连"}
	widths := []int{94, 83, 77, 72, 123, 124, 50}
	for i, s := range headers {
		c := column{mask: 6, width: int32(p.d(widths[i])), text: wz(s)}
		win("SendMessageW").Call(p.table, 0x1061, uintptr(i), uintptr(unsafe.Pointer(&c)))
	}
	p.label("本机转发目标", 20, 374, 300, 23)
	p.details = p.control(0, "EDIT", "", 20, 402, 658, 96, 0x200000|0x10000|4|0x800|0x40, 0x200)
}

func (p *endpointPanel) refreshStatus() {
	if p.headline == 0 {
		return
	}
	var snap panelSnapshot
	ctx, cancel := context.WithTimeout(context.Background(), 160*time.Millisecond)
	err := readStatus(ctx, p.file, &snap)
	cancel()
	head := "等候转发进程报告状态"
	color := 2
	var list [][]string
	var notes []string
	updated := "配置文件：" + p.file
	if err != nil && !os.IsNotExist(err) {
		notes = append(notes, "无法读取状态："+err.Error())
	}
	if err == nil {
		ready, total, idle := 0, 0, 0
		old := snap.At.IsZero() || time.Since(snap.At) > 8*time.Second
		for _, t := range snap.Targets {
			role := t.Role
			switch t.Role {
			case "ingress":
				role = "访问端"
			case "backend":
				role = "服务端"
			}
			notes = append(notes, fmt.Sprintf("%s · %s  %s   活动 TCP %d / UDP %d", t.Name, role, t.Local, t.Traffic.TCPActive, t.Traffic.UDPActive))
			for _, v := range t.Paths {
				total++
				status := "连接中"
				if t.Phase == "idle" {
					idle++
					status = "待命"
				} else if v.Ready {
					ready++
					status = "已就绪"
				} else if v.WaitingForPeer {
					status = "等待配对"
				}
				if old {
					status = "历史快照"
				}
				transport := strings.ToUpper(v.Transport)
				if transport == "TCP" {
					transport = "TCP/TLS"
				}
				list = append(list, []string{t.Name, v.Relay, transport, status, fmt.Sprintf("%d / %d", v.ReliableRx, v.ReliableTx),
					fmt.Sprintf("%d / %d", v.DatagramRx, v.DatagramTx), fmt.Sprint(v.Reconnects)})
				if !v.Ready && !v.WaitingForPeer && t.Phase != "idle" {
					reason := v.LastDialError.Reason
					if reason == "" {
						reason = v.LastDisconnect.Reason
					}
					if reason != "" {
						notes = append(notes, t.Name+" · "+v.Relay+" "+transport+"  "+reason)
					}
				}
			}
		}
		head = fmt.Sprintf("%d / %d 条分支就绪", ready, total)
		color = 1
		if idle > 0 && total == idle {
			head = "待命 · 等待本地连接"
			color = 2
		} else if idle > 0 {
			head = fmt.Sprintf("%d / %d 条分支就绪 · %d 条待命", ready, total-idle, idle)
		}
		if total > idle && total-idle == ready {
			color = 0
		}
		if snap.Error != "" {
			head = "配置加载遇到问题"
			notes = append([]string{snap.Error}, notes...)
			color = 1
		}
		if old {
			head = "转发状态已过期"
			color = 2
		}
		updated = fmt.Sprintf("更新于 %s  ·  进程 %d", snap.At.Local().Format("2006-01-02 15:04:05"), snap.PID)
	}
	txt(p.headline, head)
	txt(p.updated, updated)
	rows(p.table, list)
	details := strings.Join(notes, "\r\n")
	if details != textOf(p.details) {
		txt(p.details, details)
	}
	p.notifyTray(color, head)
}
