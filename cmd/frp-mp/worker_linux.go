//go:build linux

package main

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
)

func exclusiveLock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errAlreadyRunning
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}
func runService(name, path string) error   { return errors.New("use run on Linux") }
func runPanel(string) error                { return errors.New("use run on Linux") }
func showStartError(error)                 {}
func protectProfiles(path string) error    { return os.Chmod(path, 0700) }
func commitConfig(temp, path string) error { return os.Rename(temp, path) }
