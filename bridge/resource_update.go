package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type resourceOwner struct {
	Format   string `yaml:"format"`
	ID       string `yaml:"id"`
	Disabled bool   `yaml:"disabled"`
	Type     string `yaml:"type"`
	Path     string `yaml:"path"`
	URL      string `yaml:"url"`
}

// Only replace the single source named by this resource. A shared path may be
// registered for reading, but updating it would change another entry's input.
func sourceOwner(entries []resourceOwner, path string) (string, error) {
	var owner string
	path = resourcePathKey(path)
	for _, entry := range entries {
		if entry.Type == "File" && entry.URL != "" && resourcePathKey(entry.URL) == path && resourcePathKey(entry.Path) != path {
			return "", errors.New("file is in use as a local source")
		}
		if entry.Path == "" || resourcePathKey(entry.Path) != path {
			continue
		}
		if owner != "" || entry.ID == "" {
			return "", errors.New("ambiguous resource file owner")
		}
		owner = entry.ID
	}
	return owner, nil
}

// A managed cache must not shadow application metadata or the source of a
// different resource type. The matching metadata list is checked separately.
func checkResourceTargets(metadata string, paths ...string) error {
	if len(paths) == 0 {
		return nil
	}
	targets := make(map[string]bool, len(paths))
	for _, path := range paths {
		key := resourcePathKey(path)
		if targets[key] {
			return errors.New("duplicate resource destination")
		}
		targets[key] = true
	}
	for _, config := range []string{workflowFilePath, rulesetsFilePath, pluginsFilePath, profilesFilePath, subscribesFilePath, nodeGroupsMetadata, scheduledTasksFilePath, pluginHubFilePath, "data/user.yaml", headlessCoreConfigFilePath, headlessCorePidFilePath, nodeIdentityPath} {
		if targets[resourcePathKey(config)] {
			return errors.New("resource path conflicts with application metadata")
		}
	}
	for _, other := range []string{rulesetsFilePath, subscribesFilePath, pluginsFilePath} {
		if metadata == other {
			continue
		}
		raw, err := os.ReadFile(resolvePath(other))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		var entries []resourceOwner
		if err := yaml.Unmarshal(raw, &entries); err != nil {
			return err
		}
		for _, entry := range entries {
			if (entry.Path != "" && targets[resourcePathKey(entry.Path)]) ||
				(entry.Type == "File" && entry.URL != "" && targets[resourcePathKey(entry.URL)]) {
				return errors.New("file already in use by another resource")
			}
		}
	}
	return nil
}

func checkedResourceOwner(path string, opts IOOptions) (resourceOwner, error) {
	meta := opts.Related[0]
	revision := opts.ExpectedRevisions[meta.Path]
	invalid := errors.New("invalid resource update")
	if opts.Mode != Text || opts.Range != "" || opts.ExpectedSHA256 == "" ||
		len(opts.ExpectedRevisions) != 1 || revision == "" || meta.Stage != "" || meta.Digest != "" {
		return resourceOwner{}, invalid
	}
	if err := checkResourceTargets(meta.Path, path); err != nil {
		return resourceOwner{}, err
	}
	metadataPath := resolvePath(meta.Path)
	if err := checkFileRevision(metadataPath, revision); err != nil {
		return resourceOwner{}, err
	}
	var old, next []resourceOwner
	if revision != "missing" {
		raw, err := os.ReadFile(metadataPath)
		if err != nil {
			return resourceOwner{}, err
		}
		if err := yaml.Unmarshal(raw, &old); err != nil {
			return resourceOwner{}, err
		}
	}
	content := []byte(meta.Content)
	if err := yaml.Unmarshal(content, &next); err != nil {
		return resourceOwner{}, err
	}
	prevID, err := sourceOwner(old, path)
	if err != nil {
		return resourceOwner{}, err
	}
	nextID, err := sourceOwner(next, path)
	if err != nil {
		return resourceOwner{}, err
	}
	if nextID == "" || (prevID != "" && prevID != nextID) {
		return resourceOwner{}, invalid
	}
	if prevID == "" && opts.ExpectedSHA256 != "missing" {
		dir := resolvePath(strings.TrimSuffix(meta.Path, ".yaml"))
		if filepath.ToSlash(filepath.Dir(path)) != dir {
			return resourceOwner{}, invalid
		}
	}

	var owner resourceOwner
	for _, e := range next {
		if e.ID == nextID {
			if owner.ID != "" {
				return resourceOwner{}, invalid
			}
			owner = e
		}
	}
	if meta.Path == rulesetsFilePath {
		for _, e := range old {
			if e.ID == prevID && (e.Format == "binary" || owner.Format == "binary") && e != owner {
				return resourceOwner{}, invalid
			}
		}
		if owner.Format == "binary" && prevID == "" {
			return resourceOwner{}, invalid
		}
	}
	return owner, nil
}

func stageSRSRequest(path string, opts IOOptions) (*srsCandidate, error) {
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	if len(opts.Related) != 1 || opts.Related[0].Path != rulesetsFilePath || !shaPattern.MatchString(opts.SourceDigest) {
		return nil, errSRSInvalid
	}
	if err := checkFileRevision(path, opts.ExpectedSHA256); err != nil {
		return nil, err
	}
	entry, err := checkedResourceOwner(path, opts)
	if err != nil {
		return nil, err
	}
	stage := ""
	if opts.SourceStage != "" {
		if !shaPattern.MatchString(opts.SourceStage) {
			return nil, errSRSInvalid
		}
		stage = path + ".update-" + opts.SourceStage
		// Older clients can send a redundant copy for equivalent paths. A
		// same-file update may only verify the original, never replace it.
		if entry.Type == "File" && entry.URL != "" && resourcePathKey(entry.URL) == resourcePathKey(path) {
			if _, err := regularSRSFile(stage); err != nil || opts.ExpectedSHA256 != opts.SourceDigest || checkFileRevision(stage, opts.SourceDigest) != nil {
				return nil, errSRSChanged
			}
			stage = ""
		}
	} else if opts.ExpectedSHA256 != opts.SourceDigest {
		return nil, errSRSChanged
	}
	return prepareSRS(entry, path, stage, opts.SourceDigest)
}

// WriteFile holds dataMutationMu. Publish the metadata and source under
// that lock, including any rollback. Keep only the metadata in memory.
func commitResourceSource(path string, data []byte, opts IOOptions, verified *srsCandidate) error {
	entry, err := checkedResourceOwner(path, opts)
	if err != nil {
		return err
	}
	meta := opts.Related[0]
	write := func() error { return atomicWriteFile(path, data, 0600) }
	if meta.Path == rulesetsFilePath && entry.Format == "binary" {
		if verified == nil || verified.dest != path || verified.digest != opts.SourceDigest || len(data) != 0 {
			return errSRSInvalid
		}
		if err := verified.recheck(); err != nil {
			return err
		}
		write = verified.publish
	} else if verified != nil || opts.SourceStage != "" || opts.SourceDigest != "" {
		return errSRSInvalid
	}
	metadata := fileUpdate{resolvePath(meta.Path), []byte(meta.Content)}
	if verified != nil {
		return commitRuleSetFile(metadata, write)
	}
	return commitFileUpdates([]fileUpdate{metadata}, write)
}

// Cache eviction is best effort and follows a successful metadata commit.
// Recheck every resource list under the writers' lock, including aliases of
// local sources. Only individual regular files in managed directories qualify.
func releaseResourceCache(path, digest, localSource string) error {
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	dest := resolvePath(path)
	dir := filepath.ToSlash(filepath.Dir(dest))
	switch dir {
	case resolvePath("data/plugins"):
		if !shaPattern.MatchString(digest) {
			return nil
		}
	case resolvePath("data/rulesets"), resolvePath("data/subscribes"):
	default:
		return nil
	}
	info, err := os.Lstat(dest)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	if parent, err := os.Lstat(dir); err != nil || !parent.IsDir() {
		return nil
	}
	key := resourcePathKey(dest)
	// A removed file resource is absent from the lists below. Its own
	// original can still refer to this path through a symlink.
	if localSource != "" && strings.EqualFold(resourcePathKey(localSource), key) {
		return nil
	}
	for _, metadata := range []string{rulesetsFilePath, subscribesFilePath, pluginsFilePath} {
		raw, err := os.ReadFile(resolvePath(metadata))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		var items []resourceOwner
		if err := yaml.Unmarshal(raw, &items); err != nil {
			return err
		}
		for _, item := range items {
			if strings.EqualFold(resourcePathKey(item.Path), key) ||
				(item.Type == "File" && strings.EqualFold(resourcePathKey(item.URL), key)) {
				return nil
			}
		}
	}
	if err := checkFileRevision(dest, digest); err != nil {
		return err
	}
	return os.Remove(dest)
}
