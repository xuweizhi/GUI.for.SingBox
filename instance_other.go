//go:build !linux

package main

import "os"

// Only Linux currently supports service instance locking.
func lockDataRoot(root string) (*os.File, error) { return nil, os.MkdirAll(root, 0700) }
