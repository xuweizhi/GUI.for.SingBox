//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLockDataRoot(t *testing.T) {
	dir := t.TempDir()
	f, err := lockDataRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	alias := filepath.Join(t.TempDir(), "data")
	if err = os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	if _, err = lockDataRoot(alias); err == nil {
		t.Fatal("accepted second service")
	}
	g, err := lockDataRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g.Close()
	f.Close()
	g, err = lockDataRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	g.Close()
}
