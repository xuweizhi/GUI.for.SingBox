package bridge

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type upgradeRecoveryInfo struct {
	Phase           string `json:"phase"`
	OriginalPID     int    `json:"originalPid"`
	OldDigest       string `json:"oldDigest"`
	NewDigest       string `json:"newDigest"`
	FilesRestored   bool   `json:"filesRestored"`
	RestartRequired bool   `json:"restartRequired"`
}

func pendingUpgradeInfo(branch string) *upgradeRecoveryInfo {
	raw, err := os.ReadFile(resolvePath(upgradeJournal))
	var r upgradeRecord
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Format != 1 || r.Before.Branch != branch || !shaPattern.MatchString(r.Next.Digest) || r.Old.Digest != "" && !shaPattern.MatchString(r.Old.Digest) {
		return nil
	}
	switch r.Phase {
	case "prepared", "stopping", "installing", "verifying", "restoring", "committed", "restored", "recoveryFailed":
		return &upgradeRecoveryInfo{
			Phase: r.Phase, OriginalPID: r.Before.PID,
			OldDigest: r.Old.Digest, NewDigest: r.Next.Digest,
			FilesRestored: r.Result.FilesRestored, RestartRequired: r.Result.RestartRequired,
		}
	}
	return nil
}

type upgradeResult struct {
	Phase           string `json:"phase"`
	PID             int    `json:"pid"`
	FilesRestored   bool   `json:"filesRestored"`
	CoreRestarted   bool   `json:"coreRestarted"`
	RestartRequired bool   `json:"restartRequired"`
	At              int64  `json:"at"`
}
type upgradeRecord struct {
	Format          int
	Operation       string
	Phase           string
	Before          upgradeSnapshot
	Old, Next       coreImage
	Config, Catalog []byte
	Result          upgradeResult
}

func (r *upgradeRecord) persist(phase string) error {
	r.Phase = phase
	return writeUpgradeJSON(resolvePath(upgradeJournal), r)
}
func lastUpgrade(branch string) *upgradeResult {
	var result upgradeResult
	raw, err := os.ReadFile(filepath.Join(upgradeDir(branch), "result.json"))
	if err != nil || json.Unmarshal(raw, &result) != nil {
		return nil
	}
	return &result
}
func cleanupImages(b string) {
	prev, candidate := readImage(b, "previous"), readImage(b, "candidate")
	files, _ := os.ReadDir(upgradeDir(b))
	for _, file := range files {
		hash, ok := strings.CutSuffix(file.Name(), ".bin")
		if ok && shaPattern.MatchString(hash) && hash != prev.Digest && hash != candidate.Digest {
			_ = os.Remove(filepath.Join(upgradeDir(b), file.Name()))
		}
	}
}
func (r *upgradeRecord) finish(phase string, pid int) string {
	b := r.Before.Branch
	r.Result.Phase = phase
	r.Result.At = time.Now().UnixMilli()
	r.Result.PID = pid
	r.Result.RestartRequired = r.Before.restart() && pid <= 1
	r.Result.CoreRestarted = r.Before.restart() && pid > 1 && pid != r.Before.PID
	if r.persist(phase) != nil {
		return "recovery"
	}
	if phase == "committed" {
		if r.Old.Digest != "" {
			if writeUpgradeJSON(filepath.Join(upgradeDir(b), "previous.json"), r.Old) != nil {
				return "recovery"
			}
		} else {
			_ = os.Remove(filepath.Join(upgradeDir(b), "previous.json"))
		}
		if readImage(b, "candidate").ID == r.Next.ID {
			_ = os.Remove(filepath.Join(upgradeDir(b), "candidate.json"))
		}
	}
	if writeUpgradeJSON(filepath.Join(upgradeDir(b), "result.json"), r.Result) != nil || phase == "recoveryFailed" {
		return "recovery"
	}
	if os.Remove(resolvePath(upgradeJournal)) != nil {
		return "recovery"
	}
	cleanupImages(b)
	if phase == "committed" {
		return "installed"
	}
	return "restored"
}

func readRuntime(path, digest string) ([]byte, error) {
	raw, err := os.ReadFile(resolvePath(path))
	if os.IsNotExist(err) && digest == "" {
		return nil, nil
	}
	if err != nil || digestBytes(raw) != digest {
		return nil, errors.New("stale")
	}
	return raw, nil
}
func installImage(path string, binary []byte, digest string) error {
	if digestBytes(binary) != digest {
		return errors.New("digest")
	}
	if err := atomicWriteFile(resolvePath(path), binary, 0700); err != nil {
		return err
	}
	if got, err := optionalDigest(path); err != nil || got != digest {
		return errors.New("digest")
	}
	return nil
}

func (a *App) switchImage(op *operationEntry, s upgradeSnapshot, next coreImage) string {
	b := s.Branch
	launch := branchLaunch(b)
	if s.Binary == next.Digest {
		return "unchanged"
	}
	r := upgradeRecord{Format: 1, Operation: op.ID, Before: s, Next: next}
	var err error
	if r.Config, err = readRuntime(headlessCoreConfigFilePath, s.Config); err != nil {
		return "stale"
	}
	if r.Catalog, err = readRuntime(nodeIdentityPath, s.Catalog); err != nil {
		return "stale"
	}
	if s.Binary != "" {
		old, err := readRuntime(launch.Path, s.Binary)
		if err != nil {
			return "stale"
		}
		version, err := verifyImage(op.ctx, resolvePath(launch.Path), launch, false)
		if err != nil {
			return "version"
		}
		r.Old = coreImage{rand.Text(), version, s.Binary}
		if atomicWriteFile(imagePath(b, r.Old), old, 0700) != nil {
			return "storage"
		}
		if hash, err := imageDigest(imagePath(b, r.Old)); err != nil || hash != s.Binary {
			return "storage"
		}
	}
	binary, err := os.ReadFile(imagePath(b, next))
	if err != nil || digestBytes(binary) != next.Digest {
		return "digest"
	}
	if before, e := a.upgradeSnapshot(b); e != nil || before != s {
		return "stale"
	}
	if !a.operations().commit(op) {
		return "cancelled"
	}
	if r.persist("prepared") != nil {
		return "storage"
	}
	if s.restart() {
		if r.persist("stopping") != nil {
			return "recovery"
		}
		if a.stopOwnedCore(s.PID, 5) != nil {
			return r.finish("recoveryFailed", 0)
		}
	}
	if r.persist("installing") != nil || installImage(launch.Path, binary, next.Digest) != nil {
		return a.restoreImage(&r)
	}
	if r.persist("verifying") != nil {
		return a.restoreImage(&r)
	}
	if !s.restart() {
		return r.finish("committed", 0)
	}
	pid, err := a.launchReady(launchSettings(), r.Config)
	if err != nil {
		if pid > 1 {
			return r.finish("recoveryFailed", 0)
		}
		return a.restoreImage(&r)
	}
	return r.finish("committed", pid)
}

func (r *upgradeRecord) sameFiles() bool {
	for name, digest := range map[string]string{headlessCoreConfigFilePath: r.Before.Config, nodeIdentityPath: r.Before.Catalog} {
		if actual, err := optionalDigest(name); err != nil || actual != digest {
			return false
		}
	}
	return true
}

// Never install over a live process, an unknown binary, or files edited after a crash.
// A failed restart keeps the record, so a subsequent startup cannot loop.
func (a *App) restoreImage(r *upgradeRecord) string {
	s := r.Before
	b := s.Branch
	target := branchLaunch(b)
	fail := func() string { return r.finish("recoveryFailed", 0) }
	if s.restart() && (a.findOwnedCore(s.Active, launchSettings().Args) > 1 || uncertainProcess()) {
		return fail()
	}
	actual, err := optionalDigest(target.Path)
	if err != nil || (actual != s.Binary && actual != r.Next.Digest) || !r.sameFiles() {
		return fail()
	}
	if r.persist("restoring") != nil {
		return "recovery"
	}
	if actual != s.Binary {
		if s.Binary == "" {
			if os.Remove(resolvePath(target.Path)) != nil {
				return fail()
			}
		} else {
			old, err := os.ReadFile(imagePath(b, r.Old))
			if err != nil || installImage(target.Path, old, s.Binary) != nil {
				return fail()
			}
		}
	}
	r.Result.FilesRestored = true
	if !s.restart() {
		return r.finish("restored", 0)
	}
	pid, err := a.launchReady(launchSettings(), r.Config)
	if err != nil {
		return fail()
	}
	return r.finish("restored", pid)
}

func (a *App) recoverCoreState() (bool, error) {
	data, err := os.ReadFile(resolvePath(upgradeJournal))
	if os.IsNotExist(err) {
		return a.recoverCoreApply()
	}
	paused := errors.New("upgrade recovery requires manual verification")
	if _, e := os.Stat(resolvePath(applyJournal)); !os.IsNotExist(e) {
		return true, paused
	}
	var r upgradeRecord
	if err != nil || json.Unmarshal(data, &r) != nil || r.Format != 1 || r.Operation == "" || !validBranch(r.Before.Branch) || r.Phase == "recoveryFailed" {
		return true, paused
	}
	s := r.Before
	if !shaPattern.MatchString(r.Next.Digest) || s.Binary != r.Old.Digest || s.Binary != "" && !shaPattern.MatchString(s.Binary) || s.Active != activeBranch() || s.Profile != currentConfig().Kernel.Profile || s.Launch != launchSettings().digest() || s.Target != branchLaunch(s.Branch).digest() || !r.sameFiles() {
		return true, paused
	}
	if (s.Config != "" && digestBytes(r.Config) != s.Config) || (s.Catalog != "" && digestBytes(r.Catalog) != s.Catalog) {
		return true, paused
	}
	switch r.Phase {
	case "prepared", "stopping", "installing", "verifying", "restoring", "committed", "restored":
	default:
		return true, paused
	}
	path := branchLaunch(s.Branch).Path
	disk, e := optionalDigest(path)
	if e != nil || disk != s.Binary && disk != r.Next.Digest {
		return true, paused
	}
	if disk == s.Binary && (r.Phase == "committed" || r.Phase == "verifying") || disk == r.Next.Digest && (r.Phase == "restored" || r.Phase == "prepared" || r.Phase == "stopping") {
		return true, paused
	}
	if s.Binary != "" {
		if hash, e := imageDigest(imagePath(s.Branch, r.Old)); e != nil || hash != s.Binary {
			return true, paused
		}
	}
	end := func(code string) (bool, error) {
		if code == "recovery" {
			return true, paused
		}
		return true, nil
	}
	pid := a.findOwnedCore(s.Active, launchSettings().Args)
	if pid <= 1 && uncertainProcess() {
		return true, paused
	}
	// A live original must still have the journaled creation time. During
	// restoration a replacement may already be serving with the old binary.
	if pid > 1 && (!s.restart() || disk == s.Binary && (r.Phase == "prepared" || r.Phase == "stopping")) {
		coreStartMu.Lock()
		same := pid == s.PID && a.sameCoreProcess() && a.coreStartTime == s.Started
		coreStartMu.Unlock()
		if !same {
			return true, paused
		}
	}
	if !s.restart() {
		if disk == r.Next.Digest && (r.Phase == "committed" || r.Phase == "verifying") {
			return end(r.finish("committed", 0))
		}
		return end(a.restoreImage(&r))
	}
	if pid > 1 {
		hash, e := imageDigest(fmt.Sprintf("/proc/%d/exe", pid))
		if e != nil || hash != disk || !processMatchesCore(int32(pid), path, launchSettings().Args) {
			return true, paused
		}
		if disk == s.Binary {
			if !controllerReady(pid, r.Config) {
				return true, paused
			}
			r.Result.FilesRestored = true
			return end(r.finish("restored", pid))
		}
		if r.Phase != "verifying" && r.Phase != "committed" {
			return true, paused
		}
		if controllerReady(pid, r.Config) {
			return end(r.finish("committed", pid))
		}
		if r.Phase == "committed" || a.stopOwnedCore(pid, 5) != nil {
			return true, paused
		}
	}
	if r.Phase == "restoring" || r.Phase == "restored" || r.Phase == "committed" {
		return true, paused
	}
	return end(a.restoreImage(&r))
}
