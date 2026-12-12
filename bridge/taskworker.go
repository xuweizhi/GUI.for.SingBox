package bridge

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cron "github.com/robfig/cron/v3"
	"gopkg.in/yaml.v3"
)

const (
	scheduledTasksFilePath           = "data/scheduledtasks.yaml"
	subscribesFilePath               = "data/subscribes.yaml"
	profilesFilePath                 = "data/profiles.yaml"
	pluginsFilePath                  = "data/plugins.yaml"
	pluginHubFilePath                = "data/.cache/plugin-list.json"
	rulesetsFilePath                 = "data/rulesets.yaml"
	scheduledTaskWorkerScriptSrc     = "taskworker/worker.mjs"
	scheduledTaskWorkerScriptDst     = "data/.cache/taskworker/worker.mjs"
	scheduledTaskWorkerGenerationSrc = "frontend/dist/taskworker/generation.mjs"
	scheduledTaskWorkerGenerationDst = "data/.cache/taskworker/generation.mjs"
	scheduledTaskWorkerYamlSrc       = "frontend/dist/taskworker/yaml.mjs"
	scheduledTaskWorkerYamlDst       = "data/.cache/taskworker/yaml.mjs"
	scheduledTaskWorkerProxyUtilsSrc = "frontend/src/vendor/proxy-utils.esm.mjs"
	scheduledTaskWorkerProxyUtilsDst = "data/.cache/taskworker/proxy-utils.esm.mjs"
	scheduledTaskLogEventName        = "scheduledTaskLog"
	scheduledTaskLogFileCategory     = "scheduledtasks"
	scheduledTaskWorkerLogsMaxLen    = 200
	defaultSubscribeScript           = "const onSubscribe = async (proxies, subscription) => {\n  return { proxies, subscription }\n}"
	subscriptionEncryptionHeader     = "Subscription-Encryption"
	subscriptionEncryptionValue      = "true"
)

var goScheduledTaskTypes = map[string]struct{}{
	"update::subscription":                          {},
	"update::all::subscription":                     {},
	"update::all::subscription::sync-outbound-refs": {},
	"update::plugin":                                {},
	"update::all::plugin":                           {},
	"update::ruleset":                               {},
	"update::all::ruleset":                          {},
}

var subscriptionShareLinkPattern = regexp.MustCompile(`(?i)^(?:ss|ssr|vmess|vless|trojan|hysteria2?|hy2|tuic|wireguard|anytls)://`)
var scheduledTasksFileMu sync.Mutex

type scheduledTaskConfig struct {
	Extra         map[string]any `json:"-" yaml:",inline"`
	ID            string         `json:"id" yaml:"id"`
	Name          string         `json:"name" yaml:"name"`
	Type          string         `json:"type" yaml:"type"`
	Subscriptions []string       `json:"subscriptions" yaml:"subscriptions"`
	Rulesets      []string       `json:"rulesets" yaml:"rulesets"`
	Plugins       []string       `json:"plugins" yaml:"plugins"`
	Script        string         `json:"script" yaml:"script"`
	Cron          string         `json:"cron" yaml:"cron"`
	Notification  bool           `json:"notification" yaml:"notification"`
	Disabled      bool           `json:"disabled" yaml:"disabled"`
	LastTime      int64          `json:"lastTime" yaml:"lastTime"`
}

type rulesetConfig struct {
	Extra      map[string]any `json:"-" yaml:",inline"`
	ID         string         `json:"id" yaml:"id"`
	Name       string         `json:"name" yaml:"name"`
	UpdateTime int64          `json:"updateTime" yaml:"updateTime"`
	Disabled   bool           `json:"disabled" yaml:"disabled"`
	Type       string         `json:"type" yaml:"type"`
	Format     string         `json:"format" yaml:"format"`
	Path       string         `json:"path" yaml:"path"`
	URL        string         `json:"url" yaml:"url"`
	Count      int            `json:"count" yaml:"count"`
}

type subscriptionProxyConfig struct {
	Kind  string         `json:"kind,omitempty" yaml:"kind,omitempty"`
	Extra map[string]any `json:"-" yaml:",inline"`
	ID    string         `json:"id" yaml:"id"`
	Tag   string         `json:"tag" yaml:"tag"`
	Type  string         `json:"type" yaml:"type"`
}

type subscriptionConfig struct {
	UpdatePolicy        string                    `json:"updatePolicy,omitempty" yaml:"updatePolicy,omitempty"`
	LastDiff            *subscriptionDiff         `json:"lastDiff,omitempty" yaml:"lastDiff,omitempty"`
	PreferOutboundDns   bool                      `json:"preferOutboundDns" yaml:"preferOutboundDns"`
	OutboundDns         []string                  `json:"outboundDns" yaml:"outboundDns"`
	ImportedDns         *subscriptionDNSConfig    `json:"importedDns,omitempty" yaml:"importedDns,omitempty"`
	Extra               map[string]any            `json:"-" yaml:",inline"`
	ID                  string                    `json:"id" yaml:"id"`
	Name                string                    `json:"name" yaml:"name"`
	Upload              int64                     `json:"upload" yaml:"upload"`
	Download            int64                     `json:"download" yaml:"download"`
	Total               int64                     `json:"total" yaml:"total"`
	Expire              int64                     `json:"expire" yaml:"expire"`
	Announcement        string                    `json:"announcement,omitempty" yaml:"announcement,omitempty"`
	AnnouncementAt      int64                     `json:"announcementAt,omitempty" yaml:"announcementAt,omitempty"`
	UsageSnapshotFields []string                  `json:"usageSnapshotFields,omitempty" yaml:"usageSnapshotFields,omitempty"`
	UsageFields         []string                  `json:"usageFields,omitempty" yaml:"usageFields,omitempty"`
	UsageUpdatedAt      int64                     `json:"usageUpdatedAt,omitempty" yaml:"usageUpdatedAt,omitempty"`
	UpdateTime          int64                     `json:"updateTime" yaml:"updateTime"`
	Type                string                    `json:"type" yaml:"type"`
	URL                 string                    `json:"url" yaml:"url"`
	Website             string                    `json:"website" yaml:"website"`
	DecryptPassword     string                    `json:"decryptPassword" yaml:"decryptPassword"`
	Path                string                    `json:"path" yaml:"path"`
	Include             string                    `json:"include" yaml:"include"`
	Exclude             string                    `json:"exclude" yaml:"exclude"`
	IncludeProtocol     string                    `json:"includeProtocol" yaml:"includeProtocol"`
	ExcludeProtocol     string                    `json:"excludeProtocol" yaml:"excludeProtocol"`
	ProxyPrefix         string                    `json:"proxyPrefix" yaml:"proxyPrefix"`
	RequestProxyMode    string                    `json:"requestProxyMode" yaml:"requestProxyMode"`
	CustomProxy         string                    `json:"customProxy" yaml:"customProxy"`
	Disabled            bool                      `json:"disabled" yaml:"disabled"`
	InSecure            bool                      `json:"inSecure" yaml:"inSecure"`
	Proxies             []subscriptionProxyConfig `json:"proxies" yaml:"proxies"`
	RequestMethod       string                    `json:"requestMethod" yaml:"requestMethod"`
	RequestTimeout      int                       `json:"requestTimeout" yaml:"requestTimeout"`
	Header              subscriptionHeaderConfig  `json:"header" yaml:"header"`
	Script              string                    `json:"script" yaml:"script"`
}

type profileOutboundRefConfig struct {
	Extra map[string]any `json:"-" yaml:",inline"`
	ID    string         `json:"id" yaml:"id"`
	Tag   string         `json:"tag" yaml:"tag"`
	Type  string         `json:"type" yaml:"type"`
}

type profileOutboundConfig struct {
	Extra     map[string]any             `json:"-" yaml:",inline"`
	ID        string                     `json:"id" yaml:"id"`
	Tag       string                     `json:"tag" yaml:"tag"`
	Type      string                     `json:"type" yaml:"type"`
	Outbounds []profileOutboundRefConfig `json:"outbounds" yaml:"outbounds"`
}

type profileConfig struct {
	Extra     map[string]any          `json:"-" yaml:",inline"`
	ID        string                  `json:"id" yaml:"id"`
	Outbounds []profileOutboundConfig `json:"outbounds" yaml:"outbounds"`
}

type pluginConfigurationConfig struct {
	Extra       map[string]any `json:"-" yaml:",inline"`
	ID          string         `json:"id" yaml:"id"`
	Title       string         `json:"title" yaml:"title"`
	Description string         `json:"description" yaml:"description"`
	Key         string         `json:"key" yaml:"key"`
	Component   string         `json:"component" yaml:"component"`
	Value       any            `json:"value" yaml:"value"`
	Options     any            `json:"options" yaml:"options"`
}

type pluginConfig struct {
	Extra         map[string]any               `json:"-" yaml:",inline"`
	ID            string                       `json:"id" yaml:"id"`
	Version       string                       `json:"version" yaml:"version"`
	Name          string                       `json:"name" yaml:"name"`
	Description   string                       `json:"description" yaml:"description"`
	Type          string                       `json:"type" yaml:"type"`
	URL           string                       `json:"url" yaml:"url"`
	Path          string                       `json:"path" yaml:"path"`
	Triggers      []string                     `json:"triggers" yaml:"triggers"`
	Tags          []string                     `json:"tags" yaml:"tags"`
	HasUI         bool                         `json:"hasUI" yaml:"hasUI"`
	Group         string                       `json:"group" yaml:"group"`
	Menus         map[string]string            `json:"menus" yaml:"menus"`
	Context       map[string]map[string]string `json:"context" yaml:"context"`
	Configuration []pluginConfigurationConfig  `json:"configuration" yaml:"configuration"`
	Disabled      bool                         `json:"disabled" yaml:"disabled"`
	Status        int                          `json:"status" yaml:"status"`
}

type backendNetworkSettings struct {
	RequestProxyMode string `yaml:"requestProxyMode"`
	CustomProxy      string `yaml:"customProxy"`
	Kernel           struct {
		Profile string `yaml:"profile"`
	} `yaml:"kernel"`
}

type scheduledTaskWorkerResultItem struct {
	Changes *subscriptionCounts `json:"changes,omitempty"`
	OK      bool                `json:"ok"`
	Result  string              `json:"result"`
}

type scheduledTaskWorkerLogRecord struct {
	Application *subscriptionApplication        `json:"application,omitempty"`
	Source      string                          `json:"source,omitempty"`
	Type        string                          `json:"type,omitempty"`
	ID          string                          `json:"id"`
	Name        string                          `json:"name"`
	StartTime   int64                           `json:"startTime"`
	EndTime     int64                           `json:"endTime"`
	Result      []scheduledTaskWorkerResultItem `json:"result"`
}

type scheduledTaskWorkerInfo struct {
	Available      bool     `json:"available"`
	NodePath       string   `json:"nodePath"`
	SupportedTypes []string `json:"supportedTypes"`
	ManagedTaskIDs []string `json:"managedTaskIds"`
}

type scheduledTaskWorkerMessage struct {
	Type   string          `json:"type,omitempty"`
	ID     string          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

type scheduledTaskWorkerResponse struct {
	Result json.RawMessage
	Error  string
}

type scheduledTaskWorkerPluginUpdate struct {
	ID     string `json:"id"`
	Status int    `json:"status"`
}

type scheduledTaskWorkerSupervisor struct {
	app *App

	startMu         sync.Mutex
	reloadMu        sync.Mutex
	writeMu         sync.Mutex
	processDone     chan struct{}
	managedTaskIDs  []string
	localTaskClaims map[string]int64
	mu              sync.Mutex
	cmd             *exec.Cmd
	stdin           io.WriteCloser
	procCancel      context.CancelFunc
	pending         map[string]chan scheduledTaskWorkerResponse
	supportedTypes  map[string]struct{}
	nodePath        string
	available       bool
	requestCounter  uint64

	scheduler *cron.Cron
	logs      []scheduledTaskWorkerLogRecord
}

func (a *App) taskWorker() *scheduledTaskWorkerSupervisor {
	a.workerOnce.Do(func() {
		if a.TaskWorker != nil {
			return
		}
		a.TaskWorker = &scheduledTaskWorkerSupervisor{
			app:            a,
			pending:        map[string]chan scheduledTaskWorkerResponse{},
			supportedTypes: map[string]struct{}{},
		}
	})
	return a.TaskWorker
}

func (a *App) StartScheduledTaskWorker() error {
	return a.taskWorker().reloadFromDisk()
}

func (a *App) StopScheduledTaskWorker() {
	a.taskWorker().stop()
}

func (a *App) GetScheduledTaskWorkerStatus() FlagResult {
	worker := a.taskWorker()
	if err := worker.ensureStarted(); err != nil {
		log.Printf("Scheduled task worker unavailable: %v", err)
	}

	data, err := json.Marshal(worker.info())
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	return FlagResult{true, string(data)}
}

func (a *App) GetScheduledTaskWorkerLogs() FlagResult {
	logs, err := loadScheduledTaskWorkerLogs()
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	data, err := json.Marshal(logs)
	if err != nil {
		return FlagResult{false, err.Error()}
	}
	return FlagResult{true, string(data)}
}

func (a *App) ClearScheduledTaskWorkerLogs() FlagResult {
	a.taskWorker().clearLogs()
	if err := clearScheduledTaskWorkerLogs(); err != nil {
		return FlagResult{false, err.Error()}
	}
	return FlagResult{true, "Success"}
}

func (a *App) RecordScheduledTaskLog(payload string) FlagResult {
	var record scheduledTaskWorkerLogRecord
	if err := json.Unmarshal([]byte(payload), &record); err != nil {
		return FlagResult{false, err.Error()}
	}
	if err := validateScheduledTaskLogRecord(record); err != nil {
		return FlagResult{false, err.Error()}
	}
	if record.ID != "" {
		dataMutationMu.Lock()
		err := updateScheduledTaskLastTime(record.ID, record.StartTime)
		dataMutationMu.Unlock()
		if err != nil {
			return FlagResult{false, err.Error()}
		}
	}
	record.Source = "frontend"
	if record.Type == "" {
		if tasks, err := loadScheduledTasks(); err == nil {
			for _, task := range tasks {
				if task.ID == record.ID {
					record.Type = task.Type
					break
				}
			}
		}
	}
	a.taskWorker().recordLog(record)
	return FlagResult{true, "Success"}
}

func (a *App) ReloadScheduledTaskWorker() FlagResult {
	if err := a.taskWorker().reloadFromDisk(); err != nil {
		return FlagResult{false, err.Error()}
	}
	return FlagResult{true, "Success"}
}

func (a *App) RunScheduledTaskWorker(id string) FlagResult {
	worker := a.taskWorker()
	tasks, err := loadScheduledTasks()
	if err != nil {
		return FlagResult{false, err.Error()}
	}

	var task *scheduledTaskConfig
	for i := range tasks {
		if tasks[i].ID == id {
			task = &tasks[i]
			break
		}
	}

	if task == nil {
		return FlagResult{false, "scheduled task not found"}
	}
	if task.Disabled {
		return FlagResult{false, "scheduled task is disabled"}
	}
	if _, native := goScheduledTaskTypes[task.Type]; !native {
		if err := worker.ensureStarted(); err != nil {
			return FlagResult{false, err.Error()}
		}
	}
	if !worker.supportsType(task.Type) {
		return FlagResult{false, "scheduled task type is not handled by the backend runtime"}
	}
	if err := worker.validateBackendTaskSupport(*task); err != nil {
		return FlagResult{false, err.Error()}
	}

	if _, err := worker.executeTask(*task); err != nil {
		return FlagResult{false, err.Error()}
	}

	return FlagResult{true, "Success"}
}

// Only one connected browser may execute a given scheduled occurrence. Manual
// runs bypass this claim. A late callback cannot replay an older occurrence.
func (w *scheduledTaskWorkerSupervisor) claimLocalTask(id, spec string, occurrence int64) (bool, error) {
	w.reloadMu.Lock()
	defer w.reloadMu.Unlock()
	tasks, err := loadScheduledTasks()
	if err != nil {
		return false, err
	}
	active := slices.ContainsFunc(tasks, func(task scheduledTaskConfig) bool {
		return task.ID == id && task.Cron == spec && !task.Disabled
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	if !active || slices.Contains(w.managedTaskIDs, id) || occurrence <= w.localTaskClaims[id] {
		return false, nil
	}
	if w.localTaskClaims == nil {
		w.localTaskClaims = make(map[string]int64)
	}
	w.localTaskClaims[id] = occurrence
	return true, nil
}

func (w *scheduledTaskWorkerSupervisor) info() scheduledTaskWorkerInfo {
	w.mu.Lock()
	defer w.mu.Unlock()

	supportedTypes := w.supportedTypesSliceLocked()
	return scheduledTaskWorkerInfo{
		Available:      len(supportedTypes) > 0,
		NodePath:       w.nodePath,
		SupportedTypes: supportedTypes,
		ManagedTaskIDs: append([]string{}, w.managedTaskIDs...),
	}
}

func (w *scheduledTaskWorkerSupervisor) snapshotLogs() []scheduledTaskWorkerLogRecord {
	w.mu.Lock()
	defer w.mu.Unlock()

	logs := make([]scheduledTaskWorkerLogRecord, len(w.logs))
	copy(logs, w.logs)
	return logs
}

func (w *scheduledTaskWorkerSupervisor) clearLogs() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.logs = nil
}

func appendScheduledTaskWorkerLog(record scheduledTaskWorkerLogRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return appendManagedLog(scheduledTaskLogFileCategory, string(data))
}

func loadScheduledTaskWorkerLogs() ([]scheduledTaskWorkerLogRecord, error) {
	dir := resolvePath(logsDirectory)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return []scheduledTaskWorkerLogRecord{}, nil
	}
	if err != nil {
		return nil, err
	}

	var files []string
	for _, entry := range entries {
		if entry.IsDir() || !managedLogPattern.MatchString(entry.Name()) || !strings.HasPrefix(entry.Name(), scheduledTaskLogFileCategory+"-") {
			continue
		}
		files = append(files, filepath.Join(dir, entry.Name()))
	}
	sort.Sort(sort.Reverse(sort.StringSlice(files)))

	logs := make([]scheduledTaskWorkerLogRecord, 0)
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		lines := strings.Split(string(data), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(lines[i])
			if line == "" {
				continue
			}
			var record scheduledTaskWorkerLogRecord
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				log.Printf("Invalid scheduled task log record in %s: %v", file, err)
				continue
			}
			logs = append(logs, record)
			if len(logs) >= scheduledTaskWorkerLogsMaxLen {
				return logs, nil
			}
		}
	}

	return logs, nil
}

func clearScheduledTaskWorkerLogs() error {
	dir := resolvePath(logsDirectory)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !managedLogPattern.MatchString(entry.Name()) || !strings.HasPrefix(entry.Name(), scheduledTaskLogFileCategory+"-") {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func validateScheduledTaskLogRecord(record scheduledTaskWorkerLogRecord) error {
	if strings.TrimSpace(record.Name) == "" {
		return errors.New("scheduled task log name is required")
	}
	if record.StartTime <= 0 {
		return errors.New("scheduled task log startTime is required")
	}
	if record.EndTime < record.StartTime {
		return errors.New("scheduled task log endTime must be greater than or equal to startTime")
	}
	return nil
}

func (w *scheduledTaskWorkerSupervisor) supportsType(taskType string) bool {
	if _, ok := goScheduledTaskTypes[taskType]; ok {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.supportedTypes[taskType]
	return ok
}

func (w *scheduledTaskWorkerSupervisor) supportedTypesSliceLocked() []string {
	types := make([]string, 0, len(goScheduledTaskTypes)+len(w.supportedTypes))
	for taskType := range goScheduledTaskTypes {
		types = append(types, taskType)
	}
	for taskType := range w.supportedTypes {
		types = append(types, taskType)
	}
	return types
}

func (w *scheduledTaskWorkerSupervisor) ensureStarted() error {
	if _, err := os.Stat(resolvePath(upgradeJournal)); !os.IsNotExist(err) {
		return errors.New("pending upgrade")
	}
	w.mu.Lock()
	if w.cmd != nil && w.available {
		w.mu.Unlock()
		return nil
	}
	w.mu.Unlock()

	w.startMu.Lock()
	defer w.startMu.Unlock()

	w.mu.Lock()
	if w.cmd != nil && w.available {
		w.mu.Unlock()
		return nil
	}
	w.mu.Unlock()

	nodePath, err := findNodeBinary()
	if err != nil {
		return err
	}

	scriptPath := resolvePath(scheduledTaskWorkerScriptDst)
	if _, statErr := os.Stat(scriptPath); statErr != nil {
		return fmt.Errorf("scheduled task worker script is missing: %w", statErr)
	}

	cmd := exec.Command(nodePath, scriptPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	procCtx, procCancel := context.WithCancel(context.Background())
	pipeWG := &sync.WaitGroup{}
	netWG := &sync.WaitGroup{}

	w.mu.Lock()
	w.cmd = cmd
	w.stdin = stdin
	w.procCancel = procCancel
	w.pending = map[string]chan scheduledTaskWorkerResponse{}
	w.nodePath = nodePath
	w.available = false
	done := make(chan struct{})
	w.processDone = done
	w.mu.Unlock()

	pipeWG.Add(2)
	go func() {
		defer pipeWG.Done()
		w.readLoop(stdout, cmd, procCtx, netWG)
	}()
	go func() {
		defer pipeWG.Done()
		w.readStderr(stderr)
	}()
	go w.waitLoop(cmd, pipeWG, netWG, done)

	initPayload := map[string]any{
		"basePath": Env.BasePath,
		"env": map[string]any{
			"appName":     Env.AppName,
			"appVersion":  Env.AppVersion,
			"basePath":    Env.BasePath,
			"os":          Env.OS,
			"arch":        Env.ARCH,
			"runtimeMode": Env.RuntimeMode,
		},
	}

	if _, err := w.callProcess("worker.init", initPayload, 10*time.Second); err != nil {
		w.failProcess(cmd, errors.New("scheduled task worker initialization failed"))
		return err
	}

	rawInfo, err := w.callProcess("worker.info", map[string]any{}, 10*time.Second)
	if err != nil {
		w.failProcess(cmd, errors.New("scheduled task worker initialization failed"))
		return err
	}

	var info scheduledTaskWorkerInfo
	if err := json.Unmarshal(rawInfo, &info); err != nil {
		w.failProcess(cmd, errors.New("scheduled task worker initialization failed"))
		return err
	}

	supportedTypes := make(map[string]struct{}, len(info.SupportedTypes))
	for _, taskType := range info.SupportedTypes {
		supportedTypes[taskType] = struct{}{}
	}

	w.mu.Lock()
	if w.cmd != cmd {
		w.mu.Unlock()
		return errors.New("scheduled task worker exited during initialization")
	}
	w.available = true
	w.supportedTypes = supportedTypes
	w.mu.Unlock()

	return nil
}

func (w *scheduledTaskWorkerSupervisor) stop() {
	w.startMu.Lock()
	defer w.startMu.Unlock()
	w.stopWithStartMuHeld()
}

func (w *scheduledTaskWorkerSupervisor) stopWithStartMuHeld() {
	w.reloadMu.Lock()
	w.stopScheduler()
	w.reloadMu.Unlock()
	w.mu.Lock()
	cmd, done := w.cmd, w.processDone
	w.mu.Unlock()
	if cmd == nil {
		if done != nil {
			<-done
		}
		return
	}
	_, _ = w.callProcess("worker.shutdown", map[string]any{}, 2*time.Second)
	w.failProcess(cmd, errors.New("scheduled task worker stopped"))
	if done != nil {
		<-done
	}
}

func (w *scheduledTaskWorkerSupervisor) reloadFromDisk() error {
	if err := w.ensureStarted(); err != nil {
		log.Printf("Scheduled task node worker unavailable, continuing with Go-native task types only: %v", err)
	}

	tasks, err := loadScheduledTasks()
	if err != nil {
		w.reloadMu.Lock()
		w.stopScheduler()
		w.reloadMu.Unlock()
		return err
	}

	return w.reloadTasks(tasks)
}

func (w *scheduledTaskWorkerSupervisor) reloadTasks(tasks []scheduledTaskConfig) error {
	w.reloadMu.Lock()
	defer w.reloadMu.Unlock()
	w.stopScheduler()
	managed := []string{}

	scheduler := cron.New(
		cron.WithSeconds(),
		cron.WithChain(cron.SkipIfStillRunning(cron.DefaultLogger)),
	)
	for _, task := range tasks {
		if task.Disabled || !w.supportsType(task.Type) {
			continue
		}
		if err := w.validateBackendTaskSupport(task); err != nil {
			log.Printf("Scheduled task [%s] stays on the local path: %v", task.Name, err)
			continue
		}

		spec, err := normalizeScheduledTaskSpec(task.Cron)
		if err != nil {
			log.Printf("Scheduled task [%s] skipped: %v", task.Name, err)
			continue
		}

		taskCopy := task
		_, err = scheduler.AddFunc(spec, func() {
			if _, runErr := w.executeTask(taskCopy); runErr != nil {
				log.Printf("Scheduled task [%s] failed: %v", taskCopy.Name, runErr)
			}
		})
		if err != nil {
			log.Printf("Failed to register scheduled task [%s]: %v", task.Name, err)
			continue
		}
		managed = append(managed, task.ID)
	}

	scheduler.Start()

	w.mu.Lock()
	w.scheduler = scheduler
	w.managedTaskIDs = managed
	w.mu.Unlock()

	return nil
}

func (w *scheduledTaskWorkerSupervisor) stopScheduler() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.scheduler != nil {
		w.scheduler.Stop()
	}
	w.scheduler = nil
	w.managedTaskIDs = nil
}

func (w *scheduledTaskWorkerSupervisor) executeTask(task scheduledTaskConfig) ([]scheduledTaskWorkerResultItem, error) {
	if _, err := os.Stat(resolvePath(upgradeJournal)); !os.IsNotExist(err) {
		return nil, errors.New("pending upgrade")
	}
	startTime := time.Now().UnixMilli()
	var op *operationEntry
	if w.app != nil && (task.Type == "update::subscription" || task.Type == "update::all::subscription" || task.Type == "update::all::subscription::sync-outbound-refs") {
		ops := w.app.operations()
		op, _, _ = ops.begin(nil, "scheduledSubscription", "", nil, false)
		ops.progress(op, "updating", nil, 0, 0)
	}
	var batch *subscriptionBatch
	result := func() []scheduledTaskWorkerResultItem {
		dataMutationMu.Lock()
		defer dataMutationMu.Unlock()
		batch = w.beginSubscriptionBatch(task)
		result := w.mutateTask(task, startTime)
		if batch != nil && batch.before != nil {
			batch.after = w.generationSnapshot()
		}
		return result
	}()
	// Network and conversion errors can include a provider URL or raw payload.
	// Keep the existing status format without persisting that text in task logs.
	if batch != nil {
		for i := range result {
			if !result[i].OK {
				result[i].Result = fmt.Sprintf("Subscription update failed (item %d). Check source and conversion settings.", i+1)
			}
		}
	}
	if op != nil {
		w.app.operations().progress(op, "applying", nil, len(result), len(result))
	}
	application := w.finishSubscriptionBatch(batch, result, op)
	items, err := w.finishTaskLog(task, startTime, result, application)
	if op != nil {
		failed := 0
		for _, item := range result {
			if !item.OK {
				failed++
			}
		}
		state := "succeeded"
		if err != nil || failed > 0 && failed == len(result) {
			state = "failed"
		} else if failed > 0 {
			state = "partial"
		} else if application != nil {
			switch application.State {
			case "restored", "failed", "recoveryFailed":
				state = application.State
			default:
				if application.Reason == "applyFailed" {
					state = "partial"
				}
			}
		}
		w.app.operations().finish(op, state, "", failed)
	}
	return items, err
}
func (w *scheduledTaskWorkerSupervisor) mutateTask(task scheduledTaskConfig, startTime int64) []scheduledTaskWorkerResultItem {

	if err := updateScheduledTaskLastTime(task.ID, startTime); err != nil {
		log.Printf("Failed to persist scheduled task lastTime [%s]: %v", task.Name, err)
	}

	var result []scheduledTaskWorkerResultItem
	if _, ok := goScheduledTaskTypes[task.Type]; ok {
		var err error
		result, err = w.runGoTask(task)
		if err != nil {
			result = []scheduledTaskWorkerResultItem{{OK: false, Result: err.Error()}}
		}
	} else {
		payload, payloadErr := w.buildWorkerTaskPayload(task)
		if payloadErr != nil {
			result = []scheduledTaskWorkerResultItem{{OK: false, Result: payloadErr.Error()}}
			return result
		}

		rawResult, err := w.call("task.run", payload, 2*time.Minute)
		if err != nil {
			result = []scheduledTaskWorkerResultItem{{OK: false, Result: err.Error()}}
		} else {
			var workerPayload struct {
				Result        []scheduledTaskWorkerResultItem   `json:"result"`
				PluginUpdates []scheduledTaskWorkerPluginUpdate `json:"pluginUpdates"`
			}
			if err := json.Unmarshal(rawResult, &workerPayload); err == nil && workerPayload.Result != nil {
				result = workerPayload.Result
				if applyErr := applyPluginStatusUpdates(workerPayload.PluginUpdates); applyErr != nil {
					result = append(result, scheduledTaskWorkerResultItem{OK: false, Result: applyErr.Error()})
				}
			} else if err := json.Unmarshal(rawResult, &result); err != nil {
				result = []scheduledTaskWorkerResultItem{{OK: false, Result: err.Error()}}
			}
		}
	}

	return result
}
func (w *scheduledTaskWorkerSupervisor) finishTaskLog(task scheduledTaskConfig, startTime int64, result []scheduledTaskWorkerResultItem, application *subscriptionApplication) ([]scheduledTaskWorkerResultItem, error) {
	record := scheduledTaskWorkerLogRecord{
		Application: application,
		Source:      "backend",
		Type:        task.Type,
		ID:          task.ID,
		Name:        task.Name,
		StartTime:   startTime,
		EndTime:     time.Now().UnixMilli(),
		Result:      result,
	}

	w.recordLog(record)

	failures := make([]string, 0)
	for _, item := range result {
		if !item.OK {
			failures = append(failures, item.Result)
		}
	}
	if len(failures) > 0 {
		return result, fmt.Errorf("scheduled task failed: %s", strings.Join(failures, "; "))
	}
	return result, nil
}

func (w *scheduledTaskWorkerSupervisor) appendLog(record scheduledTaskWorkerLogRecord) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.logs = append([]scheduledTaskWorkerLogRecord{record}, w.logs...)
	if len(w.logs) > scheduledTaskWorkerLogsMaxLen {
		w.logs = w.logs[:scheduledTaskWorkerLogsMaxLen]
	}
}

func (w *scheduledTaskWorkerSupervisor) recordLog(record scheduledTaskWorkerLogRecord) {
	if record.Result == nil {
		record.Result = []scheduledTaskWorkerResultItem{}
	}
	w.appendLog(record)
	if err := appendScheduledTaskWorkerLog(record); err != nil {
		log.Printf("Scheduled task log persist failed: %v", err)
	}
	if w.app == nil {
		return
	}
	w.app.EventsEmit(scheduledTaskLogEventName, record)
}

func (w *scheduledTaskWorkerSupervisor) call(method string, params any, timeout time.Duration) (json.RawMessage, error) {
	if err := w.ensureStarted(); err != nil {
		return nil, err
	}
	return w.callProcess(method, params, timeout)
}

const scheduledTaskWorkerMaxResponse = 16 << 20

func (w *scheduledTaskWorkerSupervisor) callProcess(method string, params any, timeout time.Duration) (json.RawMessage, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	requestID := fmt.Sprintf("worker-%d", atomic.AddUint64(&w.requestCounter, 1))
	payload, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	line, err := json.Marshal(scheduledTaskWorkerMessage{Type: "request", ID: requestID, Method: method, Params: payload})
	if err != nil {
		return nil, err
	}
	resultCh := make(chan scheduledTaskWorkerResponse, 1)
	w.mu.Lock()
	cmd, stdin := w.cmd, w.stdin
	if cmd == nil || stdin == nil {
		w.mu.Unlock()
		return nil, errors.New("scheduled task worker is not running")
	}
	w.pending[requestID] = resultCh
	w.mu.Unlock()
	// A full stdin pipe must not hold the state mutex or prevent timeout/recovery.
	go func() {
		w.writeMu.Lock()
		_, err := stdin.Write(append(line, '\n'))
		w.writeMu.Unlock()
		if err != nil {
			w.failProcess(cmd, fmt.Errorf("scheduled task worker write failed: %w", err))
		}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case response := <-resultCh:
		if response.Error != "" {
			return nil, errors.New(response.Error)
		}
		return response.Result, nil
	case <-timer.C:
		err := fmt.Errorf("scheduled task worker timed out on %s", method)
		w.failProcess(cmd, err)
		return nil, err
	}
}

// Only detach the process owning this reader/request. A late exit from an old
// worker must never clear a replacement's stdin, availability, or pending calls.
func (w *scheduledTaskWorkerSupervisor) failProcess(cmd *exec.Cmd, cause error) {
	w.mu.Lock()
	if w.cmd != cmd {
		w.mu.Unlock()
		return
	}
	pending, stdin, cancel := w.pending, w.stdin, w.procCancel
	w.cmd = nil
	w.stdin = nil
	w.procCancel = nil
	w.available = false
	w.supportedTypes = map[string]struct{}{}
	w.pending = map[string]chan scheduledTaskWorkerResponse{}
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if stdin != nil {
		_ = stdin.Close()
	}
	for _, ch := range pending {
		select {
		case ch <- scheduledTaskWorkerResponse{Error: cause.Error()}:
		default:
		}
	}
}

// Delegate plugin network operations to the same transport and download validation used by the UI.
func (w *scheduledTaskWorkerSupervisor) serveWorkerNetwork(cmd *exec.Cmd, ctx context.Context, msg scheduledTaskWorkerMessage) {
	if ctx.Err() != nil {
		return
	}
	w.mu.Lock()
	stdin := w.stdin
	active := w.cmd == cmd && stdin != nil
	w.mu.Unlock()
	if !active {
		return
	}
	var request struct {
		Method, URL, Body, Path string
		Headers                 map[string]string
		Options                 RequestOptions
		UseGlobalProxy          bool
	}
	err := json.Unmarshal(msg.Params, &request)
	if err == nil && request.UseGlobalProxy {
		var settings backendNetworkSettings
		settings, err = loadBackendNetworkSettings()
		if err == nil {
			request.Options.Proxy, err = w.resolveGlobalRequestProxy(settings)
		}
	}
	reply := scheduledTaskWorkerMessage{Type: "network-result", ID: msg.ID}
	if err == nil {
		var result HTTPResult
		switch msg.Method {
		case "download":
			result = w.app.downloadWithContext(ctx, request.Method, request.URL, request.Path, request.Headers, "", request.Options)
		case "request":
			result = w.app.requestsWithContext(ctx, request.Method, request.URL, request.Headers, request.Body, request.Options)
		default:
			err = errors.New("unsupported worker network operation")
		}
		if err == nil {
			if !result.Flag {
				err = fmt.Errorf("request failed (%d): %s", result.Status, result.Body)
			} else {
				reply.Result, err = json.Marshal(result)
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		reply.Error = err.Error()
	}
	line, err := json.Marshal(reply)
	if err != nil {
		return
	}
	w.writeMu.Lock()
	_, err = stdin.Write(append(line, '\n'))
	w.writeMu.Unlock()
	if err != nil {
		w.failProcess(cmd, err)
	}
}

func (w *scheduledTaskWorkerSupervisor) readLoop(stdout io.ReadCloser, cmd *exec.Cmd, ctx context.Context, netWG *sync.WaitGroup) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), scheduledTaskWorkerMaxResponse)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var message scheduledTaskWorkerMessage
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			continue
		}
		if message.Type == "network" {
			netWG.Add(1)
			go func(msg scheduledTaskWorkerMessage) {
				defer netWG.Done()
				w.serveWorkerNetwork(cmd, ctx, msg)
			}(message)
			continue
		}
		if message.Type != "response" {
			continue
		}
		w.mu.Lock()
		var resultCh chan scheduledTaskWorkerResponse
		if w.cmd == cmd {
			resultCh = w.pending[message.ID]
			delete(w.pending, message.ID)
		}
		w.mu.Unlock()
		if resultCh != nil {
			resultCh <- scheduledTaskWorkerResponse{Result: message.Result, Error: message.Error}
		}
	}
	cause := errors.New("scheduled task worker stdout closed")
	if err := scanner.Err(); err != nil {
		cause = fmt.Errorf("scheduled task worker response failed (limit %d bytes): %w", scheduledTaskWorkerMaxResponse, err)
	}
	w.failProcess(cmd, cause)
}

func (w *scheduledTaskWorkerSupervisor) readStderr(stderr io.ReadCloser) {
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			if err := appendManagedLog("taskworker", line); err != nil {
				log.Printf("Scheduled task worker log persist failed: %v", err)
			}
			log.Printf("Scheduled task worker: %s", line)
		}
	}
}

func (w *scheduledTaskWorkerSupervisor) waitLoop(cmd *exec.Cmd, pipeWG *sync.WaitGroup, netWG *sync.WaitGroup, done chan struct{}) {
	defer close(done)
	pipeWG.Wait()
	err := cmd.Wait()
	cause := errors.New("scheduled task worker exited")
	if err != nil {
		cause = fmt.Errorf("scheduled task worker exited: %w", err)
	}
	w.failProcess(cmd, cause)
	netWG.Wait()
}

func findNodeBinary() (string, error) {
	candidates := []string{
		strings.TrimSpace(os.Getenv("GUI_FOR_CORES_NODE_PATH")),
		"node",
		"nodejs",
	}

	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}

	return "", errors.New("node runtime not found in PATH")
}

func normalizeScheduledTaskSpec(spec string) (string, error) {
	fields := strings.Fields(spec)
	switch len(fields) {
	case 5:
		return "0 " + strings.Join(fields, " "), nil
	case 6:
		return strings.Join(fields, " "), nil
	default:
		return "", fmt.Errorf("unsupported cron field count: %d", len(fields))
	}
}

func loadScheduledTasksUnlocked() ([]scheduledTaskConfig, error) {
	content, err := os.ReadFile(resolvePath(scheduledTasksFilePath))
	if err != nil {
		if os.IsNotExist(err) {
			return []scheduledTaskConfig{}, nil
		}
		return nil, err
	}

	if len(strings.TrimSpace(string(content))) == 0 {
		return []scheduledTaskConfig{}, nil
	}

	var tasks []scheduledTaskConfig
	if err := yaml.Unmarshal(content, &tasks); err != nil {
		return nil, err
	}
	return tasks, nil
}

func loadScheduledTasks() ([]scheduledTaskConfig, error) {
	scheduledTasksFileMu.Lock()
	defer scheduledTasksFileMu.Unlock()
	return loadScheduledTasksUnlocked()
}

func saveScheduledTasksUnlocked(tasks []scheduledTaskConfig) error {
	content, err := yaml.Marshal(tasks)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(resolvePath("data"), os.ModePerm); err != nil {
		return err
	}
	return atomicWriteFile(resolvePath(scheduledTasksFilePath), content, 0o600)
}

func saveScheduledTasks(tasks []scheduledTaskConfig) error {
	scheduledTasksFileMu.Lock()
	defer scheduledTasksFileMu.Unlock()
	return saveScheduledTasksUnlocked(tasks)
}

func updateScheduledTaskLastTime(id string, lastTime int64) error {
	scheduledTasksFileMu.Lock()
	defer scheduledTasksFileMu.Unlock()

	tasks, err := loadScheduledTasksUnlocked()
	if err != nil {
		return err
	}

	updated := false
	for index := range tasks {
		if tasks[index].ID == id {
			tasks[index].LastTime = lastTime
			updated = true
			break
		}
	}

	if !updated {
		return nil
	}

	return saveScheduledTasksUnlocked(tasks)
}

func loadRulesets() ([]rulesetConfig, error) {
	content, err := os.ReadFile(resolvePath(rulesetsFilePath))
	if err != nil {
		if os.IsNotExist(err) {
			return []rulesetConfig{}, nil
		}
		return nil, err
	}

	if len(strings.TrimSpace(string(content))) == 0 {
		return []rulesetConfig{}, nil
	}

	var rulesets []rulesetConfig
	if err := yaml.Unmarshal(content, &rulesets); err != nil {
		return nil, err
	}
	return rulesets, nil
}

func saveRulesets(rulesets []rulesetConfig) error {
	content, err := yaml.Marshal(rulesets)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(resolvePath("data"), os.ModePerm); err != nil {
		return err
	}
	return atomicWriteFile(resolvePath(rulesetsFilePath), content, 0o600)
}

func loadSubscriptions() ([]subscriptionConfig, error) {
	content, err := os.ReadFile(resolvePath(subscribesFilePath))
	if err != nil {
		if os.IsNotExist(err) {
			return []subscriptionConfig{}, nil
		}
		return nil, err
	}

	if len(strings.TrimSpace(string(content))) == 0 {
		return []subscriptionConfig{}, nil
	}

	var subscribes []subscriptionConfig
	if err := yaml.Unmarshal(content, &subscribes); err != nil {
		return nil, err
	}
	return subscribes, nil
}

func saveSubscriptions(subscribes []subscriptionConfig) error {
	content, err := yaml.Marshal(subscribes)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(resolvePath("data"), os.ModePerm); err != nil {
		return err
	}
	return atomicWriteFile(resolvePath(subscribesFilePath), content, 0o600)
}

func loadProfiles() ([]profileConfig, error) {
	content, err := os.ReadFile(resolvePath(profilesFilePath))
	if err != nil {
		if os.IsNotExist(err) {
			return []profileConfig{}, nil
		}
		return nil, err
	}

	if len(strings.TrimSpace(string(content))) == 0 {
		return []profileConfig{}, nil
	}

	var profiles []profileConfig
	if err := yaml.Unmarshal(content, &profiles); err != nil {
		return nil, err
	}
	return profiles, nil
}

func saveProfiles(profiles []profileConfig) error {
	content, err := yaml.Marshal(profiles)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(resolvePath("data"), os.ModePerm); err != nil {
		return err
	}
	return atomicWriteFile(resolvePath(profilesFilePath), content, 0o600)
}

func loadPlugins() ([]pluginConfig, error) {
	content, err := os.ReadFile(resolvePath(pluginsFilePath))
	if err != nil {
		if os.IsNotExist(err) {
			return []pluginConfig{}, nil
		}
		return nil, err
	}

	if len(strings.TrimSpace(string(content))) == 0 {
		return []pluginConfig{}, nil
	}

	var plugins []pluginConfig
	if err := yaml.Unmarshal(content, &plugins); err != nil {
		return nil, err
	}
	return plugins, nil
}

func savePlugins(plugins []pluginConfig) error {
	content, err := yaml.Marshal(plugins)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(resolvePath("data"), os.ModePerm); err != nil {
		return err
	}
	return atomicWriteFile(resolvePath(pluginsFilePath), content, 0o600)
}

func loadPluginHub() ([]pluginConfig, error) {
	content, err := os.ReadFile(resolvePath(pluginHubFilePath))
	if err != nil {
		if os.IsNotExist(err) {
			return []pluginConfig{}, nil
		}
		return nil, err
	}

	if len(strings.TrimSpace(string(content))) == 0 {
		return []pluginConfig{}, nil
	}

	var plugins []pluginConfig
	if err := json.Unmarshal(content, &plugins); err != nil {
		return nil, err
	}
	return plugins, nil
}

func loadUserSettingsMap() (map[string]any, error) {
	content, err := os.ReadFile(resolvePath("data/user.yaml"))
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(content))) == 0 {
		return map[string]any{}, nil
	}

	var settings map[string]any
	if err := yaml.Unmarshal(content, &settings); err != nil {
		return nil, err
	}
	return settings, nil
}

func loadPluginSettingsMap() (map[string]any, error) {
	settings, err := loadUserSettingsMap()
	if err != nil {
		return nil, err
	}

	pluginSettings, _ := settings["pluginSettings"].(map[string]any)
	if pluginSettings == nil {
		pluginSettings = map[string]any{}
	}
	return pluginSettings, nil
}

func (w *scheduledTaskWorkerSupervisor) buildWorkerTaskPayload(task scheduledTaskConfig) (map[string]any, error) {
	payload := map[string]any{"task": task}
	if task.Type != "run::plugin" {
		return payload, nil
	}

	plugins, err := loadPlugins()
	if err != nil {
		return nil, err
	}

	targets := make([]pluginConfig, 0, len(task.Plugins))
	for _, id := range task.Plugins {
		for _, plugin := range plugins {
			if plugin.ID == id {
				targets = append(targets, plugin)
				break
			}
		}
	}

	pluginSettings, err := loadPluginSettingsMap()
	if err != nil {
		return nil, err
	}

	payload["plugins"] = targets
	payload["pluginSettings"] = pluginSettings
	return payload, nil
}

func applyPluginStatusUpdates(updates []scheduledTaskWorkerPluginUpdate) error {
	if len(updates) == 0 {
		return nil
	}

	plugins, err := loadPlugins()
	if err != nil {
		return err
	}

	changed := false
	for _, update := range updates {
		for index := range plugins {
			if plugins[index].ID == update.ID {
				plugins[index].Status = update.Status
				changed = true
				break
			}
		}
	}

	if !changed {
		return nil
	}

	return savePlugins(plugins)
}

func loadBackendNetworkSettings() (backendNetworkSettings, error) {
	settings := backendNetworkSettings{
		RequestProxyMode: "system",
	}

	content, err := os.ReadFile(resolvePath("data/user.yaml"))
	if err != nil {
		if os.IsNotExist(err) {
			return settings, nil
		}
		return settings, err
	}

	if len(strings.TrimSpace(string(content))) == 0 {
		return settings, nil
	}

	if err := yaml.Unmarshal(content, &settings); err != nil {
		return settings, err
	}

	if settings.RequestProxyMode == "" {
		settings.RequestProxyMode = "system"
	}

	return settings, nil
}

func (w *scheduledTaskWorkerSupervisor) validateBackendTaskSupport(task scheduledTaskConfig) error {
	switch task.Type {
	case "update::subscription", "update::all::subscription", "update::all::subscription::sync-outbound-refs":
		return w.validateSubscriptionTaskSupport(task)
	case "update::plugin", "update::all::plugin", "update::ruleset", "update::all::ruleset":
		settings, err := loadBackendNetworkSettings()
		if err != nil {
			return err
		}
		if settings.RequestProxyMode == "kernel" {
			return fmt.Errorf("%s is not supported by the backend executor when requestProxyMode is kernel", task.Type)
		}
		return nil
	case "run::plugin":
		plugins, err := loadPlugins()
		if err != nil {
			return err
		}
		for _, pluginID := range task.Plugins {
			for _, plugin := range plugins {
				if plugin.ID == pluginID && plugin.HasUI {
					return fmt.Errorf("plugin [%s] requires UI and is not supported by the backend executor", plugin.Name)
				}
			}
		}
		return nil
	default:
		return nil
	}
}

func (w *scheduledTaskWorkerSupervisor) validateSubscriptionTaskSupport(task scheduledTaskConfig) error {
	subscribes, err := loadSubscriptions()
	if err != nil {
		return err
	}
	settings, err := loadBackendNetworkSettings()
	if err != nil {
		return err
	}

	targets := collectTargetSubscriptions(task, subscribes)
	for _, subscribe := range targets {
		mode := resolveSubscriptionProxyMode(subscribe, settings)
		if mode == "kernel" {
			return fmt.Errorf(
				"subscription [%s] uses kernel proxy mode, which is not supported by the backend executor",
				subscribe.Name,
			)
		}
	}

	return nil
}

func loadActiveSubscribePlugins() ([]pluginConfig, error) {
	plugins, err := loadPlugins()
	if err != nil {
		return nil, err
	}

	active := make([]pluginConfig, 0, len(plugins))
	for _, plugin := range plugins {
		if plugin.Disabled {
			continue
		}
		for _, trigger := range plugin.Triggers {
			if trigger == "on::subscribe" {
				active = append(active, plugin)
				break
			}
		}
	}

	return active, nil
}

func loadActiveSubscribePluginNames() ([]string, error) {
	plugins, err := loadActiveSubscribePlugins()
	if err != nil {
		return nil, err
	}

	names := []string{}
	for _, plugin := range plugins {
		names = append(names, plugin.Name)
	}

	return names, nil
}

func collectTargetSubscriptions(
	task scheduledTaskConfig,
	subscribes []subscriptionConfig,
) []subscriptionConfig {
	if task.Type == "update::all::subscription" || task.Type == "update::all::subscription::sync-outbound-refs" {
		return subscribes
	}

	targets := make([]subscriptionConfig, 0, len(task.Subscriptions))
	for _, id := range task.Subscriptions {
		for _, subscribe := range subscribes {
			if subscribe.ID == id {
				targets = append(targets, subscribe)
				break
			}
		}
	}
	return targets
}

func isDefaultSubscribeScript(script string) bool {
	trimmed := strings.TrimSpace(script)
	return trimmed == "" || trimmed == strings.TrimSpace(defaultSubscribeScript)
}

func resolveSubscriptionProxyMode(
	subscribe subscriptionConfig,
	settings backendNetworkSettings,
) string {
	mode := strings.TrimSpace(subscribe.RequestProxyMode)
	if mode == "" || mode == "global" {
		mode = strings.TrimSpace(settings.RequestProxyMode)
	}
	if mode == "" {
		return "system"
	}
	return mode
}

func (w *scheduledTaskWorkerSupervisor) runGoTask(
	task scheduledTaskConfig,
) ([]scheduledTaskWorkerResultItem, error) {
	switch task.Type {
	case "update::subscription":
		return w.runSubscriptionTask(task.Subscriptions), nil
	case "update::all::subscription":
		return w.runAllSubscriptionsTask()
	case "update::all::subscription::sync-outbound-refs":
		return w.runAllSubscriptionsAndSyncOutboundRefsTask()
	case "update::plugin":
		return w.runPluginTask(task.Plugins), nil
	case "update::all::plugin":
		return w.runAllPluginsTask()
	case "update::ruleset":
		return w.runRulesetTask(task.Rulesets), nil
	case "update::all::ruleset":
		return w.runAllRulesetsTask()
	default:
		return nil, fmt.Errorf("unsupported Go-side scheduled task type: %s", task.Type)
	}
}

func (w *scheduledTaskWorkerSupervisor) runRulesetTask(
	ids []string,
) []scheduledTaskWorkerResultItem {
	output := make([]scheduledTaskWorkerResultItem, 0, len(ids))
	for _, id := range ids {
		message, err := w.updateRulesetByID(id)
		if err != nil {
			output = append(output, scheduledTaskWorkerResultItem{OK: false, Result: err.Error()})
			continue
		}
		output = append(output, scheduledTaskWorkerResultItem{OK: true, Result: message})
	}
	return output
}

func (w *scheduledTaskWorkerSupervisor) runSubscriptionTask(
	ids []string,
) []scheduledTaskWorkerResultItem {
	output := make([]scheduledTaskWorkerResultItem, 0, len(ids))
	settings, err := loadBackendNetworkSettings()
	if err != nil {
		return []scheduledTaskWorkerResultItem{{OK: false, Result: err.Error()}}
	}
	for _, id := range ids {
		message, updateErr := w.updateSubscriptionByID(id, settings)
		if updateErr != nil {
			output = append(output, scheduledTaskWorkerResultItem{OK: false, Result: updateErr.Error()})
			continue
		}
		output = append(output, scheduledTaskWorkerResultItem{OK: true, Result: message})
	}
	if saved, err := loadSubscriptions(); err == nil {
		summaries := make(map[string]*subscriptionCounts, len(saved))
		for _, sub := range saved {
			summaries[sub.ID] = sub.LastDiff.counts()
		}
		for index, id := range ids {
			if output[index].OK {
				output[index].Changes = summaries[id]
			}
		}
	}
	return output
}

func (w *scheduledTaskWorkerSupervisor) runAllSubscriptionsTask() ([]scheduledTaskWorkerResultItem, error) {
	subscribes, err := loadSubscriptions()
	if err != nil {
		return nil, err
	}
	settings, err := loadBackendNetworkSettings()
	if err != nil {
		return nil, err
	}

	output := make([]scheduledTaskWorkerResultItem, 0, len(subscribes))
	updates := []preparedSubscriptionUpdate{}
	for index := range subscribes {
		subscribe := &subscribes[index]
		if subscribe.Disabled {
			continue
		}

		update, err := w.prepareSubscriptionUpdate(*subscribe, settings)
		if err != nil {
			output = append(output, scheduledTaskWorkerResultItem{
				OK:     false,
				Result: fmt.Sprintf("Failed to update subscription [%s]. Reason: %v", subscribe.Name, err),
			})
			continue
		}

		*subscribe = update.Subscription
		updates = append(updates, update)
		output = append(output, scheduledTaskWorkerResultItem{
			OK:      true,
			Result:  fmt.Sprintf("Subscription [%s] updated successfully.", subscribe.Name),
			Changes: subscribe.LastDiff.counts(),
		})
	}

	if len(updates) > 0 {
		if err := commitSubscriptionUpdates(updates, func() error { return saveSubscriptions(subscribes) }); err != nil {
			return nil, err
		}
	}

	return output, nil
}

func (w *scheduledTaskWorkerSupervisor) runAllSubscriptionsAndSyncOutboundRefsTask() ([]scheduledTaskWorkerResultItem, error) {
	output, err := w.runAllSubscriptionsTask()
	if err != nil {
		return output, err
	}

	added, removed, err := syncSubscriptionOutboundRefs()
	if err != nil {
		output = append(output, scheduledTaskWorkerResultItem{OK: false, Result: err.Error()})
		return output, nil
	}

	output = append(output, scheduledTaskWorkerResultItem{
		OK:     true,
		Result: fmt.Sprintf("Subscription outbound refs synced. Added: %d; Removed: %d.", added, removed),
	})
	return output, nil
}

func syncSubscriptionOutboundRefs() (int, int, error) {
	subscribes, err := loadSubscriptions()
	if err != nil {
		return 0, 0, err
	}
	profiles, err := loadProfiles()
	if err != nil {
		return 0, 0, err
	}
	settings, err := loadBackendNetworkSettings()
	if err != nil {
		return 0, 0, err
	}

	subscriptionIDs := make(map[string]struct{}, len(subscribes))
	for _, subscribe := range subscribes {
		subscriptionIDs[subscribe.ID] = struct{}{}
	}

	added := 0
	removed := 0
	changed := false
	for profileIdx := range profiles {
		for outboundIdx := range profiles[profileIdx].Outbounds {
			outbound := &profiles[profileIdx].Outbounds[outboundIdx]
			next := outbound.Outbounds[:0]
			for _, ref := range outbound.Outbounds {
				if ref.Type == "Subscription" {
					if _, ok := subscriptionIDs[ref.ID]; !ok {
						removed++
						changed = true
						continue
					}
				}
				next = append(next, ref)
			}
			outbound.Outbounds = next
		}
	}

	for profileIdx := range profiles {
		if profiles[profileIdx].ID != settings.Kernel.Profile {
			continue
		}
		for outboundIdx := range profiles[profileIdx].Outbounds {
			outbound := &profiles[profileIdx].Outbounds[outboundIdx]
			if outbound.ID != "outbound-select" && outbound.ID != "outbound-urltest" {
				continue
			}
			if outbound.Type != "selector" && outbound.Type != "urltest" {
				continue
			}
			for _, subscribe := range subscribes {
				exists := false
				for _, ref := range outbound.Outbounds {
					if ref.Type == "Subscription" && ref.ID == subscribe.ID {
						exists = true
						break
					}
				}
				if exists {
					continue
				}
				outbound.Outbounds = append(outbound.Outbounds, profileOutboundRefConfig{
					ID:   subscribe.ID,
					Tag:  subscribe.ID,
					Type: "Subscription",
				})
				added++
				changed = true
			}
		}
	}

	if changed {
		if err := saveProfiles(profiles); err != nil {
			return 0, 0, err
		}
	}
	return added, removed, nil
}

func (w *scheduledTaskWorkerSupervisor) runPluginTask(ids []string) []scheduledTaskWorkerResultItem {
	output := make([]scheduledTaskWorkerResultItem, 0, len(ids))
	settings, err := loadBackendNetworkSettings()
	if err != nil {
		return []scheduledTaskWorkerResultItem{{OK: false, Result: err.Error()}}
	}
	for _, id := range ids {
		message, updateErr := w.updatePluginByID(id, settings)
		if updateErr != nil {
			output = append(output, scheduledTaskWorkerResultItem{OK: false, Result: updateErr.Error()})
			continue
		}
		output = append(output, scheduledTaskWorkerResultItem{OK: true, Result: message})
	}
	return output
}

func (w *scheduledTaskWorkerSupervisor) runAllPluginsTask() ([]scheduledTaskWorkerResultItem, error) {
	plugins, err := loadPlugins()
	if err != nil {
		return nil, err
	}
	settings, err := loadBackendNetworkSettings()
	if err != nil {
		return nil, err
	}

	output := make([]scheduledTaskWorkerResultItem, 0, len(plugins))
	for index := range plugins {
		plugin := &plugins[index]
		if plugin.Disabled {
			continue
		}
		if err := w.doUpdatePlugin(plugin, &plugins, settings); err != nil {
			output = append(output, scheduledTaskWorkerResultItem{
				OK:     false,
				Result: fmt.Sprintf("Failed to update plugin [%s]. Reason: %v", plugin.Name, err),
			})
			continue
		}
		output = append(output, scheduledTaskWorkerResultItem{
			OK:     true,
			Result: fmt.Sprintf("Plugin [%s] updated successfully.", plugin.Name),
		})
	}

	return output, nil
}

func (w *scheduledTaskWorkerSupervisor) updatePluginByID(
	id string,
	settings backendNetworkSettings,
) (string, error) {
	plugins, err := loadPlugins()
	if err != nil {
		return "", err
	}

	for index := range plugins {
		plugin := &plugins[index]
		if plugin.ID != id {
			continue
		}
		if plugin.Disabled {
			return "", fmt.Errorf("%s is Disabled", plugin.Name)
		}
		if err := w.doUpdatePlugin(plugin, &plugins, settings); err != nil {
			return "", fmt.Errorf("Failed to update plugin [%s]. Reason: %v", plugin.Name, err)
		}
		return fmt.Sprintf("Plugin [%s] updated successfully.", plugin.Name), nil
	}

	return "", fmt.Errorf("%s Not Found", id)
}

func (w *scheduledTaskWorkerSupervisor) doUpdatePlugin(
	plugin *pluginConfig,
	plugins *[]pluginConfig,
	settings backendNetworkSettings,
) error {
	nextPlugin := *plugin
	majorChange := false

	if strings.HasPrefix(plugin.ID, "plugin-") {
		pluginHub, err := loadPluginHub()
		if err != nil {
			return err
		}
		var hubPlugin *pluginConfig
		for index := range pluginHub {
			if pluginHub[index].ID == plugin.ID {
				hubPlugin = &pluginHub[index]
				break
			}
		}
		if hubPlugin == nil {
			return errors.New("Plugin not found. Please update the Plugin-Hub.")
		}

		currentMajor := pluginMajorVersion(plugin.Version)
		nextMajor := pluginMajorVersion(hubPlugin.Version)
		if currentMajor != "" && nextMajor != "" && currentMajor != nextMajor {
			nextPlugin = *hubPlugin
			nextPlugin.Path, nextPlugin.Disabled, nextPlugin.Status = plugin.Path, plugin.Disabled, plugin.Status
			majorChange = true
		} else if hubPlugin.Version != "" {
			nextPlugin.Version = hubPlugin.Version
		}
	}

	code := ""
	switch nextPlugin.Type {
	case "File":
		content, err := os.ReadFile(resolvePath(nextPlugin.Path))
		if err != nil {
			return err
		}
		code = string(content)
	case "Http":
		proxy, err := w.resolveGlobalRequestProxy(settings)
		if err != nil {
			return err
		}
		result := w.app.Requests("GET", nextPlugin.URL, map[string]string{}, "", RequestOptions{
			Proxy: proxy, Redirect: true,
			Timeout: 15,
		})
		if !result.Flag {
			return errors.New(result.Body)
		}
		if result.Status != 200 {
			return fmt.Errorf("Failed to fetch plugin code from %s. Status: %d", nextPlugin.URL, result.Status)
		}
		code = result.Body
	default:
		return fmt.Errorf("unsupported plugin type: %s", nextPlugin.Type)
	}

	files := []fileUpdate{}
	if nextPlugin.Type != "File" {
		files = append(files, fileUpdate{resolvePath(nextPlugin.Path), []byte(code)})
	}
	if majorChange {
		settingsFile, err := reconciledPluginUserSettings(plugin.ID, nextPlugin.Configuration)
		if err != nil {
			return err
		}
		if settingsFile != nil {
			files = append(files, *settingsFile)
		}
	}
	next := append([]pluginConfig(nil), (*plugins)...)
	replacePluginInSlice(&next, plugin.ID, nextPlugin)
	if err := commitFileUpdates(files, func() error { return savePlugins(next) }); err != nil {
		return err
	}
	*plugin = nextPlugin

	return nil
}

func (w *scheduledTaskWorkerSupervisor) updateSubscriptionByID(
	id string,
	settings backendNetworkSettings,
) (string, error) {
	subscribes, err := loadSubscriptions()
	if err != nil {
		return "", err
	}

	for index := range subscribes {
		subscribe := &subscribes[index]
		if subscribe.ID != id {
			continue
		}
		if subscribe.Disabled {
			return "", fmt.Errorf("%s Disabled", subscribe.Name)
		}
		update, err := w.prepareSubscriptionUpdate(*subscribe, settings)
		if err != nil {
			return "", fmt.Errorf("Failed to update subscription [%s]. Reason: %v", subscribe.Name, err)
		}
		*subscribe = update.Subscription
		if err := commitSubscriptionUpdates([]preparedSubscriptionUpdate{update}, func() error { return saveSubscriptions(subscribes) }); err != nil {
			return "", err
		}
		return fmt.Sprintf("Subscription [%s] updated successfully.", subscribe.Name), nil
	}

	return "", fmt.Errorf("%s Not Found", id)
}

func (w *scheduledTaskWorkerSupervisor) applySubscriptionPluginsWithWorker(
	subscribe subscriptionConfig,
	proxies []map[string]any,
) ([]map[string]any, error) {
	activePlugins, err := loadActiveSubscribePlugins()
	if err != nil {
		return nil, err
	}
	if len(activePlugins) == 0 {
		return proxies, nil
	}

	pluginSettings, err := loadPluginSettingsMap()
	if err != nil {
		return nil, err
	}

	rawResult, err := w.call("subscription.applyPlugins", map[string]any{
		"proxies":        proxies,
		"subscription":   subscribe,
		"plugins":        activePlugins,
		"pluginSettings": pluginSettings,
	}, 2*time.Minute)
	if err != nil {
		return nil, err
	}

	var nextProxies []map[string]any
	if err := json.Unmarshal(rawResult, &nextProxies); err != nil {
		return nil, err
	}
	if nextProxies == nil {
		return []map[string]any{}, nil
	}
	return nextProxies, nil
}

func (w *scheduledTaskWorkerSupervisor) normalizeSubscriptionProxiesWithWorker(
	proxies []map[string]any,
	dns *subscriptionDNSConfig,
) ([]map[string]any, error) {
	resolverTags := []string{}
	if dns != nil {
		for _, server := range dns.Servers {
			resolverTags = append(resolverTags, stringValue(server["tag"]))
		}
	}
	rawResult, err := w.call("subscription.normalizeNative", map[string]any{
		"proxies":      proxies,
		"resolverTags": resolverTags,
	}, 2*time.Minute)
	if err != nil {
		return nil, err
	}

	var nextProxies []map[string]any
	if err := json.Unmarshal(rawResult, &nextProxies); err != nil {
		return nil, err
	}
	if nextProxies == nil {
		return []map[string]any{}, nil
	}
	return nextProxies, nil
}

func (w *scheduledTaskWorkerSupervisor) runSubscriptionScriptWithWorker(
	subscribe subscriptionConfig,
	proxies []map[string]any,
) ([]map[string]any, subscriptionConfig, error) {
	rawResult, err := w.call("subscription.runScript", map[string]any{
		"proxies":      proxies,
		"subscription": subscribe,
		"script":       subscribe.Script,
	}, 2*time.Minute)
	if err != nil {
		return nil, subscriptionConfig{}, err
	}

	var response struct {
		Proxies      []map[string]any   `json:"proxies"`
		Subscription subscriptionConfig `json:"subscription"`
	}
	if err := json.Unmarshal(rawResult, &response); err != nil {
		return nil, subscriptionConfig{}, err
	}
	if response.Proxies == nil {
		response.Proxies = []map[string]any{}
	}
	return response.Proxies, response.Subscription, nil
}

func (w *scheduledTaskWorkerSupervisor) loadSubscriptionBody(
	subscribe *subscriptionConfig,
	settings backendNetworkSettings,
) (string, map[string]int64, error) {
	userInfo := map[string]int64{}

	switch subscribe.Type {
	case "Manual":
		content, err := os.ReadFile(resolvePath(subscribe.Path))
		return string(content), userInfo, err
	case "File":
		content, err := os.ReadFile(resolvePath(subscribe.URL))
		return string(content), userInfo, err
	case "Http":
		proxy, err := w.resolveSubscriptionProxy(subscribe, settings)
		if err != nil {
			return "", userInfo, err
		}
		headers := map[string]string{}
		for key, value := range subscribe.Header.Request {
			headers[key] = value
		}
		result := w.app.Requests(
			subscribe.RequestMethod,
			subscribe.URL,
			headers,
			"",
			RequestOptions{
				Redirect: true,
				Proxy:    proxy,
				Insecure: subscribe.InSecure,
				Timeout:  subscribe.RequestTimeout,
			},
		)
		if !result.Flag {
			return "", userInfo, errors.New(result.Body)
		}
		for key, value := range subscribe.Header.Response {
			result.Headers.Set(key, value)
		}
		subscribe.readAnnouncement(result.Headers, time.Now().UnixMilli())
		for _, h := range result.Headers.Values("Subscription-Userinfo") {
			parseSubscriptionUserInfo(userInfo, h)
		}
		if isEncryptedSubscription(result.Headers.Values(subscriptionEncryptionHeader)) {
			decryptPassword := strings.TrimSpace(subscribe.DecryptPassword)
			if decryptPassword == "" {
				return "", userInfo, errors.New("Subscription is encrypted. Set a decrypt password first")
			}

			decryptedBody, err := decryptEncryptedSubscription(decryptPassword, result.Body)
			if err != nil {
				return "", userInfo, err
			}
			return decryptedBody, userInfo, nil
		}
		return result.Body, userInfo, nil
	default:
		return "", userInfo, fmt.Errorf("unsupported subscription type: %s", subscribe.Type)
	}
}

func (w *scheduledTaskWorkerSupervisor) resolveSubscriptionProxy(
	subscribe *subscriptionConfig,
	settings backendNetworkSettings,
) (string, error) {
	mode := resolveSubscriptionProxyMode(*subscribe, settings)
	switch mode {
	case "", "none":
		return "direct", nil
	case "custom":
		return normalizeRequestProxyGo(firstNonEmpty(subscribe.CustomProxy, settings.CustomProxy)), nil
	case "system":
		return "", nil
	case "kernel":
		return "", errors.New("kernel proxy mode is not supported by the backend executor")
	default:
		return "", nil
	}
}

func (w *scheduledTaskWorkerSupervisor) resolveGlobalRequestProxy(
	settings backendNetworkSettings,
) (string, error) {
	switch settings.RequestProxyMode {
	case "", "none":
		return "direct", nil
	case "custom":
		return normalizeRequestProxyGo(settings.CustomProxy), nil
	case "system":
		return "", nil
	case "kernel":
		return "", errors.New("kernel proxy mode is not supported by the backend executor")
	default:
		return "", nil
	}
}

func isEncryptedSubscription(headerValues []string) bool {
	for _, value := range headerValues {
		if strings.EqualFold(strings.TrimSpace(value), subscriptionEncryptionValue) {
			return true
		}
	}
	return false
}

func decryptEncryptedSubscription(password string, base64Data string) (string, error) {
	normalized := strings.TrimSpace(base64Data)
	if password == "" || normalized == "" {
		return "", errors.New("Failed to decrypt subscription. Check the decrypt password")
	}

	normalized = strings.ReplaceAll(normalized, "\n", "")
	normalized = strings.ReplaceAll(normalized, "\r", "")
	normalized = strings.ReplaceAll(normalized, " ", "")
	normalized = strings.ReplaceAll(normalized, "\t", "")
	normalized = strings.ReplaceAll(normalized, "-", "+")
	normalized = strings.ReplaceAll(normalized, "_", "/")
	switch len(normalized) % 4 {
	case 2:
		normalized += "=="
	case 3:
		normalized += "="
	}

	raw, err := base64.StdEncoding.DecodeString(normalized)
	if err != nil || len(raw) <= aes.BlockSize {
		return "", errors.New("Failed to decrypt subscription. Check the decrypt password")
	}

	sum := md5.Sum([]byte(password))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return "", errors.New("Failed to decrypt subscription. Check the decrypt password")
	}

	iv := raw[:aes.BlockSize]
	ciphertext := raw[aes.BlockSize:]
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return "", errors.New("Failed to decrypt subscription. Check the decrypt password")
	}

	plaintext := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plaintext, ciphertext)
	plaintext, err = unpadPKCS7(plaintext, aes.BlockSize)
	if err != nil {
		return "", errors.New("Failed to decrypt subscription. Check the decrypt password")
	}

	return string(plaintext), nil
}

func unpadPKCS7(payload []byte, blockSize int) ([]byte, error) {
	if len(payload) == 0 || len(payload)%blockSize != 0 {
		return nil, errors.New("invalid PKCS7 payload")
	}

	padding := int(payload[len(payload)-1])
	if padding == 0 || padding > blockSize || padding > len(payload) {
		return nil, errors.New("invalid PKCS7 padding")
	}

	for _, value := range payload[len(payload)-padding:] {
		if int(value) != padding {
			return nil, errors.New("invalid PKCS7 padding")
		}
	}

	return payload[:len(payload)-padding], nil
}

func parseSubscriptionProxies(body string, _ string) ([]map[string]any, error) {
	extracted, err := extractSubscription(body)
	if err == nil {
		return extracted.Proxies, nil
	}
	if looksLikeBase64(body) || looksLikeSubscriptionShareLinkList(body) {
		return []map[string]any{{"base64": body}}, nil
	}
	return nil, err
}

func needsNativeSubscriptionConvert(proxies []map[string]any) bool {
	if len(proxies) == 0 {
		return false
	}
	if _, ok := proxies[0]["base64"]; ok {
		return true
	}
	for _, proxy := range proxies {
		if stringValue(proxy["name"]) != "" && stringValue(proxy["tag"]) == "" {
			return true
		}
	}
	return false
}

func applySubscriptionFilters(
	proxies []map[string]any,
	subscribe *subscriptionConfig,
) ([]map[string]any, error) {
	includeRegex, err := compileSmartRegexp(subscribe.Include)
	if err != nil {
		return nil, err
	}
	excludeRegex, err := compileSmartRegexp(subscribe.Exclude)
	if err != nil {
		return nil, err
	}
	includeProtocolRegex, err := compileSmartRegexp(subscribe.IncludeProtocol)
	if err != nil {
		return nil, err
	}
	excludeProtocolRegex, err := compileSmartRegexp(subscribe.ExcludeProtocol)
	if err != nil {
		return nil, err
	}

	output := make([]map[string]any, 0, len(proxies))
	for _, proxy := range proxies {
		if _, ok := proxy["base64"]; ok {
			return nil, errors.New("You need to install the [节点转换] plugin first")
		}

		tag := stringValue(proxy["tag"])
		name := stringValue(proxy["name"])
		if name != "" && tag == "" {
			return nil, errors.New("You need to install the [节点转换] plugin first")
		}
		proxyType := stringValue(proxy["type"])

		if includeRegex != nil && !includeRegex.MatchString(tag) {
			continue
		}
		if excludeRegex != nil && excludeRegex.MatchString(tag) {
			continue
		}
		if includeProtocolRegex != nil && !includeProtocolRegex.MatchString(proxyType) {
			continue
		}
		if excludeProtocolRegex != nil && excludeProtocolRegex.MatchString(proxyType) {
			continue
		}

		output = append(output, proxy)
	}

	return output, nil
}

func compileSmartRegexp(pattern string) (*regexp.Regexp, error) {
	trimmed := strings.TrimSpace(pattern)
	if trimmed == "" {
		return nil, nil
	}
	r, err := regexp.Compile(trimmed)
	if err == nil {
		return r, nil
	}
	return regexp.Compile(regexp.QuoteMeta(trimmed))
}

func mapSubscriptionProxies(proxies []map[string]any, previous []subscriptionProxyConfig) []subscriptionProxyConfig {
	return reconcileSubscriptionIDs(previous, nil, proxies)
}

func looksLikeBase64(content string) bool {
	normalized := strings.TrimSpace(content)
	if normalized == "" {
		return false
	}
	normalized = strings.ReplaceAll(normalized, "\n", "")
	normalized = strings.ReplaceAll(normalized, "\r", "")
	normalized = strings.ReplaceAll(normalized, " ", "")
	normalized = strings.ReplaceAll(normalized, "-", "+")
	normalized = strings.ReplaceAll(normalized, "_", "/")
	switch len(normalized) % 4 {
	case 2:
		normalized += "=="
	case 3:
		normalized += "="
	}
	_, err := base64.StdEncoding.DecodeString(normalized)
	return err == nil
}

func looksLikeSubscriptionShareLinkList(content string) bool {
	lines := strings.Split(content, "\n")
	seen := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if trimmed == "" {
			continue
		}
		seen = true
		if !subscriptionShareLinkPattern.MatchString(trimmed) {
			return false
		}
	}
	return seen
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	default:
		return fmt.Sprint(typed)
	}
}

func normalizeRequestProxyGo(proxy string) string {
	trimmed := strings.TrimSpace(proxy)
	if trimmed == "" {
		return ""
	}
	if matched, _ := regexp.MatchString(`^[a-z][a-z\d+\-.]*://`, strings.ToLower(trimmed)); matched {
		return trimmed
	}
	return "http://" + trimmed
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func pluginMajorVersion(version string) string {
	trimmed := strings.TrimSpace(strings.TrimPrefix(version, "v"))
	parts := strings.Split(trimmed, ".")
	if len(parts) == 0 {
		return ""
	}
	return parts[0]
}

func replacePluginInSlice(plugins *[]pluginConfig, id string, next pluginConfig) {
	for index := range *plugins {
		if (*plugins)[index].ID == id {
			(*plugins)[index] = next
			return
		}
	}
}

func reconciledPluginUserSettings(
	pluginID string,
	nextConfig []pluginConfigurationConfig,
) (*fileUpdate, error) {
	settings, err := loadUserSettingsMap()
	if err != nil {
		return nil, err
	}

	pluginSettings, ok := settings["pluginSettings"].(map[string]any)
	if !ok || pluginSettings == nil {
		return nil, nil
	}

	currentValues, ok := pluginSettings[pluginID].(map[string]any)
	if !ok || currentValues == nil {
		return nil, nil
	}

	nextValues := map[string]any{}
	for _, config := range nextConfig {
		currentValue, exists := currentValues[config.Key]
		if exists && sameConfigValueType(currentValue, config.Value) {
			nextValues[config.Key] = currentValue
			continue
		}
		nextValues[config.Key] = config.Value
	}

	pluginSettings[pluginID] = nextValues
	settings["pluginSettings"] = pluginSettings
	content, err := yaml.Marshal(settings)
	return &fileUpdate{resolvePath("data/user.yaml"), content}, err
}

func sameConfigValueType(current any, next any) bool {
	numeric := func(v any) bool {
		switch v.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			return true
		}
		return false
	}
	if numeric(current) || numeric(next) {
		return numeric(current) && numeric(next)
	}
	currentIsArray := isArrayLike(current)
	nextIsArray := isArrayLike(next)
	if currentIsArray || nextIsArray {
		return currentIsArray == nextIsArray
	}
	return fmt.Sprintf("%T", current) == fmt.Sprintf("%T", next)
}

func isArrayLike(value any) bool {
	switch value.(type) {
	case []any:
		return true
	case []string:
		return true
	case []int:
		return true
	default:
		return false
	}
}

func (w *scheduledTaskWorkerSupervisor) getSystemProxy() (string, error) {
	return environmentProxy(), nil
}

func (w *scheduledTaskWorkerSupervisor) runAllRulesetsTask() ([]scheduledTaskWorkerResultItem, error) {
	rulesets, err := loadRulesets()
	if err != nil {
		return nil, err
	}

	output := make([]scheduledTaskWorkerResultItem, 0, len(rulesets))
	needSave := false
	for index := range rulesets {
		ruleset := &rulesets[index]
		if ruleset.Disabled {
			continue
		}

		if err := w.doUpdateRuleset(ruleset); err != nil {
			output = append(output, scheduledTaskWorkerResultItem{
				OK:     false,
				Result: fmt.Sprintf("Failed to update rule-set [%s]. Reason: %v", ruleset.Name, err),
			})
			continue
		}

		needSave = true
		output = append(output, scheduledTaskWorkerResultItem{
			OK:     true,
			Result: fmt.Sprintf("Rule-Set [%s] updated successfully.", ruleset.Name),
		})
	}

	if needSave {
		if err := saveRulesets(rulesets); err != nil {
			return nil, err
		}
	}

	return output, nil
}

func (w *scheduledTaskWorkerSupervisor) updateRulesetByID(id string) (string, error) {
	rulesets, err := loadRulesets()
	if err != nil {
		return "", err
	}

	for index := range rulesets {
		ruleset := &rulesets[index]
		if ruleset.ID != id {
			continue
		}
		if ruleset.Disabled {
			return "", fmt.Errorf("%s Disabled", ruleset.Name)
		}
		if err := w.doUpdateRuleset(ruleset); err != nil {
			return "", fmt.Errorf("Failed to update rule-set [%s]. Reason: %v", ruleset.Name, err)
		}
		if err := saveRulesets(rulesets); err != nil {
			return "", err
		}
		return fmt.Sprintf("Ruleset [%s] updated successfully.", ruleset.Name), nil
	}

	return "", fmt.Errorf("%s Not Found", id)
}

func (w *scheduledTaskWorkerSupervisor) doUpdateRuleset(ruleset *rulesetConfig) error {
	options := RequestOptions{Redirect: true}
	if ruleset.Type == "Http" {
		settings, err := loadBackendNetworkSettings()
		if err != nil {
			return err
		}
		options.Proxy, err = w.resolveGlobalRequestProxy(settings)
		if err != nil {
			return err
		}
	}
	if ruleset.Format == "source" {
		body, changed, err := w.loadSourceRulesetBody(ruleset, options)
		if err != nil {
			return err
		}
		if !isValidRulesetJSON(body) {
			return errors.New("Not a valid ruleset data")
		}

		count, prettyBody, err := normalizeSourceRulesetBody(body)
		if err != nil {
			return err
		}

		ruleset.Count = count
		if changed {
			if err := os.MkdirAll(filepath.Dir(resolvePath(ruleset.Path)), 0o700); err != nil {
				return err
			}
			if err := atomicWriteFile(resolvePath(ruleset.Path), []byte(prettyBody), 0o600); err != nil {
				return err
			}
		}
	}

	if ruleset.Format == "binary" {
		if ruleset.Type == "File" && ruleset.URL != ruleset.Path {
			if result := w.app.CopyFile(ruleset.URL, ruleset.Path); !result.Flag {
				return errors.New(result.Data)
			}
		} else if ruleset.Type == "Http" {
			result := w.app.Download("GET", ruleset.URL, ruleset.Path, map[string]string{}, "", options)
			if !result.Flag {
				return errors.New(result.Body)
			}
		}
	}

	ruleset.UpdateTime = time.Now().UnixMilli()
	return nil
}

func (w *scheduledTaskWorkerSupervisor) loadSourceRulesetBody(
	ruleset *rulesetConfig, options RequestOptions,
) (body string, shouldWrite bool, err error) {
	switch ruleset.Type {
	case "File":
		content, readErr := os.ReadFile(resolvePath(ruleset.URL))
		return string(content), ruleset.URL != ruleset.Path, readErr
	case "Http":
		result := w.app.Requests("GET", ruleset.URL, map[string]string{}, "", options)
		if !result.Flag {
			return "", false, errors.New(result.Body)
		}
		return result.Body, true, nil
	case "Manual":
		content, readErr := os.ReadFile(resolvePath(ruleset.Path))
		if readErr == nil {
			return string(content), false, nil
		}
		if os.IsNotExist(readErr) {
			return `{"version":1,"rules":[]}`, true, nil
		}
		return "", false, readErr
	default:
		return "", false, fmt.Errorf("unsupported ruleset source type: %s", ruleset.Type)
	}
}

func isValidRulesetJSON(content string) bool {
	var payload map[string]any
	if err := json.Unmarshal([]byte(content), &payload); err != nil {
		return false
	}
	_, ok := payload["rules"]
	return ok
}

func normalizeSourceRulesetBody(content string) (count int, pretty string, err error) {
	var payload map[string]any
	if err := json.Unmarshal([]byte(content), &payload); err != nil {
		return 0, "", err
	}

	rules, ok := payload["rules"].([]any)
	if !ok {
		return 0, "", errors.New("rules must be an array")
	}

	for _, rule := range rules {
		mapping, ok := rule.(map[string]any)
		if !ok {
			count++
			continue
		}
		for _, value := range mapping {
			if list, ok := value.([]any); ok {
				count += len(list)
				continue
			}
			count++
		}
	}

	body, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return 0, "", err
	}

	return count, string(body), nil
}
