package bridge

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type selectionTicket struct {
	owner, token, proof, config string
	until                       time.Time
	session                     context.Context
	seal                        string
}

func (t selectionTicket) live(now time.Time) bool {
	return now.Before(t.until) && (t.session == nil || t.session.Err() == nil)
}

const previewPrefix = "selection-"

func previewMarker(operation string) string {
	return filepath.Join(filepath.Dir(resolvePath(applyJournal)), previewPrefix+operation)
}

func stagedConfig(operation string) string {
	return resolvePath(headlessCoreConfigFilePath + ".staged-" + operation)
}

// Only the fingerprint survives a process restart. No token, controller secret
// or path is copied into the recovery directory.
func (a *App) retainSelectionPreview(operation string, info os.FileInfo) error {
	ticket := a.selectionTickets[operation]
	if !ticket.live(time.Now()) {
		return errors.New("approvalExpired")
	}
	ticket.seal = previewSeal(info, ticket.config)
	if ticket.seal == "" {
		return errors.New("candidate unavailable")
	}
	if err := atomicWriteFile(previewMarker(operation), []byte(ticket.seal), 0600); err != nil {
		return err
	}
	a.selectionTickets[operation] = ticket
	return nil
}

// A delayed cancel must never remove another operation's file by path alone.
func (a *App) discardSelectionPreview(owner, operation, token string) error {
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	ticket, ok := a.selectionTickets[operation]
	if !ok {
		return nil
	}
	if owner != ticket.owner || token == "" || token != ticket.token {
		return errors.New("approvalExpired")
	}
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	delete(a.selectionTickets, operation)
	removeSelectionPreview(operation, ticket.seal)
	return nil
}

func privatePreviewInfo(path string) os.FileInfo {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !ownedPreviewFile(info) {
		return nil
	}
	return info
}

func previewSeal(info os.FileInfo, digest string) string {
	if info == nil || digest == "" {
		return ""
	}
	return digestBytes([]byte(previewFileID(info) + ":" + digest))
}

// Both normal expiry and crash recovery must leave replacements alone, even
// if a replacement happens to have the same contents as the approved file.
func removeSelectionPreview(operation, seal string) {
	path := stagedConfig(operation)
	info := privatePreviewInfo(path)
	if info != nil && seal != "" {
		digest, err := fileRevision(path)
		if err != nil {
			return // Keep the marker for the next startup.
		}
		if previewSeal(info, digest) == seal && previewSeal(privatePreviewInfo(path), digest) == seal {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return
			}
		}
	}
	marker := previewMarker(operation)
	if m := privatePreviewInfo(marker); m != nil && m.Size() == 64 {
		if data, err := os.ReadFile(marker); err == nil && string(data) == seal {
			_ = os.Remove(marker)
		}
	}
}

// Runs once under the service's exclusive data-directory lock, before the
// first request. Only a known operation with a matching marker is reclaimable.
func (a *App) cleanupOrphanSelections() {
	if runtime.GOOS != "linux" {
		return // No exclusive service lock on other platforms.
	}
	dir := filepath.Dir(resolvePath(applyJournal))
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return
	}
	if info, err := os.Lstat(resolvePath(headlessCoreWorkingDirectory)); err != nil || !info.IsDir() {
		return
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		op, ok := strings.CutPrefix(entry.Name(), previewPrefix)
		if !ok || !operationPattern.MatchString(op) {
			continue
		}
		if _, live := a.selectionTickets[op]; live {
			continue
		}
		marker := previewMarker(op)
		if info := privatePreviewInfo(marker); info != nil && info.Size() == 64 {
			if data, err := os.ReadFile(marker); err == nil && len(data) == 64 {
				if _, err := hex.DecodeString(string(data)); err == nil {
					removeSelectionPreview(op, string(data))
				}
			}
		}
	}
}

// The caller holds the lifecycle and data locks, in that order.
func (a *App) sweepSelectionTickets(now time.Time) {
	for operation, ticket := range a.selectionTickets {
		if !now.IsZero() && ticket.live(now) {
			if _, err := os.Lstat(stagedConfig(operation)); !os.IsNotExist(err) {
				continue
			}
		}
		delete(a.selectionTickets, operation)
		removeSelectionPreview(operation, ticket.seal)
	}
}

func (a *App) maintainSelectionTickets(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if a.lifecycle.TryLock() {
				if len(a.selectionTickets) > 0 && dataMutationMu.TryLock() {
					a.sweepSelectionTickets(now)
					dataMutationMu.Unlock()
				}
				a.lifecycle.Unlock()
			}
		}
	}
}

func (a *App) closeSelectionTickets() {
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	a.sweepSelectionTickets(time.Time{})
}
