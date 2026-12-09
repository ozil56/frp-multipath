//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func statusPipe(config string) string {
	return fmt.Sprintf("\\\\.\\pipe\\FRPMultipath-%x", sha256.Sum256([]byte(strings.ToLower(filepath.Dir(config)))))
}

func listenStatus(config string) (net.Listener, error) {
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	acl := "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;" + owner.User.Sid.String() + ")(A;;GR;;;IU)"
	return winio.ListenPipe(statusPipe(config), &winio.PipeConfig{SecurityDescriptor: acl, OutputBufferSize: 16384})
}

func dialStatus(ctx context.Context, config string) (net.Conn, error) {
	return winio.DialPipeAccessImpLevel(ctx, statusPipe(config), windows.GENERIC_READ, winio.PipeImpLevelAnonymous)
}
