//go:build linux

package bridge

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Exec replaces the Go runtime, including the goroutine calling cmd.Wait.
// Run before starting any new child. Wait4 only accepts our own children,
// so a stale PID file cannot cause us to wait on another service's process.
func reapInheritedCore() {
	path := resolvePath(headlessCorePidFilePath)
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 {
		return
	}
	wait := func(options int) int {
		for {
			n, err := syscall.Wait4(pid, nil, options, nil)
			if err == syscall.EINTR {
				continue
			}
			if err != nil {
				return -1
			}
			return n
		}
	}
	reaped := func() {
		coreStartMu.Lock()
		defer coreStartMu.Unlock()
		removePIDIfCurrent(path, pid)
	}
	switch wait(syscall.WNOHANG) {
	case pid:
		reaped()
	case 0:
		go func() {
			if wait(0) == pid {
				reaped()
			}
		}()
	}
}

func restartCurrentProcess(path string, args, env []string) error {
	return syscall.Exec(path, args, env)
}
