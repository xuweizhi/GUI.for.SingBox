package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v3/process"
)

var coreStartMu sync.Mutex

func isCoreExecRequest(path string, options ExecOptions) bool {
	if filepath.ToSlash(filepath.Clean(options.PidFile)) != filepath.ToSlash(filepath.Clean(headlessCorePidFilePath)) {
		return false
	}
	logPath := resolvePath(options.LogFile)
	daily := filepath.Dir(logPath) == resolvePath(logsDirectory) && regexpCoreLogName.MatchString(filepath.Base(logPath))
	if logPath != resolvePath(headlessCoreLogFilePath) && !daily {
		return false
	}
	exe := resolvePath(path)
	return exe == resolvePath(headlessCoreWorkingDirectory+"/"+headlessCoreFileName("main")) ||
		exe == resolvePath(headlessCoreWorkingDirectory+"/"+headlessCoreFileName("alpha"))
}

// Hold a process handle so later UI actions still identify the same child
// after a binary upgrade, a branch switch or recycling of a numeric PID.
func (a *App) rememberCore(handle *os.Process) {
	if a.coreProcess != nil {
		_ = a.coreProcess.Release()
	}
	a.coreProcess = handle
	a.coreStartTime = 0
	a.coreInputs = coreInputs{}
	if handle != nil {
		if p, err := process.NewProcess(int32(handle.Pid)); err == nil {
			a.coreStartTime, _ = p.CreateTime()
		}
	}
}

func (a *App) sameCoreProcess() bool {
	if a.coreProcess == nil || a.coreStartTime == 0 {
		return false
	}
	proc, err := process.NewProcess(int32(a.coreProcess.Pid))
	if err != nil {
		return false
	}
	started, err := proc.CreateTime()
	return err == nil && started == a.coreStartTime
}

func (a *App) findOwnedCore(branch string, args []string) int {
	coreStartMu.Lock()
	defer coreStartMu.Unlock()
	path := headlessCoreWorkingDirectory + "/" + headlessCoreFileName(branch)
	return a.locateCore(path, args, resolvePath(headlessCorePidFilePath))
}

// All callers hold coreStartMu.
func (a *App) locateCore(path string, args []string, pidPath string) int {
	if a.coreProcess != nil {
		if alive, _ := IsProcessAlive(a.coreProcess); alive && a.sameCoreProcess() {
			return a.coreProcess.Pid
		}
		a.rememberCore(nil)
	}
	pid, ok := existingCorePIDFromFile(path, pidPath, args)
	if !ok {
		pid, ok = a.existingCorePIDFromController(path, args)
	}
	if !ok {
		return 0
	}
	handle, err := os.FindProcess(pid)
	if err != nil {
		return 0
	}
	if !processMatchesCore(int32(pid), path, args) {
		_ = handle.Release()
		return 0
	}
	a.rememberCore(handle)
	if err := atomicWriteFile(pidPath, []byte(strconv.Itoa(pid)), 0600); err != nil {
		log.Printf("Failed to record verified core PID: %v", err)
	}
	return pid
}

func (a *App) stopOwnedCore(pid, timeout int) error {
	coreStartMu.Lock()
	defer coreStartMu.Unlock()
	p := a.coreProcess
	if p == nil || pid <= 1 || p.Pid != pid {
		return fmt.Errorf("core ownership changed; refresh the page before stopping")
	}
	if alive, err := IsProcessAlive(p); err != nil {
		return err
	} else if alive {
		if !a.sameCoreProcess() {
			a.rememberCore(nil)
			return errors.New("core ownership changed")
		}
		if err := SendExitSignal(p); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		if err := waitForProcessExitBeforeKill(p, max(1, min(timeout, 300)), a.sameCoreProcess); err != nil {
			return err
		}
	}
	a.rememberCore(nil)
	removePIDIfCurrent(resolvePath(headlessCorePidFilePath), pid)
	return nil
}

func removePIDIfCurrent(path string, pid int) {
	data, err := os.ReadFile(path)
	if err == nil && strings.TrimSpace(string(data)) == strconv.Itoa(pid) {
		_ = os.Remove(path)
	}
}

func existingCorePIDFromFile(path string, pidPath string, args []string) (int, bool) {
	if strings.TrimSpace(pidPath) == "" {
		return 0, false
	}

	pidBytes, err := os.ReadFile(pidPath)
	if err != nil {
		return 0, false
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if err != nil || pid <= 0 {
		return 0, false
	}

	processHandle, err := os.FindProcess(pid)
	if err != nil {
		return 0, false
	}

	defer processHandle.Release()
	alive, err := IsProcessAlive(processHandle)
	if err != nil || !alive {
		return 0, false
	}

	if !processMatchesCore(int32(pid), path, args) {
		return 0, false
	}

	return pid, true
}

func (a *App) existingCorePIDFromController(path string, args []string) (int, bool) {
	configPath := coreConfigPathFromArgs(args)
	if configPath == "" {
		return 0, false
	}

	controllerPort := controllerPortFromConfig(configPath, 20123)
	if controllerPort == 0 {
		return 0, false
	}

	result := a.FindListeningProcess(controllerPort)
	if !result.Flag {
		return 0, false
	}

	pid, err := strconv.Atoi(result.Data)
	if err != nil || pid <= 0 {
		return 0, false
	}

	if !processMatchesCore(int32(pid), path, args) {
		return 0, false
	}

	return pid, true
}

func coreConfigPathFromArgs(args []string) string {
	base, err := os.Getwd()
	if err != nil {
		return ""
	}
	identity, ok := coreProcessIdentity(args, base)
	if !ok {
		return ""
	}
	for _, value := range identity {
		if path, found := strings.CutPrefix(value, "config="); found {
			return path
		}
	}

	return ""
}

func controllerPortFromConfig(configPath string, fallback uint32) uint32 {
	configData, err := os.ReadFile(configPath)
	if err != nil {
		return fallback
	}

	var coreConfig headlessCoreConfig
	if err := json.Unmarshal(configData, &coreConfig); err != nil {
		return fallback
	}

	return parseControllerPort(coreConfig.Experimental.ClashAPI.ExternalController, fallback)
}

// A process name is not ownership evidence: another installation can use the
// same basename, or the same binary with a different configuration.
func processMatchesExecutable(pid int32, expectedPath string) bool {
	proc, err := process.NewProcess(pid)
	if err != nil {
		return false
	}
	expectedPath = canonicalProcessPath(resolvePath(expectedPath), "")
	if exe, err := proc.Exe(); err == nil && exe != "" {
		return canonicalProcessPath(exe, "") == expectedPath
	}
	// Some platforms cannot expose the executable. Only argv[0] with a complete
	// path is a usable fallback; never search arbitrary arguments or a basename.
	args, err := proc.CmdlineSlice()
	if err != nil || len(args) == 0 || !filepath.IsAbs(args[0]) {
		return false
	}
	return canonicalProcessPath(args[0], "") == expectedPath
}

func canonicalProcessPath(value, base string) string {
	if value == "" {
		return ""
	}
	if !filepath.IsAbs(value) {
		if base == "" {
			return ""
		}
		value = filepath.Join(base, value)
	}
	value = filepath.Clean(value)
	if resolved, err := filepath.EvalSymlinks(value); err == nil {
		value = resolved
	}
	return filepath.ToSlash(value)
}

// Identity includes every supplied config file/directory and the core data
// directory. Unidentified or extra configuration must not be silently adopted.
func coreProcessIdentity(args []string, base string) ([]string, bool) {
	values := map[string][]string{}
	names := map[string]string{"-c": "config", "--config": "config", "-C": "config-directory", "--config-directory": "config-directory", "-D": "directory", "--directory": "directory"}
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		option, value, assigned := strings.Cut(args[i], "=")
		// pflag also accepts -c/path and -C/path; ignoring these could hide
		// extra configuration belonging to another installation.
		if len(args[i]) > 2 && args[i][0] == '-' && args[i][1] != '-' {
			if _, known := names[args[i][:2]]; known {
				option = args[i][:2]
				value = strings.TrimPrefix(args[i][2:], "=")
				assigned = true
			}
		}
		name, ok := names[option]
		if !ok {
			continue
		}
		if !assigned {
			i++
			if i >= len(args) {
				return nil, false
			}
			value = args[i]
		}
		if value == "" || (name == "config" && value == "stdin") {
			return nil, false
		}
		values[name] = append(values[name], value)
	}
	if len(values["directory"]) > 1 {
		return nil, false
	}
	directory := base
	if len(values["directory"]) == 1 {
		directory = canonicalProcessPath(values["directory"][0], base)
	}
	identity := []string{}
	if len(values["directory"]) == 1 {
		identity = append(identity, "directory="+directory)
	}
	for _, name := range []string{"config", "config-directory"} {
		for _, value := range values[name] {
			path := canonicalProcessPath(value, directory)
			if path == "" {
				return nil, false
			}
			identity = append(identity, name+"="+path)
		}
	}
	return identity, len(identity) > 0
}

func processMatchesCore(pid int32, expectedPath string, expectedArgs []string) bool {
	if !processMatchesExecutable(pid, expectedPath) {
		return false
	}
	proc, err := process.NewProcess(pid)
	if err != nil {
		return false
	}
	args, err := proc.CmdlineSlice()
	if err != nil || len(args) < 2 {
		return false
	}
	cwd, err := proc.Cwd()
	if err != nil {
		cwd = ""
	}
	base, err := os.Getwd()
	if err != nil {
		return false
	}
	expected, ok := coreProcessIdentity(expectedArgs, base)
	if !ok {
		return false
	}
	actual, ok := coreProcessIdentity(args[1:], cwd)
	match := func(actual []string, valid bool) bool {
		if !valid || len(expected) != len(actual) {
			return false
		}
		for i := range expected {
			if expected[i] != actual[i] {
				return false
			}
		}
		return true
	}
	if match(actual, ok) {
		return true
	}
	// sing-box chdirs before loading its config. A relative -D in argv must
	// not be applied twice to the resulting /proc cwd. Only retry against our
	// launch base when the process is already in the expected data directory.
	for _, identity := range expected {
		if directory, found := strings.CutPrefix(identity, "directory="); found && canonicalProcessPath(cwd, "") == directory {
			actual, ok = coreProcessIdentity(args[1:], base)
			return match(actual, ok)
		}
	}
	return false
}

func watchExistingCoreExit(a *App, pid int, endEvent string, pidPath string) {
	owned := a.coreProcess
	expectedCreateTime := a.coreStartTime
	if expectedCreateTime == 0 {
		if proc, err := process.NewProcess(int32(pid)); err == nil {
			expectedCreateTime, _ = proc.CreateTime()
		}
	}
	go func() {
		processHandle, err := os.FindProcess(pid)
		if err != nil {
			a.EventsEmit(endEvent, err.Error())
			return
		}

		defer processHandle.Release()
		if err := waitForProcessExit(processHandle, expectedCreateTime); err != nil {
			a.EventsEmit(endEvent, err.Error())
			return
		}

		if pidPath != "" {
			coreStartMu.Lock()
			if a.coreProcess == owned {
				a.rememberCore(nil)
				removePIDIfCurrent(pidPath, pid)
			}
			coreStartMu.Unlock()
		}
		a.EventsEmit(endEvent)
	}()
}

func waitForProcessExit(processHandle *os.Process, expectedCreateTime int64) error {
	interval := 10 * time.Millisecond
	maxInterval := 1 * time.Second

	for {
		alive, err := IsProcessAlive(processHandle)
		if err != nil {
			return fmt.Errorf("failed to check status of process %d: %w", processHandle.Pid, err)
		}
		if !alive {
			return nil
		}
		if expectedCreateTime > 0 {
			proc, err := process.NewProcess(int32(processHandle.Pid))
			if err != nil {
				return nil
			}
			started, err := proc.CreateTime()
			if err != nil || started != expectedCreateTime {
				return nil
			}
		}

		time.Sleep(interval)
		interval = min(time.Duration(interval*2), maxInterval)
	}
}
