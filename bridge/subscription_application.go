package bridge

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type subscriptionApplication struct {
	Selection string         `json:"selection,omitempty"`
	Errors    map[string]int `json:"errors,omitempty"`
	Batch     string         `json:"batch"`
	State     string         `json:"state"`
	Reason    string         `json:"reason,omitempty"`
	Tested    int            `json:"tested,omitempty"`
	Failed    int            `json:"failed,omitempty"`
	Skipped   int            `json:"skipped,omitempty"`
}
type generationSnapshot struct {
	Profile       map[string]any       `json:"profile"`
	Branch        string               `json:"branch"`
	Groups        []map[string]any     `json:"groups"`
	Rulesets      []map[string]any     `json:"rulesets"`
	Subscriptions []subscriptionConfig `json:"subscriptions"`
	Caches        map[string]string    `json:"caches"`
	state         coreApplySnapshot
}
type generatedDocument struct {
	Text         string          `json:"text"`
	Catalog      json.RawMessage `json:"catalog"`
	Dependencies []string        `json:"dependencies"`
}
type subscriptionBatch struct {
	startSelection *string
	application    subscriptionApplication
	policies       map[string]string
	before, after  *generationSnapshot
}

// Collect immutable inputs while the metadata lock is held. The worker never receives
// the application's path or permission to evaluate a profile script in this request.
func (w *scheduledTaskWorkerSupervisor) generationSnapshot() *generationSnapshot {
	kernel := currentConfig().Kernel
	if kernel.Profile == "" || w.app == nil {
		return nil
	}
	state, err := w.app.applySnapshot()
	if err != nil {
		return nil
	}
	input := &generationSnapshot{state: state, Branch: kernel.Branch, Caches: map[string]string{}, Groups: []map[string]any{}, Rulesets: []map[string]any{}}
	read := func(path string, target *[]map[string]any) bool {
		data, err := os.ReadFile(resolvePath(path))
		if os.IsNotExist(err) {
			return true
		}
		if err != nil || yaml.Unmarshal(data, target) != nil {
			return false
		}
		if *target == nil {
			*target = []map[string]any{}
		}
		return true
	}
	plugins, err := loadPlugins()
	if err != nil {
		return nil
	}
	for _, plugin := range plugins {
		if plugin.Disabled {
			continue
		}
		for _, trigger := range plugin.Triggers {
			switch trigger {
			case "on::generate", "on::before::core::start", "on::before::core::stop", "on::core::started", "on::core::stopped":
				return nil
			}
		}
	}
	var profiles []map[string]any
	if !read(profilesFilePath, &profiles) || !read("data/node-groups.yaml", &input.Groups) || !read(rulesetsFilePath, &input.Rulesets) {
		return nil
	}
	for _, p := range profiles {
		if p["id"] == kernel.Profile {
			input.Profile = p
			break
		}
	}
	if input.Profile == nil {
		return nil
	}
	input.Subscriptions, err = loadSubscriptions()
	if err != nil {
		return nil
	}
	var total int
	for i := range input.Subscriptions {
		sub := &input.Subscriptions[i]
		// Only generation metadata is needed. Do not pass provider credentials.
		*sub = subscriptionConfig{ID: sub.ID, Name: sub.Name, Path: sub.Path, Disabled: sub.Disabled, Proxies: sub.Proxies, ImportedDns: sub.ImportedDns, PreferOutboundDns: sub.PreferOutboundDns, OutboundDns: sub.OutboundDns, LastDiff: sub.LastDiff}
		path := filepath.ToSlash(filepath.Clean(sub.Path))
		if !strings.HasPrefix(path, "data/subscribes/") && !strings.HasPrefix(path, "data/local/") {
			continue
		}
		body, err := os.ReadFile(resolvePath(path))
		if err == nil {
			total += len(body)
			if total > 32<<20 {
				return nil
			}
			input.Caches[sub.Path] = string(body)
		}
	}
	return input
}

func (w *scheduledTaskWorkerSupervisor) beginSubscriptionBatch(task scheduledTaskConfig) *subscriptionBatch {
	return w.beginSubscriptionBatchWithPolicy(task, "")
}
func (w *scheduledTaskWorkerSupervisor) beginSubscriptionBatchWithPolicy(task scheduledTaskConfig, requested string) *subscriptionBatch {
	if task.Type != "update::subscription" && task.Type != "update::all::subscription" && task.Type != "update::all::subscription::sync-outbound-refs" {
		return nil
	}
	subscriptions, err := loadSubscriptions()
	if err != nil {
		return nil
	}
	batch := &subscriptionBatch{policies: map[string]string{}, application: subscriptionApplication{Batch: rand.Text(), State: "pending"}}
	apply := false
	managed := false
	for _, sub := range collectTargetSubscriptions(task, subscriptions) {
		if sub.Disabled {
			continue
		}
		policy := workflowPolicy(requested, sub.UpdatePolicy)
		batch.policies[sub.ID] = policy
		switch policy {
		case "apply", "apply-test":
			managed = true
			apply = true
		case "save":
			managed = true
		}
	}
	if !managed {
		return nil
	}
	if task.Type == "update::all::subscription::sync-outbound-refs" {
		batch.application.Reason = "profileSync"
		return batch
	}
	if !apply {
		batch.application.Reason = "saveOnly"
		return batch
	}
	batch.before = w.generationSnapshot()
	return batch
}

func (w *scheduledTaskWorkerSupervisor) generateSnapshot(input *generationSnapshot) (generatedDocument, error) {
	var doc generatedDocument
	result, err := w.call("configuration.generate", input, 30*time.Second)
	if err != nil || json.Unmarshal(result, &doc) != nil || !json.Valid([]byte(doc.Text)) || !json.Valid(doc.Catalog) {
		return doc, errors.New("WebUI generation required")
	}
	return doc, nil
}
func equivalentConfig(a, b []byte) bool {
	first, e1 := parseDocument(a)
	second, e2 := parseDocument(b)
	return e1 == nil && e2 == nil && reflect.DeepEqual(first, second)
}

func (w *scheduledTaskWorkerSupervisor) finishSubscriptionBatch(batch *subscriptionBatch, result []scheduledTaskWorkerResultItem, op *operationEntry) *subscriptionApplication {
	if batch == nil {
		return nil
	}
	status := &batch.application
	changed := false
	for _, item := range result {
		if item.Skipped {
			continue
		}
		if !item.OK {
			status.Reason = "partial"
			return status
		}
		// A missing summary is inconclusive (e.g. profile synchronization).
		if item.Changes == nil || *item.Changes != (subscriptionCounts{}) {
			changed = true
		}
	}
	if !changed && status.Reason != "profileSync" {
		status.State, status.Reason = "unchanged", ""
		return status
	}
	if status.Reason != "" {
		return status
	}
	before, after := batch.before, batch.after
	if before == nil || after == nil {
		status.Reason = "manual"
		return status
	}
	prev, next := before.state, after.state
	if prev.PID != next.PID || prev.Started != next.Started || prev.Active != next.Active || prev.Runtime != next.Runtime || before.Profile["id"] != after.Profile["id"] {
		status.Reason = "stale"
		return status
	}
	original, err := w.generateSnapshot(before)
	if err != nil {
		status.Reason = "manual"
		return status
	}
	active, err := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	installedCatalog, _ := os.ReadFile(resolvePath(nodeIdentityPath))
	if err != nil || !equivalentGenerated(active, []byte(original.Text), installedCatalog) {
		status.Reason = "pendingEdits"
		return status
	}
	updated, err := w.generateSnapshot(after)
	if err != nil {
		status.Reason = "manual"
		return status
	}
	// A byte-identical config can map a recycled tag to a different
	// identity. The core transaction verifies selection before its fast path.
	oldVersions := map[string]string{}
	for _, sub := range before.Subscriptions {
		if sub.LastDiff != nil {
			oldVersions[sub.ID] = sub.LastDiff.Version
		}
	}
	tests := map[[2]string]bool{}
	relevant := false
	for _, sub := range after.Subscriptions {
		if !slices.Contains(updated.Dependencies, sub.ID) && !slices.Contains(original.Dependencies, sub.ID) {
			continue
		}
		if sub.LastDiff == nil || sub.LastDiff.Version == oldVersions[sub.ID] ||
			(oldVersions[sub.ID] == "" && *sub.LastDiff.counts() == (subscriptionCounts{})) {
			continue
		}
		policy := batch.policies[sub.ID]
		if policy != "apply" && policy != "apply-test" {
			status.Reason = "mixed"
			return status
		}
		relevant = true
		if policy == "apply-test" {
			for _, id := range slices.Concat(sub.LastDiff.Added, sub.LastDiff.Changed) {
				tests[[2]string{sub.ID, id}] = true
			}
		}
	}
	if !relevant {
		status.State, status.Reason = "unchanged", ""
		return status
	}
	application, err := func() (coreApplyResult, error) {
		a := w.app
		if !a.lifecycle.TryLock() {
			return coreApplyResult{}, errors.New("busy")
		}
		defer a.lifecycle.Unlock()
		dataMutationMu.Lock()
		defer dataMutationMu.Unlock()
		if currentConfig().Kernel.Profile != after.Profile["id"] {
			return coreApplyResult{}, errors.New("profile changed")
		}
		req := coreApplyRequest{Expected: next, Operation: status.Batch, Profile: currentConfig().Kernel.Profile, Catalog: updated.Catalog, original: &original, Subscription: true, Automatic: true, StartSelection: batch.startSelection}
		return a.applyLocked(req, []byte(updated.Text))
	}()
	if err != nil {
		if application.State == "recoveryFailed" {
			status.State, status.Reason, status.Selection = application.State, application.Reason, application.Selection
			if status.Reason != "" {
				return status
			}
		}
		status.Reason = "applyFailed"
		return status
	}
	status.State, status.Reason, status.Selection = application.State, application.Reason, application.Selection
	if status.State == "applied" && len(tests) > 0 {
		if op != nil {
			w.app.operations().progress(op, "checking", nil, len(result), len(result))
		}
		w.app.checkUpdatedNodes(application.PID, updated, tests, status)
	}
	return status
}
