package bridge

import (
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// The browser runs subscription hooks. It can submit the processed nodes and
// provider metadata, but cannot choose destinations or edit source settings.
type subscriptionBatchItem struct {
	ID       string         `json:"id"`
	Previous string         `json:"previous"`
	Source   string         `json:"source"`
	Target   string         `json:"target"`
	Cache    *string        `json:"cache"`
	Fields   map[string]any `json:"fields"`
}
type subscriptionBatchRequest struct {
	WorkflowToken string                  `json:"workflowToken,omitempty"`
	BatchID       string                  `json:"batchId"`
	Revision      string                  `json:"revision"`
	Items         []subscriptionBatchItem `json:"items"`
}
type subscriptionBatchResult struct {
	OK       bool                         `json:"ok"`
	Code     string                       `json:"code,omitempty"`
	Revision string                       `json:"revision,omitempty"`
	Diffs    map[string]*subscriptionDiff `json:"diffs,omitempty"`
}

func validBatchDestination(path string) bool {
	base := resolvePath("data")
	rel, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 2 || (parts[0] != "subscribes" && parts[0] != "local") {
		return false
	}
	for i, part := range parts {
		base = filepath.Join(base, part)
		info, err := os.Lstat(base)
		if os.IsNotExist(err) {
			return true
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if i == len(parts)-1 {
			return info.Mode().IsRegular()
		}
		if !info.IsDir() {
			return false
		}
	}
	return false
}

func applyBatchFields(item subscriptionBatchItem, raw map[string]any, nodes []map[string]any) (subscriptionConfig, bool) {
	var next subscriptionConfig
	if !uniqueSubscriptionTags(nodes) || item.Fields["proxies"] == nil || item.Fields["updateTime"] == nil {
		return next, false
	}
	for key, value := range item.Fields {
		switch key {
		case "proxies", "updateTime", "importedDns", "upload", "download", "total", "expire", "usageFields", "usageUpdatedAt", "usageSnapshotFields", "announcement", "announcementAt":
			if value == nil {
				if key != "importedDns" {
					return next, false
				}
				delete(raw, key)
			} else {
				raw[key] = value
			}
		default:
			return next, false
		}
	}
	payload, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(payload, &next) != nil || next.UpdateTime <= 0 || next.Proxies == nil || len(nodes) != len(next.Proxies) {
		return next, false
	}
	ids := map[string]bool{}
	for i, node := range nodes {
		proxy := next.Proxies[i]
		kind, _ := node["_gui_kind"].(string)
		if validateSubscriptionEntry(node, i) != nil || strings.TrimSpace(proxy.ID) == "" || ids[proxy.ID] || proxy.Type != node["type"] || proxy.Tag != node["tag"] || proxy.Kind != kind {
			return next, false
		}
		ids[proxy.ID] = true
	}
	return next, true
}

func commitSubscriptionBatch(req subscriptionBatchRequest) subscriptionBatchResult {
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	return commitSubscriptionBatchLocked(req, nil)
}
func commitSubscriptionBatchLocked(req subscriptionBatchRequest, canCommit func() bool) subscriptionBatchResult {
	failure := func(code string) subscriptionBatchResult { return subscriptionBatchResult{Code: code} }
	if len(req.Items) == 0 || req.Revision == "" || req.BatchID == "" || len(req.BatchID) > 128 {
		return failure("invalid")
	}
	metadata := resolvePath(subscribesFilePath)
	content, err := os.ReadFile(metadata)
	if err != nil || digestBytes(content) != req.Revision {
		return failure("conflict")
	}
	var records []map[string]any
	var originals []subscriptionConfig
	if yaml.Unmarshal(content, &records) != nil || yaml.Unmarshal(content, &originals) != nil || len(records) != len(originals) {
		return failure("invalid")
	}
	indexes := map[string]int{}
	paths := map[string]int{}
	for i, s := range originals {
		if _, found := indexes[s.ID]; found || s.ID == "" {
			return failure("invalid")
		}
		indexes[s.ID] = i
		paths[resourcePathKey(s.Path)]++
		if s.Type == "File" {
			paths[resourcePathKey(s.URL)]++
		}
	}
	var files []fileUpdate
	diffs := make(map[string]*subscriptionDiff, len(req.Items))
	for _, item := range req.Items {
		i, found := indexes[item.ID]
		if !found || diffs[item.ID] != nil {
			return failure("invalid")
		}
		original := originals[i]
		if original.Disabled || (original.Type != "Http" && original.Type != "File") || original.Path == "" {
			return failure("invalid")
		}
		previous := resolvePath(original.Path)
		if item.Previous == "" || checkFileRevision(previous, item.Previous) != nil {
			return failure("conflict")
		}
		if original.Type == "File" && (item.Source == "" || item.Source == "missing" || checkFileRevision(resolvePath(original.URL), item.Source) != nil) {
			return failure("conflict")
		}
		var nodes []map[string]any
		sourceIsCache := original.Type == "File" && original.URL == original.Path
		if item.Cache == nil {
			if !sourceIsCache {
				return failure("invalid")
			}
			source, err := os.ReadFile(previous)
			if err != nil || json.Unmarshal(source, &nodes) != nil {
				return failure("invalid")
			}
		} else {
			dest := previous
			if sourceIsCache {
				processed := processedSubscriptionPath(original.ID, original.URL)
				dest = resolvePath(processed)
				if paths[resourcePathKey(dest)] != 0 {
					return failure("shared")
				}
				records[i]["path"] = processed
			} else if paths[resourcePathKey(dest)] != 1 {
				return failure("shared")
			}
			if !validBatchDestination(dest) {
				return failure("unsupported")
			}
			if item.Target == "" || checkFileRevision(dest, item.Target) != nil {
				return failure("conflict")
			}
			if json.Unmarshal([]byte(*item.Cache), &nodes) != nil {
				return failure("invalid")
			}
			paths[resourcePathKey(dest)]++
			files = append(files, fileUpdate{path: dest, content: []byte(*item.Cache)})
		}
		next, ok := applyBatchFields(item, records[i], nodes)
		if !ok || nodes == nil {
			return failure("invalid")
		}
		diff := diffSubscription(original, cachedSubscriptionNodes(original.Path), next, nodes)
		records[i]["lastDiff"] = diff
		diffs[item.ID] = diff
	}
	targets := make([]string, 0, len(files))
	for _, file := range files {
		targets = append(targets, file.path)
	}
	if err := checkResourceTargets(subscribesFilePath, targets...); err != nil {
		return failure("shared")
	}
	updated, err := yaml.Marshal(records)
	if err != nil {
		return failure("invalid")
	}
	// The writer lock and preparation can both take time. Cancellation wins
	// until the first write, then the entire commit or rollback must finish.
	if canCommit != nil && !canCommit() {
		return failure("conflict")
	}
	if err = commitFileUpdates(files, func() error { return atomicWriteFile(metadata, updated, 0600) }); err != nil {
		var joined interface{ Unwrap() []error }
		if errors.As(err, &joined) && len(joined.Unwrap()) > 1 {
			return failure("rollback")
		}
		return failure("save")
	}
	return subscriptionBatchResult{OK: true, Revision: digestBytes(updated), Diffs: diffs}
}

type batchProbeRequest struct {
	PID      int               `json:"pid"`
	Profile  string            `json:"profile"`
	Versions map[string]string `json:"versions"`
}

type batchProbeResult struct {
	Names       []string `json:"names"`
	Skipped     int      `json:"skipped"`
	Unavailable int      `json:"unavailable"`
}

// Reconstruct targets from saved diffs and the active identity catalog. A group
// can materialize the same subscription node under more than one runtime name.
func batchProbeNames(req batchProbeRequest, doc generatedDocument, subs []subscriptionConfig) (batchProbeResult, error) {
	var catalog struct {
		ConfigDigest         string
		ProfileID            string
		SubscriptionVersions map[string]string
	}
	var result batchProbeResult
	if json.Unmarshal(doc.Catalog, &catalog) != nil || req.Profile == "" || catalog.ProfileID != req.Profile || catalog.ConfigDigest != fmt.Sprintf("%x", md5.Sum([]byte(doc.Text))) {
		return result, errors.New("active catalog unavailable")
	}
	result.Unavailable = len(req.Versions)
	targets := map[[2]string]bool{}
	for _, sub := range subs {
		version := req.Versions[sub.ID]
		if sub.Disabled || version == "" || sub.LastDiff == nil || sub.LastDiff.Version != version || catalog.SubscriptionVersions[sub.ID] != version || len(sub.LastDiff.Added)+len(sub.LastDiff.Changed) == 0 {
			continue
		}
		result.Unavailable--
		for _, ids := range [][]string{sub.LastDiff.Added, sub.LastDiff.Changed} {
			for _, id := range ids {
				targets[[2]string{sub.ID, id}] = true
			}
		}
	}
	result.Names, result.Skipped = changedRuntimeNames(doc, targets)
	if result.Names == nil {
		result.Names = []string{}
	}
	return result, nil
}

func (a *App) subscriptionProbeTargets(req batchProbeRequest) (batchProbeResult, error) {
	unavailable := errors.New("managed core is not ready")
	if req.PID <= 1 || len(req.Versions) == 0 {
		return batchProbeResult{}, unavailable
	}
	dataMutationMu.Lock()
	snap, err := a.applySnapshot()
	raw, readErr := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	catalog, catalogErr := os.ReadFile(resolvePath(nodeIdentityPath))
	subs, subErr := loadSubscriptions()
	dataMutationMu.Unlock()
	if err != nil || snap.PID != req.PID || readErr != nil || catalogErr != nil || subErr != nil || digestBytes(raw) != snap.Active || !controllerReady(snap.PID, raw) {
		return batchProbeResult{}, unavailable
	}
	return batchProbeNames(req, generatedDocument{Text: string(raw), Catalog: catalog}, subs)
}
