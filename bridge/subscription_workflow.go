package bridge

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type workflowQuery struct {
	ID       string   `json:"id"`
	Revision string   `json:"revision"`
	IDs      []string `json:"subscriptionIds,omitempty"`
}
type workflowSource struct {
	ID                string `json:"id"`
	Mode              string `json:"requestMode"`
	CustomProxySource string `json:"customProxySource,omitempty"`
	After             string `json:"afterUpdate"`
	Executor          string `json:"executor"`
	Reason            string `json:"reason,omitempty"`
	Script            bool   `json:"script,omitempty"`
	Pending           bool   `json:"pending,omitempty"`
}
type workflowPreview struct {
	ID          string           `json:"id"`
	Token       string           `json:"token,omitempty"`
	Expires     int64            `json:"expires,omitempty"`
	Revision    string           `json:"subscriptionRevision"`
	Executor    string           `json:"executor"`
	Application string           `json:"application"`
	Items       []workflowSource `json:"items"`
}
type workflowTicket struct {
	owner     string
	expires   time.Time
	workflow  subscriptionWorkflow
	preview   workflowPreview
	revisions map[string]string
	claimed   bool
}
type workflowExecution struct {
	ticket workflowTicket
	op     *operationEntry
}
type workflowItemResult struct {
	ID        string              `json:"id"`
	State     string              `json:"state"`
	Retryable bool                `json:"retryable"`
	Changes   *subscriptionCounts `json:"changes,omitempty"`
}
type workflowResult struct {
	ID    string               `json:"workflowId"`
	Items []workflowItemResult `json:"items"`
}

func workflowPolicy(requested, policy string) string {
	if requested == "" {
		return policy
	}
	if requested == "save" || policy != "apply" && policy != "apply-test" {
		return "save"
	}
	if requested == "apply-test" && policy == "apply-test" {
		return "apply-test"
	}
	return "apply"
}

// Apply only explicit overrides on the request copy. Resolving "global" into
// "custom" here would reactivate the source's hidden, previously saved URL.
func workflowRequest(sub subscriptionConfig, mode string) subscriptionConfig {
	if mode != "inherit" && mode != "" {
		sub.RequestProxyMode = mode
	}
	return sub
}

func subscriptionCustomProxy(sub subscriptionConfig, settings backendNetworkSettings) (address, source string, err error) {
	address, source = settings.CustomProxy, "global"
	if strings.TrimSpace(sub.RequestProxyMode) == "custom" && strings.TrimSpace(sub.CustomProxy) != "" {
		address, source = sub.CustomProxy, "subscription"
	}
	address = normalizeRequestProxyGo(address)
	proxy, err := url.Parse(address)
	if err != nil || proxy.Hostname() == "" || !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, proxy.Scheme) {
		return "", "", errors.New("proxyUnavailable")
	}
	return address, source, nil
}

func workflowProxy(sub subscriptionConfig, settings backendNetworkSettings, override string) (string, string, error) {
	sub = workflowRequest(sub, override)
	mode := resolveSubscriptionProxyMode(sub, settings)
	switch mode {
	case "none", "system", "kernel":
		return mode, "", nil
	case "custom":
		_, source, err := subscriptionCustomProxy(sub, settings)
		return mode, source, err
	}
	return "", "", errors.New("proxyUnavailable")
}

// Preview is entirely local. No provider requests, generation, user scripts,
// or probes are run while the user is reviewing the proposed scope.
func (a *App) previewWorkflow(who *webIdentity, q workflowQuery) (workflowPreview, error) {
	var out workflowPreview
	w := a.taskWorker()
	busy := !w.taskMu.TryLock()
	if !busy {
		w.taskMu.Unlock()
	}
	dataMutationMu.Lock()
	ticket, err := w.describeWorkflow(q, busy)
	dataMutationMu.Unlock()
	if err != nil {
		return out, err
	}
	out = ticket.preview
	if out.Executor == "blocked" {
		return out, nil
	}
	a.workflowMu.Lock()
	defer a.workflowMu.Unlock()
	if a.workflowPreviews == nil {
		a.workflowPreviews = map[string]workflowTicket{}
	}
	now := time.Now()
	for token, t := range a.workflowPreviews {
		if now.After(t.expires) {
			delete(a.workflowPreviews, token)
		}
	}
	if len(a.workflowPreviews) >= 256 {
		oldest := ""
		for id, t := range a.workflowPreviews {
			if oldest == "" || t.expires.Before(a.workflowPreviews[oldest].expires) {
				oldest = id
			}
		}
		delete(a.workflowPreviews, oldest)
	}
	ticket.owner = who.owner
	ticket.expires = now.Add(5 * time.Minute)
	out.Token = rand.Text()
	out.Expires = ticket.expires.UnixMilli()
	a.workflowPreviews[out.Token] = ticket
	return out, nil
}

func (w *scheduledTaskWorkerSupervisor) describeWorkflow(q workflowQuery, busy bool) (workflowTicket, error) {
	var ticket workflowTicket
	list, err := readWorkflows(resolvePath(workflowFilePath))
	if err != nil {
		return ticket, err
	}
	if q.Revision != list.Revision {
		return ticket, errWorkflowConflict
	}
	index := slices.IndexFunc(list.Items, func(item subscriptionWorkflow) bool { return item.ID == q.ID })
	if index < 0 {
		return ticket, errWorkflowConflict
	}
	flow := list.Items[index]
	if q.IDs != nil {
		if len(q.IDs) == 0 {
			return ticket, errWorkflowInvalid
		}
		ids := map[string]bool{}
		for _, id := range q.IDs {
			if ids[id] {
				return ticket, errWorkflowInvalid
			}
			ids[id] = true
		}
		flow.IDs = slices.DeleteFunc(slices.Clone(flow.IDs), func(id string) bool { return !ids[id] })
		if len(flow.IDs) != len(ids) {
			return ticket, errWorkflowInvalid
		}
	}
	ticket.workflow = flow
	out := workflowPreview{ID: flow.ID, Executor: "server", Application: "server"}
	records, err := loadSubscriptions()
	if err != nil {
		return ticket, errWorkflowInvalid
	}
	settings, err := loadBackendNetworkSettings()
	if err != nil {
		return ticket, errWorkflowInvalid
	}
	plugins, err := loadPlugins()
	if err != nil {
		return ticket, errWorkflowInvalid
	}
	byID := map[string]subscriptionConfig{}
	duplicates := map[string]bool{}
	owners := map[string]int{}
	for _, s := range records {
		if _, found := byID[s.ID]; found || s.ID == "" {
			duplicates[s.ID] = true
		}
		byID[s.ID] = s
		if s.Path != "" {
			owners[resourcePathKey(s.Path)]++
		}
		if s.Type == "File" && s.URL != "" {
			owners[resourcePathKey(s.URL)]++
		}
	}
	ui, script := false, false
	for _, plugin := range plugins {
		if plugin.Disabled {
			continue
		}
		for _, trigger := range plugin.Triggers {
			switch trigger {
			case "on::subscribe":
				ui = ui || plugin.HasUI
				script = true
			case "on::generate", "on::before::core::start", "on::before::core::stop", "on::core::started", "on::core::stopped":
				out.Application = "web"
			}
		}
	}
	// The script executor can be started on demand without running it here.
	available := w.info().NodeReady
	if !available {
		_, nodeErr := findNodeBinary()
		_, scriptErr := os.Stat(resolvePath(scheduledTaskWorkerScriptDst))
		available = nodeErr == nil && scriptErr == nil
	}
	if !available {
		out.Application = "web"
	}
	if raw, e := os.ReadFile(resolvePath(profilesFilePath)); e == nil {
		var profiles []struct {
			ID     string `yaml:"id"`
			Script struct {
				Code string `yaml:"code"`
			} `yaml:"script"`
		}
		if yaml.Unmarshal(raw, &profiles) != nil {
			out.Application = "web"
		}
		for _, profile := range profiles {
			if profile.ID == currentConfig().Kernel.Profile && strings.TrimSpace(profile.Script.Code) != "const onGenerate = async (config) => {\n  return config\n}" {
				out.Application = "web"
			}
		}
	}
	var catalog struct {
		SubscriptionVersions map[string]string `json:"subscriptionVersions"`
		Dependencies         []string          `json:"subscriptionDependencies"`
		Pending              bool              `json:"pending"`
	}
	if data, e := os.ReadFile(resolvePath(nodeIdentityPath)); e == nil {
		_ = json.Unmarshal(data, &catalog)
	}
	pending := func(s subscriptionConfig) bool {
		d := s.LastDiff
		installed := catalog.SubscriptionVersions[s.ID]
		return d != nil && d.Version != "" && catalog.SubscriptionVersions != nil && installed != d.Version &&
			(installed != "" || d.VersionChanged || *d.counts() != (subscriptionCounts{}))
	}
	// A subset retry must also disclose saved changes in other sources used
	// by the active profile. A failed item cannot authorize applying those.
	for _, id := range catalog.Dependencies {
		if pending(byID[id]) {
			out.Application = "review"
			break
		}
	}
	anyApply := false
	for _, id := range flow.IDs {
		sub, found := byID[id]
		row := workflowSource{ID: id, After: workflowPolicy(flow.After, sub.UpdatePolicy), Executor: "server", Mode: "file", Script: script || !isDefaultSubscribeScript(sub.Script)}
		if row.After != "save" {
			anyApply = true
		}
		row.Pending = catalog.Pending || pending(sub)
		if row.Pending {
			out.Application = "review"
		}
		dest := resolvePath(sub.Path)
		expectedOwners := 1
		if sub.Type == "File" && sub.URL == sub.Path {
			dest = resolvePath(processedSubscriptionPath(sub.ID, sub.URL))
			expectedOwners = 0
		}
		var proxyErr error
		if sub.Type == "Http" {
			row.Mode, row.CustomProxySource, proxyErr = workflowProxy(sub, settings, flow.Mode)
		}
		switch {
		case !found:
			row.Reason = "missing"
		case len(duplicates) > 0:
			row.Reason = "duplicate"
		case sub.Disabled:
			row.Reason = "disabled"
		case sub.Type != "Http" && sub.Type != "File":
			row.Reason = "manual"
		case sub.Path == "" || sub.URL == "":
			row.Reason = "incomplete"
		case busy:
			row.Reason = "busy"
		case owners[resourcePathKey(dest)] != expectedOwners || checkResourceTargets(subscribesFilePath, dest) != nil:
			row.Reason = "shared"
		case !validBatchDestination(dest):
			row.Reason = "destination"
		case sub.Type == "Http" && proxyErr != nil:
			row.Reason = "proxyUnavailable"
		case sub.Type == "File":
			if info, e := os.Stat(resolvePath(sub.URL)); e != nil || !info.Mode().IsRegular() {
				row.Reason = "fileUnavailable"
			}
		}
		switch {
		case row.Reason != "":
			row.Executor = "blocked"
			out.Executor = "blocked"
		case row.Mode == "kernel":
			row.Executor = "web"
			row.Reason = "kernel"
		case ui:
			row.Executor = "web"
			row.Reason = "plugin"
		case !available:
			row.Executor = "web"
			row.Reason = "worker"
		}
		if row.Executor == "web" && out.Executor != "blocked" {
			out.Executor = "web"
		}
		out.Items = append(out.Items, row)
	}
	if !anyApply {
		out.Application = "save"
	} else if out.Executor == "web" && out.Application == "server" {
		out.Application = "web"
	}
	if out.Executor != "blocked" {
		task := scheduledTaskConfig{Type: "update::subscription", Subscriptions: flow.IDs}
		refresh, err := snapshotSubscriptionRefreshLocked(task)
		if err != nil {
			return ticket, errWorkflowInvalid
		}
		ticket.revisions = refresh.revisions
		ticket.revisions[resolvePath(workflowFilePath)] = list.Revision
		for _, path := range []string{"data/user.yaml", profilesFilePath, nodeGroupsMetadata, rulesetsFilePath, nodeIdentityPath} {
			path = resolvePath(path)
			ticket.revisions[path], err = fileRevision(path)
			if err != nil {
				return ticket, errWorkflowInvalid
			}
		}
		out.Revision = refresh.revisions[resolvePath(subscribesFilePath)]
	}
	ticket.preview = out
	return ticket, nil
}

func (t workflowTicket) live(who *webIdentity) bool {
	return who != nil && who.ctx != nil && t.owner == who.owner && time.Now().Before(t.expires) && who.ctx.Err() == nil
}

func (t workflowTicket) current() bool {
	for path, revision := range t.revisions {
		if checkFileRevision(path, revision) != nil {
			return false
		}
	}
	return true
}

func (a *App) startWorkflow(who *webIdentity, token, key string) (string, error) {
	if !workflowID.MatchString(key) {
		return "", errWorkflowInvalid
	}
	a.workflowMu.Lock()
	defer a.workflowMu.Unlock()
	r := a.operations()
	// Replays must be resolved before checking the single-use preview, even
	// after a successful publication has changed all input revisions.
	r.mu.Lock()
	r.prune()
	for _, entry := range r.entries {
		if entry.owner == who.owner && entry.Kind == workflowKind && entry.key == key {
			r.mu.Unlock()
			raw, _ := json.Marshal(token)
			if entry.digest != digestBytes(raw) {
				return "", errors.New("request id reused")
			}
			return entry.ID, nil
		}
	}
	r.mu.Unlock()
	ticket, ok := a.workflowPreviews[token]
	if !ok || ticket.preview.Executor != "server" || !ticket.live(who) {
		return "", errWorkflowExpired
	}
	dataMutationMu.Lock()
	fresh := ticket.current()
	dataMutationMu.Unlock()
	if !ticket.live(who) {
		return "", errWorkflowExpired
	}
	if !fresh {
		return "", errWorkflowConflict
	}
	op, newRun, err := r.begin(who, workflowKind, key, token, true)
	if err != nil {
		return "", err
	}
	if newRun {
		delete(a.workflowPreviews, token)
		go a.runWorkflow(workflowExecution{ticket: ticket, op: op})
	}
	return op.ID, nil
}

func (a *App) runWorkflow(run workflowExecution) {
	r := a.operations()
	op, t := run.op, run.ticket
	flow := t.workflow
	total := len(flow.IDs)
	r.progress(op, "preparing", workflowResult{ID: flow.ID, Items: []workflowItemResult{}}, total, 0)
	// The initiating HTTP request has already returned. Hold our own leases
	// across download, conversion, publication, optional apply and recovery.
	fail := func(code string) { r.finish(op, "failed", code, 0) }
	defer func() {
		if recover() != nil {
			fail("commitUnknown")
		}
	}()
	if !backupRPCMu.TryRLock() {
		fail("busy")
		return
	}
	defer backupRPCMu.RUnlock()
	if !a.maintenance.TryRLock() {
		fail("busy")
		return
	}
	defer a.maintenance.RUnlock()
	w := a.taskWorker()
	if !w.taskMu.TryLock() {
		fail("busy")
		return
	}
	defer w.taskMu.Unlock()
	if _, err := os.Stat(resolvePath(upgradeJournal)); !os.IsNotExist(err) {
		fail("busy")
		return
	}
	task := scheduledTaskConfig{Type: "update::subscription", Subscriptions: flow.IDs}
	items, batch, err := w.refreshSubscriptionsWith(task, nil, &run)
	// Once commit has won, a revoked session cannot change the result of
	// the write. Registry completion handles cancellation before that point.
	if errors.Is(err, context.Canceled) {
		r.finish(op, "cancelled", "cancelled", 0)
		return
	}
	items, summary := w.subscriptionResult(batch, items, err, op)
	detail := workflowResult{ID: flow.ID, Items: make([]workflowItemResult, 0, total)}
	for _, item := range items {
		if item.Action != "" {
			continue
		}
		row := workflowItemResult{ID: item.ID, Changes: item.Changes, State: "saved"}
		switch {
		case item.Uncommitted:
			row.State = "uncommitted"
		case !item.OK:
			row.State = "failed"
			row.Retryable = err == nil && slices.ContainsFunc(t.preview.Items, func(v workflowSource) bool { return v.ID == item.ID && !v.Script })
		case item.Changes != nil && *item.Changes == (subscriptionCounts{}):
			row.State = "unchanged"
		}
		detail.Items = append(detail.Items, row)
	}
	r.progress(op, "finishing", detail, total, len(detail.Items))
	r.finishSubscription(op, summary)
}

// Web-only sources keep the existing browser converter. Bind its publication
// to exactly the rows and input revisions that were previewed.
func (a *App) confirmWebWorkflow(who *webIdentity, token string) (bool, error) {
	a.workflowMu.Lock()
	defer a.workflowMu.Unlock()
	t, ok := a.workflowPreviews[token]
	if !ok || t.claimed || t.preview.Executor != "web" || !t.live(who) {
		return false, errWorkflowExpired
	}
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	if !t.current() {
		return false, errWorkflowConflict
	}
	if !t.live(who) {
		return false, errWorkflowExpired
	}
	t.claimed = true
	t.expires = time.Now().Add(15 * time.Minute)
	a.workflowPreviews[token] = t
	return true, nil
}

func (a *App) commitWebWorkflow(who *webIdentity, req subscriptionBatchRequest) subscriptionBatchResult {
	a.workflowMu.Lock()
	defer a.workflowMu.Unlock()
	t, ok := a.workflowPreviews[req.WorkflowToken]
	invalid := subscriptionBatchResult{Code: "conflict"}
	if !ok || !t.claimed || !t.live(who) {
		return invalid
	}
	delete(a.workflowPreviews, req.WorkflowToken)
	for _, item := range req.Items {
		if !slices.Contains(t.workflow.IDs, item.ID) {
			return invalid
		}
	}
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	if !t.live(who) || !t.current() {
		return invalid
	}
	return commitSubscriptionBatchLocked(req, func() bool { return t.live(who) })
}
