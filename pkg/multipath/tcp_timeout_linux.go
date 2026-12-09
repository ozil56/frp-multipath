//go:build linux

package multipath

import (
	"golang.org/x/sys/unix"
	"net"
	"time"
)

// Keepalive alone does not bound a socket that already has unacknowledged
// data queued for retransmission. Apply this limit per accepted pilot TCP socket.
func setTCPUserTimeout(conn net.Conn, timeout time.Duration) error {
	raw, err := conn.(*net.TCPConn).SyscallConn()
	if err != nil {
		return err
	}
	var setErr error
	if err = raw.Control(func(fd uintptr) {
		setErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, int(timeout.Milliseconds()))
	}); err != nil {
		return err
	}
	return setErr
}
