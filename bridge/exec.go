package bridge

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	sysruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	psnet "github.com/shirou/gopsutil/v3/net"
	"github.com/shirou/gopsutil/v3/process"
)

func (a *App) Exec(path string, args []string, options ExecOptions) FlagResult {
	log.Printf("Exec: %s (%d args)", path, len(args))

	exePath := resolvePath(path)

	if _, err := os.Stat(exePath); os.IsNotExist(err) {
		exePath = path
	}

	cmd := exec.Command(exePath, args...)
	SetCmdWindowHidden(cmd)

	if options.WorkingDirectory != "" {
		cmd.Dir = resolvePath(options.WorkingDirectory)
	}
	cmd.Env = os.Environ()

	for key, value := range options.Env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}

	out, err := cmd.CombinedOutput()

	output := strings.TrimSpace(DecodeCommandOutput(out))

	if err != nil {
		if output == "" {
			output = err.Error()
		}
		return FlagResult{false, output}
	}

	return FlagResult{true, output}
}

func (a *App) ExecBackground(path string, args []string, outEvent string, endEvent string, options ExecOptions) FlagResult {
	log.Printf("ExecBackground: %s (%d args)", path, len(args))

	exePath := resolvePath(path)
	pidPath := ""
	logPath := ""

	if _, err := os.Stat(exePath); os.IsNotExist(err) {
		exePath = path
	}

	if options.PidFile != "" {
		pidPath = resolvePath(options.PidFile)
	}

	lockedCoreStart := isCoreExecRequest(path, options)
	if lockedCoreStart {
		coreStartMu.Lock()
		defer coreStartMu.Unlock()
		if pid := a.locateCore(path, args, pidPath); pid > 0 {
			if options.requireNew {
				return FlagResult{false, "a managed core is already running"}
			}
			if endEvent != "" {
				watchExistingCoreExit(a, pid, endEvent, pidPath)
			}
			return FlagResult{true, strconv.Itoa(pid)}
		}
	}

	done := make(chan struct{})
	outputDone := make(chan struct{})
	cmd := exec.Command(exePath, args...)
	SetCmdWindowHidden(cmd)

	if options.WorkingDirectory != "" {
		cmd.Dir = resolvePath(options.WorkingDirectory)
	}
	cmd.Env = os.Environ()

	for key, value := range options.Env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}

	var stdout io.ReadCloser
	var err error
	var logFile *os.File
	var initialLogOffset int64

	switch {
	case options.LogFile != "":
		logPath = resolvePath(options.LogFile)
		if lockedCoreStart && regexpCoreLogName.MatchString(filepath.Base(logPath)) {
			logPath = logFilePath("core", time.Now())
			// On filesystems without online rotation, archive a large file at
			// a safe launch boundary, before the new process inherits it.
			if info, statErr := os.Lstat(logPath); statErr == nil && info.Mode().IsRegular() && info.Size() >= coreLogRotateBytes && activeCoreLogPath() != logPath {
				if err := os.Rename(logPath, logPath+"."+strconv.FormatInt(time.Now().UnixNano(), 10)); err != nil {
					log.Printf("Core log rotation deferred: %v", err)
				}
			}
		}
		if err := os.MkdirAll(filepath.Dir(logPath), os.ModePerm); err != nil {
			return FlagResult{false, err.Error()}
		}
		if err := cleanupExpiredLogs(currentConfig().Log.RetentionDays, time.Now()); err != nil {
			return FlagResult{false, err.Error()}
		}

		logFile, err = os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return FlagResult{false, err.Error()}
		}
		if err := logFile.Chmod(0o600); err != nil {
			logFile.Close()
			return FlagResult{false, err.Error()}
		}
		if info, statErr := logFile.Stat(); statErr == nil {
			initialLogOffset = info.Size()
		}
		defer logFile.Close()

		cmd.Stdout = logFile
		cmd.Stderr = logFile

	case outEvent != "":
		stdout, err = cmd.StdoutPipe()
		if err != nil {
			return FlagResult{false, err.Error()}
		}
		cmd.Stderr = cmd.Stdout
	}

	var inputs coreInputs
	if lockedCoreStart {
		inputs = snapshotCoreInputs(coreLaunch{path, args, options.Env}, cmd.Dir)
	}
	if err := cmd.Start(); err != nil {
		return FlagResult{false, err.Error()}
	}

	var owned *os.Process
	pid := strconv.Itoa(cmd.Process.Pid)
	if lockedCoreStart {
		handle, err := os.FindProcess(cmd.Process.Pid)
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return FlagResult{false, err.Error()}
		}
		owned = handle
		a.rememberCore(handle)
		a.coreInputs = inputs
	}

	if pidPath != "" {
		if err := atomicWriteFile(pidPath, []byte(pid), 0o600); err != nil {
			_ = SendExitSignal(cmd.Process)
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if owned != nil {
				a.rememberCore(nil)
			}
			return FlagResult{false, err.Error()}
		}
	}

	if outEvent != "" {
		if logPath != "" {
			go tailAndEmitLogFileFromOffset(a, logPath, initialLogOffset, outEvent, options, done, outputDone)
		} else {
			go scanAndEmitOutput(a, stdout, outEvent, options, outputDone)
		}
	} else {
		close(outputDone)
	}

	go func() {
		var err error
		if stdout != nil {
			<-outputDone
			err = cmd.Wait()
			close(done)
		} else {
			err = cmd.Wait()
			close(done)
			<-outputDone
		}

		if pidPath != "" {
			coreStartMu.Lock()
			if owned == nil || a.coreProcess == owned {
				removePIDIfCurrent(pidPath, cmd.Process.Pid)
				if owned != nil {
					a.rememberCore(nil)
				}
			}
			coreStartMu.Unlock()
		}
		if endEvent != "" {
			if err != nil {
				a.EventsEmit(endEvent, err.Error())
				return
			}
			a.EventsEmit(endEvent)
		}
	}()

	return FlagResult{true, pid}
}

func (a *App) ProcessInfo(pid int32) FlagResult {
	log.Printf("ProcessInfo: %d", pid)

	proc, err := process.NewProcess(pid)
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	name, err := proc.Name()
	if err == nil && name != "" {
		return FlagResult{true, name}
	}

	exePath, exeErr := proc.Exe()
	if exeErr == nil && exePath != "" {
		return FlagResult{true, filepath.Base(exePath)}
	}

	cmdline, cmdlineErr := proc.CmdlineSlice()
	if cmdlineErr == nil && len(cmdline) > 0 && cmdline[0] != "" {
		return FlagResult{true, filepath.Base(cmdline[0])}
	}

	errs := []string{}
	if err != nil {
		errs = append(errs, "name: "+err.Error())
	}
	if exeErr != nil {
		errs = append(errs, "exe: "+exeErr.Error())
	}
	if cmdlineErr != nil {
		errs = append(errs, "cmdline: "+cmdlineErr.Error())
	}

	if len(errs) == 0 {
		return FlagResult{false, "failed to resolve process info"}
	}

	return FlagResult{false, strings.Join(errs, "; ")}
}

func (a *App) ProcessMemory(pid int32) FlagResult {
	log.Printf("ProcessMemory: %d", pid)

	proc, err := process.NewProcess(pid)
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	memInfo, err := proc.MemoryInfo()
	if err == nil && memInfo != nil {
		return FlagResult{true, strconv.FormatUint(memInfo.RSS, 10)}
	}

	if sysruntime.GOOS == "darwin" {
		rss, fallbackErr := getDarwinProcessRSS(pid)
		if fallbackErr == nil {
			return FlagResult{true, strconv.FormatUint(rss, 10)}
		}
		return FlagResult{false, fmt.Sprintf("memory info: %v; ps fallback: %v", err, fallbackErr)}
	}

	return FlagResult{false, err.Error()}
}

func (a *App) FindListeningProcess(port uint32) FlagResult {
	log.Printf("FindListeningProcess: %d", port)

	connections, err := psnet.Connections("tcp")
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	for _, conn := range connections {
		if conn.Status == "LISTEN" && conn.Laddr.Port == port && conn.Pid > 0 {
			return FlagResult{true, strconv.Itoa(int(conn.Pid))}
		}
	}

	connections, err = psnet.Connections("tcp6")
	if err == nil {
		for _, conn := range connections {
			if conn.Status == "LISTEN" && conn.Laddr.Port == port && conn.Pid > 0 {
				return FlagResult{true, strconv.Itoa(int(conn.Pid))}
			}
		}
	}

	return FlagResult{false, "process not found"}
}

func (a *App) KillProcess(pid int, timeout int) FlagResult {
	log.Printf("KillProcess: %d %d", pid, timeout)
	if pid <= 1 {
		return FlagResult{false, "refusing to signal an invalid or system process"}
	}
	if pid == os.Getpid() {
		return FlagResult{false, "refusing to signal the WebUI service process"}
	}
	if timeout <= 0 {
		timeout = 10
	}
	if timeout > 300 {
		return FlagResult{false, "timeout must not exceed 300 seconds"}
	}

	process, err := os.FindProcess(pid)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	defer process.Release()

	if err := SendExitSignal(process); err != nil {
		log.Printf("SendExitSignal Err: %s", err.Error())
	}

	if err := waitForProcessExitWithTimeout(process, timeout); err != nil {
		return FlagResult{false, err.Error()}
	}

	return FlagResult{true, "Success"}
}

func waitForProcessExitWithTimeout(process *os.Process, timeoutSeconds int) error {
	return waitForProcessExitBeforeKill(process, timeoutSeconds, nil)
}

func waitForProcessExitBeforeKill(process *os.Process, timeoutSeconds int, sameProcess func() bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSeconds)*time.Second)
	defer cancel()

	interval := 10 * time.Millisecond
	maxInterval := 1000 * time.Millisecond

	for {
		select {
		case <-ctx.Done():
			if sameProcess != nil && !sameProcess() {
				return fmt.Errorf("core ownership changed before forced stop")
			}
			if killErr := process.Kill(); killErr != nil {
				return fmt.Errorf(
					"timed out after %d seconds waiting for process %d, and failed to kill it: %w",
					timeoutSeconds,
					process.Pid,
					killErr,
				)
			}
			killDeadline := time.Now().Add(2 * time.Second)
			for {
				alive, err := IsProcessAlive(process)
				if err != nil {
					return fmt.Errorf(
						"timed out after %d seconds waiting for process %d, killed it, but failed to verify exit: %w",
						timeoutSeconds,
						process.Pid,
						err,
					)
				}
				if !alive {
					return nil
				}
				if time.Now().After(killDeadline) {
					return fmt.Errorf(
						"timed out after %d seconds waiting for process %d, killed it, but it did not exit within 2s",
						timeoutSeconds,
						process.Pid,
					)
				}
				time.Sleep(50 * time.Millisecond)
			}

		default:
			alive, err := IsProcessAlive(process)
			if err != nil {
				return fmt.Errorf("failed to check status of process %d: %w", process.Pid, err)
			}
			if !alive {
				return nil
			}

			time.Sleep(interval)
			interval = min(time.Duration(interval*2), maxInterval)
		}
	}
}

func getDarwinProcessRSS(pid int32) (uint64, error) {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(int(pid))).CombinedOutput()
	if err != nil {
		output := strings.TrimSpace(string(out))
		if output == "" {
			return 0, err
		}
		return 0, fmt.Errorf("%v: %s", err, output)
	}

	rssKB := strings.TrimSpace(string(out))
	if rssKB == "" {
		return 0, fmt.Errorf("empty rss output")
	}

	rss, err := strconv.ParseUint(rssKB, 10, 64)
	if err != nil {
		return 0, err
	}

	return rss * 1024, nil
}

func scanAndEmitOutput(a *App, reader io.Reader, outEvent string, options ExecOptions, outputDone chan<- struct{}) {
	defer close(outputDone)

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	stopOutput := false

	for scanner.Scan() {
		text := DecodeCommandOutput(scanner.Bytes())

		if !stopOutput {
			a.EventsEmit(outEvent, text)

			if options.StopOutputKeyword != "" && strings.Contains(text, options.StopOutputKeyword) {
				stopOutput = true
			}
		}
	}

	_ = scanner.Err()
}

func tailAndEmitLogFile(a *App, path string, outEvent string, options ExecOptions, done <-chan struct{}, outputDone chan<- struct{}) {
	tailAndEmitLogFileFromOffset(a, path, 0, outEvent, options, done, outputDone)
}

func tailAndEmitLogFileFromOffset(a *App, path string, initialOffset int64, outEvent string, options ExecOptions, done <-chan struct{}, outputDone chan<- struct{}) {
	defer close(outputDone)

	offset := initialOffset
	pending := ""
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	emitLine := func(text string) bool {
		text = DecodeCommandOutput([]byte(text))
		text = strings.TrimRight(text, "\r")

		if text == "" {
			return false
		}

		a.EventsEmit(outEvent, text)
		return options.StopOutputKeyword != "" && strings.Contains(text, options.StopOutputKeyword)
	}

	readNewContent := func(flush bool) bool {
		data, nextOffset, err := readFileRange(path, offset)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				log.Printf("Failed to read log file %s: %v", path, err)
			}
			return false
		}

		if len(data) == 0 {
			if flush && pending != "" {
				return emitLine(pending)
			}
			offset = nextOffset
			return false
		}

		offset = nextOffset
		chunk := pending + string(data)
		lines := strings.Split(chunk, "\n")
		pending = lines[len(lines)-1]

		if slices.ContainsFunc(lines[:len(lines)-1], emitLine) {
			pending = ""
			return true
		}

		if flush && pending != "" {
			if emitLine(pending) {
				pending = ""
				return true
			}
			pending = ""
		}

		return false
	}

	for {
		select {
		case <-done:
			_ = readNewContent(true)
			return
		case <-ticker.C:
			if readNewContent(false) {
				return
			}
		}
	}
}

func readFileRange(path string, offset int64) ([]byte, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, offset, err
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return nil, offset, err
	}

	size := stat.Size()
	if offset > size {
		offset = size
	}
	if size == offset {
		return nil, offset, nil
	}

	buf := make([]byte, size-offset)
	n, err := file.ReadAt(buf, offset)
	if err != nil && err != io.EOF {
		return nil, offset, err
	}

	return buf[:n], offset + int64(n), nil
}
