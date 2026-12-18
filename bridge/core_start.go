package bridge

import (
	"encoding/json"
	"errors"
	"os"
)

type coreStartCandidate struct {
	Operation string            `json:"operation"`
	Catalog   json.RawMessage   `json:"catalog"`
	Revisions map[string]string `json:"revisions"`
}

// A snapshot detects changes during generation. These are the revisions the
// editor actually loaded, which can already have been stale at snapshot time.
var coreRevisionPaths = [...]string{
	profilesFilePath, subscribesFilePath, nodeGroupsMetadata, rulesetsFilePath, pluginsFilePath, "data/user.yaml",
}

func checkCoreRevisions(revisions map[string]string) error {
	if len(revisions) != len(coreRevisionPaths) {
		return errors.New("incomplete configuration revisions")
	}
	for _, path := range coreRevisionPaths {
		revision := revisions[path]
		if revision == "" {
			return errors.New("missing configuration revision")
		}
		if err := checkFileRevision(resolvePath(path), revision); err != nil {
			return err
		}
	}
	return nil
}

// Caller holds the lifecycle lock. An existing verified process is never a
// child of this request: leave its files and its ownership untouched.
func (a *App) startStagedCore(executable string, args []string, outEvent, endEvent string, options ExecOptions) (FlagResult, error) {
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	var result FlagResult
	req := options.Candidate
	if !operationPattern.MatchString(req.Operation) {
		return result, errors.New("invalid operation")
	}
	if _, pending := a.selectionTickets[req.Operation]; pending {
		return result, errors.New("candidate under review")
	}
	path := stagedConfig(req.Operation)
	defer os.Remove(path)
	if err := checkCoreRevisions(req.Revisions); err != nil {
		return result, err
	}
	coreStartMu.Lock()
	pid := a.locateCore(executable, args, resolvePath(options.PidFile))
	coreStartMu.Unlock()
	if pid > 0 {
		return result, errors.New("a managed core is already running")
	}
	if uncertainProcess() {
		return result, errors.New("cannot confirm that the previous core has stopped")
	}
	config, err := os.ReadFile(path)
	if err != nil {
		return result, errors.New("candidate unavailable")
	}
	if !singleManagedConfig(args) {
		return result, errExtraConfig
	}
	if err := validateRulesetReferences(config); err != nil {
		return result, err
	}
	if _, err := candidateGraph(config, req.Catalog); err != nil {
		return result, err
	}
	active := resolvePath(headlessCoreConfigFilePath)
	files := []fileUpdate{}
	if old, err := os.ReadFile(active); err == nil {
		files = append(files, fileUpdate{active + ".lkg", old})
	} else if !os.IsNotExist(err) {
		return result, err
	}
	files = append(files, fileUpdate{active, config}, fileUpdate{resolvePath(nodeIdentityPath), req.Catalog})
	options.requireNew = true
	options.Candidate = nil
	err = commitFileUpdates(files, func() error {
		result = a.ExecBackground(executable, args, outEvent, endEvent, options)
		if !result.Flag {
			return errors.New(result.Data)
		}
		return nil
	})
	return result, err
}
