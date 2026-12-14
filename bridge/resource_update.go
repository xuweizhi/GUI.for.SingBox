package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type resourceOwner struct {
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
	for _, config := range []string{rulesetsFilePath, pluginsFilePath, profilesFilePath, subscribesFilePath, nodeGroupsMetadata, scheduledTasksFilePath, pluginHubFilePath, "data/user.yaml", headlessCoreConfigFilePath, headlessCorePidFilePath, nodeIdentityPath} {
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

// WriteFile already holds dataMutationMu and has checked the source revision.
// Publish the metadata and source under that lock, including any rollback.
// Keeping the metadata as the small rollback image also allows large binary
// sources to be streamed from a verified stage without loading them into RAM.
func commitResourceSource(path string, data []byte, opts IOOptions) error {
	meta := opts.Related[0]
	revision := opts.ExpectedRevisions[meta.Path]
	invalid := errors.New("invalid resource update")
	if opts.Mode != Text || opts.Range != "" || opts.ExpectedSHA256 == "" ||
		len(opts.ExpectedRevisions) != 1 || revision == "" || meta.Stage != "" || meta.Digest != "" {
		return invalid
	}
	if err := checkResourceTargets(meta.Path, path); err != nil {
		return err
	}
	metadataPath := resolvePath(meta.Path)
	if err := checkFileRevision(metadataPath, revision); err != nil {
		return err
	}
	var old, next []resourceOwner
	if revision != "missing" {
		raw, err := os.ReadFile(metadataPath)
		if err != nil {
			return err
		}
		if err := yaml.Unmarshal(raw, &old); err != nil {
			return err
		}
	}
	content := []byte(meta.Content)
	if err := yaml.Unmarshal(content, &next); err != nil {
		return err
	}
	prevID, err := sourceOwner(old, path)
	if err != nil {
		return err
	}
	nextID, err := sourceOwner(next, path)
	if err != nil {
		return err
	}
	if nextID == "" || (prevID != "" && prevID != nextID) {
		return invalid
	}
	if prevID == "" && opts.ExpectedSHA256 != "missing" {
		dir := resolvePath(strings.TrimSuffix(meta.Path, ".yaml"))
		if filepath.ToSlash(filepath.Dir(path)) != dir {
			return invalid
		}
	}

	write := func() error { return atomicWriteFile(path, data, 0600) }
	if opts.SourceStage != "" || opts.SourceDigest != "" {
		if meta.Path != rulesetsFilePath || !shaPattern.MatchString(opts.SourceStage) ||
			!shaPattern.MatchString(opts.SourceDigest) || len(data) != 0 {
			return invalid
		}
		stage := path + ".update-" + opts.SourceStage
		stat, err := os.Lstat(stage)
		if err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
			return invalid
		}
		if err := checkFileRevision(stage, opts.SourceDigest); err != nil {
			return err
		}
		file, err := os.Open(stage)
		if err != nil {
			return err
		}
		defer file.Close()
		write = func() error { return atomicWriteFrom(path, file, 0600) }
	}
	return commitFileUpdates([]fileUpdate{{metadataPath, content}}, write)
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
