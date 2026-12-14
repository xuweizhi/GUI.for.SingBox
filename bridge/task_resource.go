package bridge

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Resource downloads run outside the global writer lock. Keep the metadata
// and its inputs together so an old download can never replace a newer edit.
type taskResource struct {
	metadata  string
	entries   []resourceOwner
	index     int
	settings  backendNetworkSettings
	revisions map[string]string
}

func snapshotTaskResource(metadata, id string, rows any) (*taskResource, error) {
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()

	raw, err := os.ReadFile(resolvePath(metadata))
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(raw, rows); err != nil {
		return nil, err
	}
	plan := &taskResource{
		metadata: metadata, index: -1,
		revisions: map[string]string{resolvePath(metadata): digestBytes(raw)},
	}
	if err := yaml.Unmarshal(raw, &plan.entries); err != nil {
		return nil, err
	}
	for index, entry := range plan.entries {
		if entry.ID != id {
			continue
		}
		if plan.index >= 0 || id == "" || entry.Path == "" || entry.Disabled {
			return nil, errors.New("resource disabled, repeated or missing a path or ID")
		}
		plan.index = index
	}
	if plan.index < 0 {
		return nil, fmt.Errorf("resource %s not found", id)
	}
	plan.settings, err = loadBackendNetworkSettings()
	if err != nil {
		return nil, err
	}
	entry := plan.entries[plan.index]
	inputs := []string{entry.Path}
	if metadata == rulesetsFilePath && entry.Type == "File" {
		inputs = append(inputs, entry.URL)
	}
	if metadata == pluginsFilePath && strings.HasPrefix(id, "plugin-") {
		inputs = append(inputs, pluginHubFilePath)
	}
	for _, path := range inputs {
		path = resolvePath(path)
		if _, ok := plan.revisions[path]; ok {
			continue
		}
		plan.revisions[path], err = fileRevision(path)
		if err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func (plan *taskResource) commit(writeSource bool, publish func() error) error {
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	if _, err := os.Stat(resolvePath(upgradeJournal)); !os.IsNotExist(err) {
		return errors.New("pending upgrade")
	}
	settings, err := loadBackendNetworkSettings()
	if err != nil || settings != plan.settings {
		return errors.New("request settings changed during update")
	}
	for path, revision := range plan.revisions {
		if err := checkFileRevision(path, revision); err != nil {
			return err
		}
	}
	if writeSource {
		entry := plan.entries[plan.index]
		if err := checkResourceTargets(plan.metadata, entry.Path); err != nil {
			return err
		}
		id, err := sourceOwner(plan.entries, entry.Path)
		if err != nil {
			return err
		}
		if id != entry.ID {
			return errors.New("resource file owner changed")
		}
	}
	return publish()
}
