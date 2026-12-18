//go:build !linux

package bridge

import (
	"fmt"
	"os"
)

func ownedPreviewFile(os.FileInfo) bool { return true }

func previewFileID(info os.FileInfo) string {
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
}
