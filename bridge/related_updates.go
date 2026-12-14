package bridge

import (
	"errors"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

const nodeGroupsMetadata = "data/node-groups.yaml"

const subscriptionStage = "data/.subscription-stage"

// No browser upload from a previous process can still be in flight at startup.
func cleanupSubscriptionStage() {
	dir := resolvePath(subscriptionStage)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if shaPattern.MatchString(entry.Name()) && entry.Type().IsRegular() {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

type cacheAccess struct {
	read, write map[string]bool
}

// Inspection can depend on read-only caches. Editing can additionally
// depend on file sources and newly materialized processed caches.
func subscriptionCacheAccess(next []byte, expected map[string]string) (cacheAccess, error) {
	access := cacheAccess{map[string]bool{}, map[string]bool{}}
	old, err := loadSubscriptions()
	if err != nil {
		return access, err
	}
	byID := map[string]subscriptionConfig{}
	owners := map[string]int{}
	for _, s := range old {
		byID[s.ID] = s
		access.read[s.Path] = true
		owners[resourcePathKey(s.Path)]++
		if s.Type == "File" && next != nil {
			access.read[s.URL] = true
			if resolvePath(s.URL) != resolvePath(s.Path) {
				owners[resourcePathKey(s.URL)]++
			}
		}
	}
	if next == nil {
		return access, nil
	}
	var updated []struct {
		ID   string `yaml:"id"`
		Path string `yaml:"path"`
	}
	if err := yaml.Unmarshal(next, &updated); err != nil {
		return access, err
	}
	for _, s := range updated {
		if expected[s.Path] == "" {
			continue
		}
		dest := resolvePath(s.Path)
		prev, exists := byID[s.ID]
		key := resourcePathKey(dest)
		same := exists && prev.Path == s.Path && owners[key] == 1
		processed := exists && prev.Type == "File" && prev.URL == prev.Path && s.Path == processedSubscriptionPath(prev.ID, prev.URL)
		created := !exists && expected[s.Path] == "missing"
		if same || ((processed || created) && owners[key] == 0 && validBatchDestination(dest)) {
			access.read[s.Path] = true
			access.write[s.Path] = true
		}
	}
	return access, nil
}

// WriteFile holds dataMutationMu from the first revision check through the
// last write (including rollback). Clients never have to restore a cache.
func prepareRelatedUpdates(root string, data []byte, opts IOOptions) ([]fileUpdate, error) {
	if len(opts.Related) == 0 && len(opts.ExpectedRevisions) == 0 {
		return nil, nil
	}
	profile, subs := root == resolvePath(profilesFilePath), root == resolvePath(subscribesFilePath)
	invalid := errors.New("invalid related configuration update")
	if len(opts.Related) > 0 && ((!profile && !subs) || opts.ExpectedSHA256 == "" || opts.Mode != Text || opts.Range != "") {
		return nil, invalid
	}
	expected := opts.ExpectedRevisions
	// A deletion with no visible references still depends on the version
	// of profiles the editor inspected. It must not rewrite that file.
	checkProfiles := subs || root == resolvePath(nodeGroupsMetadata) || root == resolvePath(rulesetsFilePath)
	metadata := func(p string) bool {
		return p == subscribesFilePath || p == nodeGroupsMetadata || (profile && p == rulesetsFilePath) ||
			(checkProfiles && p == profilesFilePath)
	}
	var next []byte
	if subs {
		next = data
	}
	for _, f := range opts.Related {
		if profile && f.Path == subscribesFilePath && expected[f.Path] != "" {
			next = []byte(f.Content)
		}
	}
	var caches cacheAccess
	hasCaches := false
	for path := range expected {
		if !metadata(path) {
			hasCaches = true
			break
		}
	}
	if hasCaches {
		if next == nil && !(root == resolvePath(nodeGroupsMetadata) && expected[subscribesFilePath] != "") {
			return nil, invalid
		}
		var err error
		caches, err = subscriptionCacheAccess(next, expected)
		if err != nil {
			return nil, err
		}
	}
	for path, revision := range expected {
		if path == "" || revision == "" || (!metadata(path) && !caches.read[path]) {
			return nil, invalid
		}
		if err := checkFileRevision(resolvePath(path), revision); err != nil {
			return nil, err
		}
	}
	var targets []string
	files := make([]fileUpdate, 0, len(opts.Related))
	seen := map[string]bool{root: true}
	for _, f := range opts.Related {
		dest := resolvePath(f.Path)
		if seen[dest] {
			return nil, invalid
		}
		seen[dest] = true
		if metadata(f.Path) {
			if (!profile && (f.Path != nodeGroupsMetadata || expected[f.Path] == "")) ||
				(f.Path == rulesetsFilePath && expected[f.Path] == "") {
				return nil, invalid
			}
		} else {
			if !caches.write[f.Path] || expected[f.Path] == "" {
				return nil, invalid
			}
			targets = append(targets, dest)
		}
		content := []byte(f.Content)
		if f.Stage != "" {
			// Large refreshes stage individual payloads below the per-RPC limit.
			if !shaPattern.MatchString(f.Stage) || !shaPattern.MatchString(f.Digest) || f.Content != "" || metadata(f.Path) {
				return nil, invalid
			}
			dir := resolvePath(subscriptionStage)
			if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
				return nil, invalid
			}
			path := filepath.Join(dir, f.Stage)
			stat, err := os.Lstat(path)
			if err != nil || !stat.Mode().IsRegular() || stat.Size() > webUIMaxRPCBody {
				return nil, invalid
			}
			content, err = os.ReadFile(path)
			if err != nil || digestBytes(content) != f.Digest {
				return nil, errors.New("staged subscription cache changed")
			}
		}
		files = append(files, fileUpdate{dest, content})
	}
	if err := checkResourceTargets(subscribesFilePath, targets...); err != nil {
		return nil, err
	}
	return files, nil
}
