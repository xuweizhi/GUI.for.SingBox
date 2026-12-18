package bridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"github.com/shirou/gopsutil/v3/process"
	"gopkg.in/yaml.v3"
)

const applyJournal = "data/.core-apply/pending.json"
const nodeIdentityPath = headlessCoreWorkingDirectory + "/node-identities.json"

type coreApplySnapshot struct {
	PID     int    `json:"pid"`
	Started int64  `json:"started"`
	Active  string `json:"active"`
	Sources string `json:"sources"`
	Runtime string `json:"runtime"`
}
type coreApplyRequest struct {
	Subscription   bool               `json:"subscription,omitempty"`
	StartSelection *string            `json:"startSelection,omitempty"`
	Approval       *selectionApproval `json:"approval,omitempty"`
	owner          string
	session        context.Context
	original       *generatedDocument // generated in process from the pre-update snapshot
	Revisions      map[string]string  `json:"revisions,omitempty"`
	Expected       coreApplySnapshot  `json:"expected"`
	Operation      string             `json:"operation"`
	Catalog        json.RawMessage    `json:"catalog"`
	Profile        string             `json:"profile"`
	Automatic      bool               `json:"automatic,omitempty"`
}
type coreApplyResult struct {
	Reason    string           `json:"reason,omitempty"`
	Selection string           `json:"selection,omitempty"`
	Review    *selectionReview `json:"review,omitempty"`
	State     string           `json:"state"`
	PID       int              `json:"pid"`
}
type applyRecord struct {
	BeforePositions   selectorPositions `json:",omitempty"`
	ExpectedPositions selectorPositions `json:",omitempty"`
	Manual            selectorPositions `json:",omitempty"`
	Phase             string
	Previous          coreApplySnapshot
	Config            []byte
	Catalog           []byte
	Candidate         string
	CandidateCatalog  string
}
type coreLaunch struct {
	Path string
	Args []string
	Env  map[string]string
}

func launchSettings() coreLaunch {
	runtime := getHeadlessKernelRuntimeConfig()
	return coreLaunch{headlessCoreWorkingDirectory + "/" + getHeadlessCoreFileName(), processHeadlessCoreArgs(runtime.Args), processHeadlessCoreEnv(runtime.Env)}
}
func digestBytes(data []byte) string     { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func (launch coreLaunch) digest() string { data, _ := json.Marshal(launch); return digestBytes(data) }

func sourceRevision() (string, error) {
	h := sha256.New()
	var caches []struct {
		Path     string `yaml:"path"`
		Disabled bool   `yaml:"disabled"`
	}
	for _, name := range []string{"profiles.yaml", "subscribes.yaml", "node-groups.yaml", "rulesets.yaml", "plugins.yaml"} {
		data, err := os.ReadFile(resolvePath("data/" + name))
		if err != nil && !os.IsNotExist(err) {
			return "", errors.New("configuration metadata unavailable")
		}
		fmt.Fprintf(h, "%s:%x", name, sha256.Sum256(data))
		if name == "subscribes.yaml" && yaml.Unmarshal(data, &caches) != nil {
			return "", errors.New("cannot identify subscription caches")
		}
	}
	// Node parameters can change without changing the IDs, tags or YAML.
	seen := make(map[string]bool)
	for _, sub := range caches {
		if sub.Disabled || sub.Path == "" {
			continue
		}
		path := resolvePath(sub.Path)
		if seen[path] {
			continue
		}
		seen[path] = true
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			fmt.Fprint(h, "missing\n")
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return "", errors.New("subscription cache unavailable")
		}
		file, err := os.Open(path)
		if err != nil {
			return "", errors.New("subscription cache unavailable")
		}
		digest := sha256.New()
		_, err = io.Copy(digest, file)
		file.Close()
		if err != nil {
			return "", errors.New("cannot read subscription cache")
		}
		fmt.Fprintf(h, "cache:%x\n", digest.Sum(nil))
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (a *App) applySnapshot() (coreApplySnapshot, error) {
	var s coreApplySnapshot
	launch := launchSettings()
	if coreConfigPathFromArgs(launch.Args) != canonicalProcessPath(resolvePath(headlessCoreConfigFilePath), "") {
		return s, errors.New("custom core configuration requires manual stop and start")
	}
	pid := a.findOwnedCore(currentConfig().Kernel.Branch, launch.Args)
	if pid <= 1 || !processMatchesCore(int32(pid), launch.Path, launch.Args) {
		return s, errors.New("managed core does not match launch settings")
	}
	coreStartMu.Lock()
	if !a.sameCoreProcess() || a.coreProcess.Pid != pid {
		coreStartMu.Unlock()
		return s, errors.New("core ownership changed")
	}
	s.PID = pid
	s.Started = a.coreStartTime
	coreStartMu.Unlock()
	active, err := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	if err != nil {
		return s, errors.New("active core configuration unavailable")
	}
	s.Active = digestBytes(active)
	s.Runtime = launch.digest()
	s.Sources, err = sourceRevision()
	return s, err
}

func controllerReady(pid int, config []byte) bool {
	var c headlessCoreConfig
	if json.Unmarshal(config, &c) != nil {
		return false
	}
	api := c.Experimental.ClashAPI
	address, port, err := localController(api.ExternalController)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if !ownsLocalController(ctx, pid, port) {
		return false
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, resource := range []string{"/configs", "/proxies"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+resource, nil)
		if err != nil {
			return false
		}
		if api.Secret != "" {
			req.Header.Set("Authorization", "Bearer "+api.Secret)
		}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		var data map[string]json.RawMessage
		err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&data)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || len(data) == 0 || resource == "/proxies" && data["proxies"] == nil {
			return false
		}
	}
	return true
}

func ownsLocalController(ctx context.Context, pid, port int) bool {
	proc, err := process.NewProcess(int32(pid))
	if err != nil {
		return false
	}
	sockets, err := proc.ConnectionsWithContext(ctx)
	if err != nil {
		return false
	}
	for _, socket := range sockets {
		if socket.Status == "LISTEN" && int(socket.Laddr.Port) == port && isLocalBind(socket.Laddr.IP) {
			return true
		}
	}
	return false
}

func (a *App) launchReady(launch coreLaunch, config []byte) (int, error) {
	result := a.ExecBackground(launch.Path, launch.Args, "", "", ExecOptions{PidFile: headlessCorePidFilePath, LogFile: logFilePath("core", time.Now()), Env: launch.Env, requireNew: true})
	if !result.Flag {
		return 0, errors.New("launch failed")
	}
	pid, err := strconv.Atoi(result.Data)
	if err != nil || pid <= 1 {
		return 0, errors.New("invalid process ID")
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		coreStartMu.Lock()
		same := a.sameCoreProcess() && a.coreProcess.Pid == pid
		coreStartMu.Unlock()
		if !same {
			return 0, errors.New("core exited before readiness")
		}
		if controllerReady(pid, config) {
			return pid, nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	if err := a.stopOwnedCore(pid, 3); err != nil {
		return pid, errors.New("failed to stop unready core")
	}
	return 0, errors.New("core readiness timeout")
}

func validateCandidate(launch coreLaunch, config []byte) error {
	if !singleManagedConfig(launch.Args) {
		return errExtraConfig
	}
	if err := validateRulesetReferences(config); err != nil {
		return err
	}
	dir := resolvePath("data/.core-apply")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "validate-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(config)
	if file.Close() != nil || writeErr != nil {
		return errors.New("cannot stage core configuration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, resolvePath(launch.Path), "check", "--disable-color", "-c", file.Name(), "-D", resolvePath(headlessCoreWorkingDirectory))
	SetCmdWindowHidden(cmd)
	cmd.Env = os.Environ()
	for k, v := range launch.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if cmd.Run() != nil {
		return errors.New("candidate check failed; original core still running")
	}
	return nil
}

func (r *applyRecord) persist(phase string) error {
	r.Phase = phase
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return atomicWriteFile(resolvePath(applyJournal), raw, 0600)
}
func installRuntime(config, catalog []byte) error {
	if err := atomicWriteFile(resolvePath(headlessCoreConfigFilePath), config, 0600); err != nil {
		return err
	}
	if len(catalog) != 0 {
		return atomicWriteFile(resolvePath(nodeIdentityPath), catalog, 0600)
	}
	err := os.Remove(resolvePath(nodeIdentityPath))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

type coreSwitch struct {
	stop   func(int, int) error
	start  func(coreLaunch, []byte) (int, error)
	launch coreLaunch
}

// installRuntime replaces config first and then the catalog. A stopped
// journal can therefore describe a partially installed candidate.
func (r *applyRecord) verifyRuntime() error {
	active, err := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	if err != nil {
		return errors.New("cannot read runtime configuration during recovery")
	}
	catalog, err := os.ReadFile(resolvePath(nodeIdentityPath))
	if err != nil && !os.IsNotExist(err) {
		return errors.New("cannot read node catalog during recovery")
	}
	configHash := digestBytes(active)
	catalogHash := digestBytes(catalog)
	previous := configHash == r.Previous.Active && catalogHash == digestBytes(r.Catalog)
	candidate := configHash == r.Candidate && catalogHash == r.CandidateCatalog
	switch r.Phase {
	case "prepared":
		if previous {
			return nil
		}
	case "stopped":
		if previous || candidate || (configHash == r.Candidate && catalogHash == digestBytes(r.Catalog)) {
			return nil
		}
	case "installed", "ready":
		if candidate {
			return nil
		}
	}
	return errors.New("runtime files changed during recovery; manual verification required")
}

func (c coreSwitch) restore(r *applyRecord) (coreApplyResult, error) {
	failure := coreApplyResult{State: "recoveryFailed"}
	if r.Previous.Runtime != c.launch.digest() || digestBytes(r.Config) != r.Previous.Active {
		return failure, errors.New("cannot verify previous configuration or launch settings")
	}
	if err := r.verifyRuntime(); err != nil {
		return failure, err
	}
	// Never repeat an attempted recovery after an interrupted restore.
	if err := r.persist("restoring"); err != nil {
		return failure, err
	}
	if err := installRuntime(r.Config, r.Catalog); err != nil {
		return failure, err
	}
	pid, err := c.start(c.launch, r.Config)
	if err != nil {
		return failure, errors.New("previous core did not become ready")
	}
	if !verifyPositions(pid, r.Config, r.BeforePositions) {
		return coreApplyResult{State: "recoveryFailed", PID: pid, Selection: "unknown"}, errors.New("restored core selection needs verification")
	}
	_ = os.Remove(resolvePath(applyJournal))
	result := coreApplyResult{State: "restored", PID: pid}
	if r.BeforePositions != nil {
		result.Selection = "preserved"
	}
	return result, nil
}

func (c coreSwitch) run(r *applyRecord, config, catalog []byte) (coreApplyResult, error) {
	r.Candidate = digestBytes(config)
	r.CandidateCatalog = digestBytes(catalog)
	if err := r.persist("prepared"); err != nil {
		return coreApplyResult{}, err
	}
	if err := c.stop(r.Previous.PID, 5); err != nil {
		// No runtime files were installed. An explicit stop failure must not
		// cause a later service restart to start the core on the user's behalf.
		_ = os.Remove(resolvePath(applyJournal))
		return coreApplyResult{}, err
	}
	if r.persist("stopped") == nil && installRuntime(config, catalog) == nil && r.persist("installed") == nil {
		pid, err := c.start(c.launch, config)
		if err == nil && r.ExpectedPositions != nil {
			if runtimeErr := r.verifyRuntime(); runtimeErr != nil {
				return coreApplyResult{State: "recoveryFailed", PID: pid, Selection: "unknown"}, runtimeErr
			}
		}
		if err == nil && (applySelectedMembers(pid, config, r.Manual) != nil || !verifyPositions(pid, config, r.ExpectedPositions)) {
			if c.stop(pid, 5) != nil {
				return coreApplyResult{State: "recoveryFailed", PID: pid, Selection: "unknown"}, errors.New("cannot stop unverified candidate")
			}
			result, restoreErr := c.restore(r)
			result.Reason = "selectionVerifyFailed"
			return result, restoreErr
		}
		if err == nil {
			if r.persist("ready") == nil {
				_ = os.Remove(resolvePath(applyJournal))
			}
			result := coreApplyResult{State: "applied", PID: pid}
			if r.ExpectedPositions != nil {
				result.Selection = "preserved"
				if r.Manual != nil {
					result.Selection = "confirmed"
				}
			}
			return result, nil
		}
		if pid > 0 {
			return coreApplyResult{State: "recoveryFailed", PID: pid}, errors.New("candidate may still be running; recovery suspended")
		}
	}
	return c.restore(r)
}

var operationPattern = regexp.MustCompile(`^[0-9]{1,10}(-[0-9]{1,10}){3}$`)

func (a *App) applyCandidate(req coreApplyRequest) (coreApplyResult, error) {
	var empty coreApplyResult
	if !operationPattern.MatchString(req.Operation) {
		return empty, errors.New("invalid operation")
	}
	if !a.lifecycle.TryLock() {
		return empty, errors.New("core operation in progress")
	}
	defer a.lifecycle.Unlock()
	if req.Operation == a.lastOperation && req.owner == a.lastApplyOwner {
		return a.lastApply, nil
	}
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	a.sweepSelectionTickets(time.Now())
	ticket, pending := a.selectionTickets[req.Operation]
	if pending && ticket.owner != req.owner || !pending && req.Approval != nil {
		return empty, errors.New("approvalExpired")
	}
	path := stagedConfig(req.Operation)
	info := privatePreviewInfo(path)
	if info == nil {
		return empty, errors.New("candidate unavailable")
	}
	config, err := os.ReadFile(path)
	if err != nil {
		return empty, errors.New("candidate unavailable")
	}
	keepStage := false
	defer func() {
		if keepStage {
			return
		}
		delete(a.selectionTickets, req.Operation)
		if pending {
			removeSelectionPreview(req.Operation, ticket.seal)
		} else if current := privatePreviewInfo(path); current != nil && previewFileID(info) == previewFileID(current) {
			_ = os.Remove(path)
		}
	}()
	if pending && ticket.seal != previewSeal(info, digestBytes(config)) {
		return empty, errors.New("approvalExpired")
	}
	// Runtime-only edits use the installed document and Expected snapshot.
	if req.Revisions != nil {
		if err := checkCoreRevisions(req.Revisions); err != nil {
			return empty, err
		}
	}
	result, err := a.applyLocked(req, config)
	if err == nil && !req.Automatic && result.Review != nil {
		if err := a.retainSelectionPreview(req.Operation, info); err != nil {
			return empty, err
		}
		keepStage = true
	}
	return result, err
}

func checkCoreRecovery() error {
	if _, err := os.Stat(resolvePath(upgradeJournal)); !os.IsNotExist(err) {
		return errors.New("unfinished core upgrade requires attention")
	}
	if _, err := os.Stat(resolvePath(applyJournal)); !os.IsNotExist(err) {
		return errors.New("unfinished core recovery requires attention")
	}
	return nil
}

// Both the UI and the worker enter with the lifecycle and data locks held.
func (a *App) applyLocked(req coreApplyRequest, config []byte) (coreApplyResult, error) {
	var empty coreApplyResult
	if err := checkCoreRecovery(); err != nil {
		return empty, err
	}
	graph, err := candidateGraph(config, req.Catalog)
	if err != nil || req.Profile != graph.catalog.ProfileID {
		return empty, errors.New("configuration catalog mismatch")
	}
	launch := launchSettings()
	snap, err := a.applySnapshot()
	if err != nil || snap != req.Expected {
		return empty, errors.New("stale core or configuration")
	}
	previous, err := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	if err != nil || digestBytes(previous) != snap.Active || !controllerReady(snap.PID, previous) {
		return empty, errors.New("cannot confirm active core readiness")
	}
	oldCatalog, err := os.ReadFile(resolvePath(nodeIdentityPath))
	if err != nil && !os.IsNotExist(err) {
		return empty, errors.New("cannot preserve active node catalog")
	}
	plan, planErr := a.prepareSelection(req, previous, oldCatalog, graph)
	if planErr != nil {
		if req.Automatic {
			reason := "selectionUnknown"
			if errors.Is(planErr, errSelectionChanged) {
				reason = "selectionChanged"
			}
			return coreApplyResult{State: "pending", PID: snap.PID, Reason: reason}, nil
		}
		return empty, planErr
	}
	if plan != nil {
		if !a.approveSelection(plan, req, config, oldCatalog) {
			if req.Approval != nil || (!req.Automatic && (plan.Review == nil || plan.Review.Token == "")) {
				return empty, errors.New("approvalExpired")
			}
			return coreApplyResult{State: "pending", Reason: "selectionReview", PID: snap.PID, Review: plan.Review}, nil
		}
		config, req.Catalog, err = plan.prepareCandidate(graph, config, req.Catalog)
		if err != nil {
			return empty, err
		}
	}
	if err := validateCandidate(launch, config); err != nil {
		return empty, err
	}
	if check, err := a.applySnapshot(); err != nil || check != snap {
		return empty, errors.New("core or sources changed before stop")
	}
	if plan != nil {
		current, readErr := os.ReadFile(resolvePath(nodeIdentityPath))
		if (readErr != nil && !os.IsNotExist(readErr)) || !bytes.Equal(current, oldCatalog) || !verifyPositions(snap.PID, previous, plan.Before) {
			if req.Automatic {
				return coreApplyResult{State: "pending", PID: snap.PID, Reason: "selectionChanged"}, nil
			}
			return empty, errSelectionChanged
		}
	}
	// An expired login invalidates its approval up to the commit point.
	// After the switch begins it must run through verification or recovery.
	if req.session != nil && req.session.Err() != nil {
		return empty, errors.New("core operation session expired")
	}
	var result coreApplyResult
	if req.Automatic && equivalentConfig(previous, config) && a.coreInputsUnchanged(snap) {
		if !bytes.Equal(previous, config) {
			req.Catalog, err = rebindCatalog(req.Catalog, previous)
			if err != nil {
				return empty, err
			}
		}
		// Node identities and subscription versions can change independently
		// of the bytes consumed by sing-box. Keep the catalog in sync.
		if !bytes.Equal(oldCatalog, req.Catalog) {
			if err := atomicWriteFile(resolvePath(nodeIdentityPath), req.Catalog, 0600); err != nil {
				return empty, err
			}
		}
		result = coreApplyResult{State: "unchanged", PID: snap.PID}
		if plan != nil {
			result.Selection = "preserved"
		}
	} else {
		tx := coreSwitch{a.stopOwnedCore, a.launchReady, launch}
		r := &applyRecord{Previous: snap, Config: previous, Catalog: oldCatalog}
		if plan != nil {
			r.ExpectedPositions, r.BeforePositions, r.Manual = plan.Expected, plan.Before, plan.Manual
		}
		result, err = tx.run(r, config, req.Catalog)
		if err != nil {
			return result, err
		}
	}
	a.lastOperation, a.lastApplyOwner = req.Operation, req.owner
	a.lastApply = result
	return result, nil
}

// Called before auto-start. A surviving verified process always takes priority.
func (a *App) recoverCoreApply() (bool, error) {
	raw, err := os.ReadFile(resolvePath(applyJournal))
	if os.IsNotExist(err) {
		return false, nil
	}
	var r applyRecord
	if err != nil || json.Unmarshal(raw, &r) != nil {
		return true, errors.New("invalid core recovery record")
	}
	launch := launchSettings()
	if launch.digest() != r.Previous.Runtime {
		return true, errors.New("launch settings changed during recovery")
	}
	active, _ := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	pid := a.findOwnedCore(currentConfig().Kernel.Branch, launch.Args)
	if pid > 0 {
		// A stopped journal can describe a partially written pair. Only
		// accept phases in which the matching core could have been launched.
		if r.Phase != "prepared" && r.Phase != "installed" && r.Phase != "ready" {
			return true, errors.New("unexpected running core during recovery")
		}
		if err := r.verifyRuntime(); err != nil {
			return true, err
		}
		if !controllerReady(pid, active) {
			return true, errors.New("running core needs manual verification")
		}
		expected := r.ExpectedPositions
		if r.Phase == "prepared" {
			expected = r.BeforePositions
		}
		if !verifyPositions(pid, active, expected) {
			return true, errors.New("running core selection needs manual verification")
		}
		return true, os.Remove(resolvePath(applyJournal))
	}
	if uncertainProcess() {
		return true, errors.New("core ownership uncertain during recovery")
	}
	switch r.Phase {
	case "ready":
		if err := r.verifyRuntime(); err != nil {
			return true, err
		}
		return false, os.Remove(resolvePath(applyJournal))
	case "prepared", "stopped", "installed":
		tx := coreSwitch{a.stopOwnedCore, a.launchReady, launch}
		_, err := tx.restore(&r)
		return true, err
	default:
		return true, errors.New("previous recovery interrupted; automatic retry disabled")
	}
}
