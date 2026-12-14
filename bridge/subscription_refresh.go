package bridge

import (
	"errors"
	"fmt"
	"os"
)

func uniqueSubscriptionTags(nodes []map[string]any) bool {
	seen := make(map[string]bool, len(nodes))
	for _, node := range nodes {
		tag, _ := node["tag"].(string)
		if seen[tag] {
			return false
		}
		seen[tag] = true
	}
	return true
}

type subscriptionRefresh struct {
	records   []subscriptionConfig
	settings  backendNetworkSettings
	revisions map[string]string
}

func snapshotSubscriptionRefresh(task scheduledTaskConfig) (*subscriptionRefresh, error) {
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	subs, err := loadSubscriptions()
	if err != nil {
		return nil, err
	}
	settings, err := loadBackendNetworkSettings()
	if err != nil {
		return nil, err
	}
	paths := []string{subscribesFilePath, pluginsFilePath}
	plugins, err := loadActiveSubscribePlugins()
	if err != nil {
		return nil, err
	}
	if len(plugins) > 0 {
		paths = append(paths, "data/user.yaml")
		for _, plugin := range plugins {
			paths = append(paths, plugin.Path)
		}
	}
	for _, sub := range collectTargetSubscriptions(task, subs) {
		if sub.Disabled {
			continue
		}
		paths = append(paths, sub.Path)
		if sub.Type == "File" {
			paths = append(paths, sub.URL)
			if sub.URL == sub.Path {
				paths = append(paths, processedSubscriptionPath(sub.ID, sub.URL))
			}
		}
	}
	revisions := make(map[string]string, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		path = resolvePath(path)
		if _, ok := revisions[path]; ok {
			continue
		}
		revisions[path], err = fileRevision(path)
		if err != nil {
			return nil, err
		}
	}
	return &subscriptionRefresh{subs, settings, revisions}, nil
}

// The worker serializes script execution, but does not hold dataMutationMu
// across requests, conversion or subscription hooks. Recheck all inputs under
// the write lock before publishing a result. Never retry a user hook implicitly.
func (w *scheduledTaskWorkerSupervisor) refreshSubscriptions(task scheduledTaskConfig, override *backendNetworkSettings) ([]scheduledTaskWorkerResultItem, *subscriptionBatch, error) {
	plan, err := snapshotSubscriptionRefresh(task)
	if err != nil {
		return nil, nil, err
	}
	settings := plan.settings
	if override != nil {
		settings = *override
	}
	ids := task.Subscriptions
	byID := make(map[string]*subscriptionConfig, len(plan.records))
	for i := range plan.records {
		s := &plan.records[i]
		if _, ok := byID[s.ID]; ok || s.ID == "" {
			return nil, nil, errors.New("missing or duplicate subscription ID")
		}
		byID[s.ID] = s
	}
	if task.Type != "update::subscription" {
		ids = nil
		for _, s := range plan.records {
			if !s.Disabled {
				ids = append(ids, s.ID)
			}
		}
	}
	items := make([]scheduledTaskWorkerResultItem, 0, len(ids))
	updates := make([]preparedSubscriptionUpdate, 0, len(ids))
	for _, id := range ids {
		s := byID[id]
		delete(byID, id)
		if s == nil || s.Disabled || s.Path == "" {
			items = append(items, scheduledTaskWorkerResultItem{Result: "Subscription missing, repeated, disabled or has no cache path"})
			continue
		}
		update, err := w.prepareSubscriptionUpdate(*s, settings)
		if err != nil {
			items = append(items, scheduledTaskWorkerResultItem{Result: fmt.Sprintf("Failed to update subscription [%s]. Reason: %v", s.Name, err)})
			continue
		}
		*s = update.Subscription
		updates = append(updates, update)
		items = append(items, scheduledTaskWorkerResultItem{
			OK: true, Result: fmt.Sprintf("Subscription [%s] updated successfully.", s.Name),
			Changes: s.LastDiff.counts(),
		})
	}

	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	if _, err := os.Stat(resolvePath(upgradeJournal)); !os.IsNotExist(err) {
		return nil, nil, errors.New("pending upgrade")
	}
	current, err := loadBackendNetworkSettings()
	if err != nil || current != plan.settings {
		return nil, nil, errors.New("subscription request settings changed during update")
	}
	for path, rev := range plan.revisions {
		if err := checkFileRevision(path, rev); err != nil {
			return nil, nil, err
		}
	}
	// Capture both sides of the optional automatic apply in the same critical
	// section. An unrelated change made during a download is never ours to apply.
	batch := w.beginSubscriptionBatch(task)
	if len(updates) > 0 {
		if err := saveSubscriptionUpdates(plan.records, updates); err != nil {
			return nil, batch, err
		}
	}
	if task.Type == "update::all::subscription::sync-outbound-refs" {
		added, removed, err := syncSubscriptionOutboundRefs()
		item := scheduledTaskWorkerResultItem{OK: err == nil}
		if err != nil {
			item.Result = err.Error()
		} else {
			item.Result = fmt.Sprintf("Subscription outbound refs synced. Added: %d; Removed: %d.", added, removed)
		}
		items = append(items, item)
	}
	if batch != nil && batch.before != nil {
		batch.after = w.generationSnapshot()
	}
	return items, batch, nil
}
