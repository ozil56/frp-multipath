//go:build !linux

package multipath

import (
	"net"
	"time"
)

func setTCPUserTimeout(net.Conn, time.Duration) error { return nil }
