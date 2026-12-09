package multipath

import (
	"io"
	"net"
	"testing"
	"time"
)

func TestTCPRelayWriteDeadline(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	w := progressWriter{a, 60 * time.Millisecond}
	start := time.Now()
	if _, err := w.Write([]byte("no reader")); err == nil || time.Since(start) > time.Second {
		t.Fatal("unbounded stalled relay write", err)
	}
	go func() { buf := make([]byte, 5); _, _ = io.ReadFull(b, buf) }()
	if _, err := w.Write([]byte("fresh")); err != nil {
		t.Fatal("progress deadline was not refreshed", err)
	}
}
