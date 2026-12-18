package bridge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const upgradeRoot = "data/.core-upgrade"
const upgradeJournal = upgradeRoot + "/pending.json"

type upgradeRequest struct {
	Branch    string      `json:"branch"`
	RequestID string      `json:"requestId"`
	Release   coreRelease `json:"release"`
	Confirmed bool        `json:"confirmed"`
	Proxy     string      `json:"proxy"`
	Candidate string      `json:"candidateId"`
	Expected  string      `json:"expected"`
}
type coreImage struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
}
type upgradeSnapshot struct {
	Branch, Active, Launch, Target, Sources, Binary, Config, Catalog, Profile string
	PID                                                                       int
	Started                                                                   int64
}

func (s upgradeSnapshot) token() string { raw, _ := json.Marshal(s); return digestBytes(raw) }
func (s upgradeSnapshot) restart() bool { return s.PID > 1 && s.Active == s.Branch }

type upgradeStatus struct {
	Branch    string               `json:"branch"`
	Version   string               `json:"version"`
	Candidate coreImage            `json:"candidate"`
	Previous  coreImage            `json:"previous"`
	Expected  string               `json:"expected"`
	Running   bool                 `json:"running"`
	PID       int                  `json:"pid"`
	HasConfig bool                 `json:"hasConfig"`
	Blocked   string               `json:"blocked,omitempty"`
	Recovery  *upgradeRecoveryInfo `json:"recovery,omitempty"`
	Result    *upgradeResult       `json:"result,omitempty"`
}

func branchLaunch(branch string) coreLaunch {
	c := currentConfig().Kernel
	config := c.Main
	if branch == "alpha" {
		config = c.Alpha
	}
	return coreLaunch{headlessCoreWorkingDirectory + "/" + headlessCoreFileName(branch), processHeadlessCoreArgs(config.Args), processHeadlessCoreEnv(config.Env)}
}
func activeBranch() string {
	if strings.EqualFold(currentConfig().Kernel.Branch, "alpha") {
		return "alpha"
	}
	return "main"
}
func upgradeDir(branch string) string        { return resolvePath(upgradeRoot + "/" + branch) }
func imagePath(b string, m coreImage) string { return filepath.Join(upgradeDir(b), m.Digest+".bin") }
func readImage(b, name string) coreImage {
	var m coreImage
	raw, err := os.ReadFile(filepath.Join(upgradeDir(b), name+".json"))
	if err != nil || json.Unmarshal(raw, &m) != nil || m.ID == "" || !shaPattern.MatchString(m.Digest) || !versionPattern.MatchString(m.Version) {
		return coreImage{}
	}
	return m
}
func writeUpgradeJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return atomicWriteFile(path, data, 0600)
}
func imageDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCoreSize {
		return "", errors.New("binary")
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func optionalDigest(path string) (string, error) {
	stat, err := os.Lstat(resolvePath(path))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil || !stat.Mode().IsRegular() {
		return "", errors.New("files")
	}
	return imageDigest(resolvePath(path))
}
func managedPluginsSafe() bool {
	plugins, err := loadPlugins()
	if err != nil {
		return false
	}
	for _, p := range plugins {
		if p.Disabled {
			continue
		}
		for _, t := range p.Triggers {
			if t == "on::generate" || strings.Contains(t, "::core::") {
				return false
			}
		}
	}
	return true
}
func uncertainProcess() bool {
	raw, err := os.ReadFile(resolvePath(headlessCorePidFilePath))
	if err != nil && !os.IsNotExist(err) {
		return true
	}
	if len(raw) > 0 {
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || pid <= 1 {
			return true
		}
		if _, err = os.Stat("/proc/" + strconv.Itoa(pid)); !os.IsNotExist(err) {
			return true
		}
	}
	port := controllerPortFromConfig(resolvePath(headlessCoreConfigFilePath), 0)
	return port != 0 && (&App{}).FindListeningProcess(port).Flag
}

// The journal protects a single managed config. Refuse any other source,
// even on stopped or inactive branches. Preserve the actual working directory
// and flags in the candidate check, replacing only the run command.
func upgradeCheckArgs(target coreLaunch) ([]string, error) {
	args := append([]string(nil), target.Args...)
	if len(args) == 0 {
		args = processHeadlessCoreArgs(effectiveCoreArgs(nil))
	}
	invalid := errors.New("arguments")
	run, configs := -1, 0
	for i := 0; i < len(args); i++ {
		key, _, assigned := strings.Cut(args[i], "=")
		switch key {
		case "run":
			if assigned || run != -1 {
				return nil, invalid
			}
			run = i
		case "--disable-color":
			if assigned && args[i] != "--disable-color=true" && args[i] != "--disable-color=false" {
				return nil, invalid
			}
		case "-c", "--config", "-D", "--directory":
			if key == "-c" || key == "--config" {
				configs++
			}
			if !assigned {
				i++
				if i >= len(args) || strings.HasPrefix(args[i], "-") {
					return nil, invalid
				}
			}
		default:
			return nil, invalid
		}
	}
	if run < 0 || configs != 1 || coreConfigPathFromArgs(args) != canonicalProcessPath(resolvePath(headlessCoreConfigFilePath), "") {
		return nil, invalid
	}
	args[run] = "check"
	return args, nil
}

func (a *App) upgradeSnapshot(branch string) (s upgradeSnapshot, err error) {
	if !validBranch(branch) || runtime.GOOS != "linux" {
		return s, errors.New("platform")
	}
	if checkCoreRecovery() != nil {
		return s, errors.New("recovery")
	}
	launch := launchSettings()
	target := branchLaunch(branch)
	if _, err = upgradeCheckArgs(target); err != nil {
		return s, err
	}
	s.Active = activeBranch()
	s.Profile = currentConfig().Kernel.Profile
	s.Branch = branch
	s.Launch = launch.digest()
	s.Target = target.digest()
	if s.Binary, err = optionalDigest(target.Path); err != nil {
		return s, errors.New("binary")
	}
	if s.Config, err = optionalDigest(headlessCoreConfigFilePath); err != nil {
		return s, errors.New("config")
	}
	if s.Catalog, err = optionalDigest(nodeIdentityPath); err != nil {
		return s, errors.New("config")
	}
	if s.Sources, err = sourceRevision(); err != nil {
		return s, errors.New("config")
	}
	s.PID = a.findOwnedCore(s.Active, launch.Args)
	if s.PID <= 1 {
		if uncertainProcess() {
			return s, errors.New("ownership")
		}
		return s, nil
	}
	if !managedPluginsSafe() && s.restart() {
		return s, errors.New("plugins")
	}
	if !processMatchesCore(int32(s.PID), launch.Path, launch.Args) || coreConfigPathFromArgs(launch.Args) != canonicalProcessPath(resolvePath(headlessCoreConfigFilePath), "") {
		return s, errors.New("ownership")
	}
	coreStartMu.Lock()
	ok := a.sameCoreProcess() && a.coreProcess.Pid == s.PID
	s.Started = a.coreStartTime
	coreStartMu.Unlock()
	running, err := imageDigest(fmt.Sprintf("/proc/%d/exe", s.PID))
	disk := s.Binary
	var e error
	if s.Active != s.Branch {
		disk, e = optionalDigest(launch.Path)
	}
	if !ok || err != nil || e != nil || running != disk {
		return s, errors.New("ownership")
	}
	config, e := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	if e != nil || !controllerReady(s.PID, config) {
		return s, errors.New("controller")
	}
	return s, nil
}

var coreVersionRE = regexp.MustCompile(`(?m)^sing-box version v?(\S+)`)

func verifyImage(ctx context.Context, path string, launch coreLaunch, check bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = os.Environ()
		for k, v := range launch.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		SetCmdWindowHidden(cmd)
		return cmd
	}
	out, err := command("version").Output()
	m := coreVersionRE.FindSubmatch(out)
	if err != nil || len(m) != 2 || !versionPattern.Match(m[1]) {
		return "", errors.New("version")
	}
	if check {
		args, err := upgradeCheckArgs(launch)
		if err != nil {
			return "", err
		}
		if err := validateInstalledReferences(launch.Args); err != nil {
			return "", err
		}
		if command(args...).Run() != nil {
			return "", errors.New("check")
		}
	}
	return string(m[1]), nil
}

func (a *App) upgradeStatus(ctx context.Context, b string) upgradeStatus {
	status := upgradeStatus{Branch: b, Result: lastUpgrade(b)}
	if checkCoreRecovery() != nil {
		status.Blocked = "recovery"
		status.Recovery = pendingUpgradeInfo(b)
		return status
	}
	if !a.maintenance.TryRLock() {
		status.Blocked = "busy"
		return status
	}
	defer a.maintenance.RUnlock()
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	snap, err := a.upgradeSnapshot(b)
	if err != nil {
		status.Blocked = err.Error()
		return status
	}
	status.Expected = snap.token()
	status.PID = snap.PID
	status.Running = snap.restart()
	status.HasConfig = snap.Config != ""
	status.Candidate = readImage(b, "candidate")
	status.Previous = readImage(b, "previous")
	if snap.Binary != "" {
		launch := branchLaunch(b)
		status.Version, err = verifyImage(ctx, resolvePath(launch.Path), launch, false)
		if err != nil {
			status.Blocked = "version"
		}
	}
	return status
}
func (a *App) upgradeRPC(req rpcRequest) (any, error) {
	var input upgradeRequest
	if req.identity == nil || decodeRPCArgs(req.Args, &input) != nil || !validBranch(input.Branch) {
		return nil, errors.New("invalid upgrade")
	}
	switch req.Method {
	case "GetCoreRelease":
		return latestRelease(req.identity.ctx, input.Branch, input.Proxy)
	case "GetCoreUpgradeStatus":
		return a.upgradeStatus(req.identity.ctx, input.Branch), nil
	}
	reg := a.operations()
	op, fresh, err := reg.begin(req.identity, "coreUpgrade", input.RequestID, []any{req.Method, input}, true)
	if err != nil {
		return nil, err
	}
	if fresh {
		if !a.upgrade.TryLock() {
			reg.finish(op, "failed", "busy", 1)
		} else {
			go func() {
				defer a.upgrade.Unlock()
				code := a.runUpgrade(req.Method, input, op)
				switch code {
				case "restored":
					reg.finish(op, "restored", code, 1)
				case "prepared", "installed":
					reg.finish(op, "succeeded", code, 0)
				default:
					reg.finish(op, "failed", code, 1)
				}
			}()
		}
	}
	return op.ID, nil
}

func (a *App) runUpgrade(method string, req upgradeRequest, op *operationEntry) string {
	reg := a.operations()
	b := req.Branch
	if checkCoreRecovery() != nil {
		return "recovery"
	}
	prepare := method == "PrepareCoreUpgrade"
	name := "candidate"
	if method == "RollbackCoreUpgrade" {
		name = "previous"
	}
	var binary []byte
	var err error
	if prepare {
		reg.progress(op, "downloading", nil, 0, 0)
		binary, err = getCoreArchive(op.ctx, req)
		if err != nil {
			return err.Error()
		}
	}
	// Browser RPC returns before this point. Hold our own backup guard while staging.
	if !backupRPCMu.TryRLock() {
		return "busy"
	}
	defer backupRPCMu.RUnlock()
	if checkCoreRecovery() != nil {
		return "recovery"
	}
	reg.progress(op, "validating", nil, 0, 0)
	candidate := readImage(b, name)
	if prepare {
		candidate = coreImage{rand.Text(), req.Release.Version, digestBytes(binary)}
		defer cleanupImages(b)
		if atomicWriteFile(imagePath(b, candidate), binary, 0700) != nil {
			return "storage"
		}
	} else if candidate.ID == "" || candidate.ID != req.Candidate {
		return "stale"
	}
	path := imagePath(b, candidate)
	digest, err := imageDigest(path)
	if err != nil || digest != candidate.Digest {
		return "digest"
	}
	config, err := optionalDigest(headlessCoreConfigFilePath)
	if err != nil {
		return "config"
	}
	target := branchLaunch(b)
	if _, err := upgradeCheckArgs(target); err != nil {
		return err.Error()
	}
	version, err := verifyImage(op.ctx, path, target, config != "")
	if err != nil {
		return err.Error()
	}
	if version != candidate.Version {
		return "version"
	}
	if !a.maintenance.TryLock() {
		return "busy"
	}
	defer a.maintenance.Unlock()
	if !a.lifecycle.TryLock() {
		return "busy"
	}
	defer a.lifecycle.Unlock()
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	snap, err := a.upgradeSnapshot(b)
	if err != nil {
		return err.Error()
	}
	if snap.Config != config || snap.Target != target.digest() || snap.token() != req.Expected {
		return "stale"
	}
	if prepare {
		if op.ctx.Err() != nil {
			return "cancelled"
		}
		if writeUpgradeJSON(filepath.Join(upgradeDir(b), "candidate.json"), candidate) != nil {
			return "storage"
		}
		return "prepared"
	}
	return a.switchImage(op, snap, candidate)
}
