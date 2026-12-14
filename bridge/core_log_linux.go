//go:build linux

package bridge

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The core inherits an O_APPEND file and can outlive this process. Renaming
// its log would leave the writer on the old inode. Copying then truncating it
// could discard bytes appended during the copy.
func (a *App) monitorCoreLog(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	var retry time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if now.Before(retry) {
				continue
			}
			path := activeCoreLogPath()
			if path == "" || !regexpCoreLogName.MatchString(filepath.Base(path)) {
				continue
			}
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() < coreLogRotateBytes {
				continue
			}
			// Only compact the file currently held by our verified core.
			coreStartMu.Lock()
			owned := a.sameCoreProcess()
			if owned {
				inherited, err := os.Stat("/proc/" + strconv.Itoa(a.coreProcess.Pid) + "/fd/1")
				owned = err == nil && os.SameFile(info, inherited)
			}
			coreStartMu.Unlock()
			if !owned {
				continue
			}
			if err := rotateCoreLogPrefix(path, info, coreLogRotateBytes/2); err != nil {
				// Some filesystems cannot collapse ranges. Leave all bytes
				// intact and let the next safe launch rotate the entire log.
				retry = now.Add(time.Hour)
				log.Printf("Online core log rotation deferred: %v", err)
			} else if err := cleanupExpiredLogs(currentConfig().Log.RetentionDays, now); err != nil {
				log.Printf("Core log retention: %v", err)
			}
		}
	}
}

// Publish a durable gzip of the immutable prefix before atomically removing
// that range. An interruption before the collapse may duplicate a prefix, but
// never leaves the only copy in a temporary file.
func rotateCoreLogPrefix(path string, expected os.FileInfo, count int64) error {
	src, err := os.OpenFile(path, os.O_RDWR|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	stat, err := src.Stat()
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() || stat.Sys().(*syscall.Stat_t).Nlink != 1 || !os.SameFile(stat, expected) || count <= 0 || stat.Size() <= count {
		return errors.New("core log changed")
	}
	archive := path + "." + strconv.FormatInt(time.Now().UnixNano(), 10) + ".gz"
	tmp, err := os.CreateTemp(filepath.Dir(path), ".rotating-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	zip, err := gzip.NewWriterLevel(tmp, gzip.BestSpeed)
	if err != nil {
		tmp.Close()
		return err
	}
	_, err = io.CopyN(zip, src, count)
	if err = errors.Join(err, zip.Close(), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err = os.Link(tmp.Name(), archive); err != nil {
		return err
	}
	if err = syncLogArchive(archive); err == nil {
		err = unix.Fallocate(int(src.Fd()), unix.FALLOC_FL_COLLAPSE_RANGE, 0, count)
	}
	if err != nil {
		_ = os.Remove(archive)
		return err
	}
	return nil
}

func syncLogArchive(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
