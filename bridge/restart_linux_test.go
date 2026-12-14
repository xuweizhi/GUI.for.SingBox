//go:build linux

package bridge

import (
	"os"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestReapInheritedCore(t *testing.T) {
	for _, tc := range []struct {
		name             string
		exited, replaced bool
	}{
		{"already exited at startup", true, false},
		{"exits after startup", false, false},
		{"a newer core replaced the PID file", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backendFixtureBase(t)
			in, release, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			defer release.Close()
			// Stand in for the child whose original cmd.Wait disappeared at exec.
			// Closing the pipe permits the child to exit without sending a signal.
			proc, err := os.StartProcess("/bin/sh", []string{"sh", "-c", "read line"}, &os.ProcAttr{Files: []*os.File{in}})
			if err != nil {
				t.Fatal(err)
			}
			defer proc.Release()
			id := strconv.Itoa(proc.Pid)
			replacement := strconv.Itoa(os.Getpid())
			backendFixtureWrite(t, headlessCorePidFilePath, id)
			if tc.exited {
				release.Close()
				var status unix.Siginfo
				for {
					err = unix.Waitid(unix.P_PID, proc.Pid, &status, unix.WEXITED|unix.WNOWAIT, nil)
					if err != unix.EINTR {
						break
					}
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			reapInheritedCore()
			if tc.replaced {
				backendFixtureWrite(t, headlessCorePidFilePath, replacement)
			}
			release.Close()
			deadline := time.Now().Add(3 * time.Second)
			for {
				_, statErr := os.Stat("/proc/" + id)
				coreStartMu.Lock()
				data, readErr := os.ReadFile(resolvePath(headlessCorePidFilePath))
				coreStartMu.Unlock()
				clean := os.IsNotExist(readErr)
				if tc.replaced {
					clean = readErr == nil && string(data) == replacement
				}
				if os.IsNotExist(statErr) && clean {
					return
				}
				if tc.exited || time.Now().After(deadline) {
					t.Fatalf("child stat %v, PID file %q (%v)", statErr, data, readErr)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestReapInheritedCorePreservesUnrelatedPID(t *testing.T) {
	backendFixtureBase(t)
	id := strconv.Itoa(os.Getpid())
	backendFixtureWrite(t, headlessCorePidFilePath, id)
	reapInheritedCore()
	if data := backendFixtureRead(t, headlessCorePidFilePath); data != id {
		t.Errorf("PID file changed to %q", data)
	}
}
