//go:build linux

package bridge

import (
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestOnlineCoreLogKeepsInheritedAppendDescriptor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core-2001-01-01.log")
	writer, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	first := strings.Repeat("part one\n", 50000)
	if _, err := writer.WriteString(first); err != nil {
		t.Fatal(err)
	}
	info, err := writer.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if err := rotateCoreLogPrefix(path, info, 64<<10); err != nil {
		if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) {
			if content, err := os.ReadFile(path); err != nil || string(content) != first {
				t.Fatal("changed log on unsupported filesystem")
			}
			t.Skip("filesystem cannot collapse an active range")
		}
		t.Fatal(err)
	}
	if _, err := writer.WriteString("last\n"); err != nil {
		t.Fatal(err)
	}
	archives, _ := filepath.Glob(path + ".*.gz")
	if len(archives) != 1 || !coreLogArchivePattern.MatchString(filepath.Base(archives[0])) {
		t.Fatal("missing managed archive", archives)
	}
	a, err := os.Open(archives[0])
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	gz, err := gzip.NewReader(a)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	prefix, err := io.ReadAll(gz)
	if err != nil || len(prefix) != 64<<10 {
		t.Fatal(err, len(prefix))
	}
	tail, err := os.ReadFile(path)
	if err != nil || string(prefix)+string(tail) != first+"last\n" {
		t.Fatal("lost output across rotation", err)
	}
}

func TestOnlineCoreLogLeavesSourceIntactOnFailedRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core-2001-01-01.log")
	before := strings.Repeat("log\n", 4096)
	if err := os.WriteFile(path, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// An unaligned range is rejected by filesystems supporting COLLAPSE_RANGE.
	if err := rotateCoreLogPrefix(path, info, 1); err == nil {
		t.Fatal("unexpected successful rotation")
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != before {
		t.Fatal("failed rotation changed source")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatal("left an archive or staging file", err)
	}
}
