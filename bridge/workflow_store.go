package bridge

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const workflowFileName = "subscription-workflows.yaml"
const workflowFilePath = "data/" + workflowFileName
const workflowKind = "subscriptionWorkflow"

type subscriptionWorkflow struct {
	ID    string   `json:"id" yaml:"id"`
	Name  string   `json:"name" yaml:"name"`
	IDs   []string `json:"subscriptionIds" yaml:"subscriptionIds"`
	Mode  string   `json:"requestMode" yaml:"requestMode"`
	After string   `json:"afterUpdate" yaml:"afterUpdate"`
}
type workflowList struct {
	Version  int                    `json:"version" yaml:"version"`
	Items    []subscriptionWorkflow `json:"items" yaml:"items"`
	Revision string                 `json:"revision" yaml:"-"`
}

var (
	errWorkflowInvalid  = errors.New("workflowInvalid")
	errWorkflowConflict = errors.New("workflowConflict")
	errWorkflowExpired  = errors.New("workflowExpired")
	workflowID          = regexp.MustCompile(`^[\pL\pN_.-]{1,128}$`)
)

func normalizedWorkflow(item subscriptionWorkflow) (subscriptionWorkflow, error) {
	item.Name = strings.TrimSpace(item.Name)
	if !workflowID.MatchString(item.ID) || len(item.IDs) == 0 || item.Name == "" || utf8.RuneCountInString(item.Name) > 64 || strings.IndexFunc(item.Name, unicode.IsControl) >= 0 || strings.Contains(item.Name, "://") {
		return item, errWorkflowInvalid
	}
	switch item.Mode {
	case "inherit", "none", "system", "custom", "kernel":
	default:
		return item, errWorkflowInvalid
	}
	switch item.After {
	case "save", "apply", "apply-test":
	default:
		return item, errWorkflowInvalid
	}
	ids := make([]string, 0, len(item.IDs))
	seen := map[string]bool{}
	for _, id := range item.IDs {
		if !workflowID.MatchString(id) {
			return item, errWorkflowInvalid
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	item.IDs = ids
	return item, nil
}

func decodeWorkflowList(data []byte) (workflowList, error) {
	var list workflowList
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if decoder.Decode(&list) != nil || list.Version != 1 || list.Items == nil || decoder.Decode(new(any)) != io.EOF {
		return list, errors.New("workflowUnsupported")
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	for i, item := range list.Items {
		item, err := normalizedWorkflow(item)
		if err != nil || ids[item.ID] || names[strings.ToLower(item.Name)] {
			return list, errWorkflowInvalid
		}
		list.Items[i] = item
		names[strings.ToLower(item.Name)] = true
		ids[item.ID] = true
	}
	list.Revision = digestBytes(data)
	return list, nil
}

func readWorkflows(path string) (workflowList, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return workflowList{Version: 1, Items: []subscriptionWorkflow{}, Revision: "missing"}, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return workflowList{}, errWorkflowInvalid
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return workflowList{}, errWorkflowInvalid
	}
	return decodeWorkflowList(data)
}

// A missing source is deliberately retained in a saved workflow until the
// owner edits it. Never match a replacement subscription by name or URL.
func changeWorkflow(item subscriptionWorkflow, revision string, remove bool) (workflowList, error) {
	dataMutationMu.Lock()
	defer dataMutationMu.Unlock()
	path := resolvePath(workflowFilePath)
	list, err := readWorkflows(path)
	if err != nil {
		return workflowList{}, err
	}
	if list.Revision != revision {
		return workflowList{}, errWorkflowConflict
	}
	index := slices.IndexFunc(list.Items, func(existing subscriptionWorkflow) bool { return existing.ID == item.ID })
	if remove {
		if index < 0 {
			return workflowList{}, errWorkflowConflict
		}
		list.Items = slices.Delete(list.Items, index, index+1)
	} else {
		if item.ID == "" {
			item.ID = rand.Text()
		}
		item, err = normalizedWorkflow(item)
		if err != nil {
			return workflowList{}, err
		}
		for _, existing := range list.Items {
			if existing.ID != item.ID && strings.EqualFold(existing.Name, item.Name) {
				return workflowList{}, errors.New("workflowDuplicate")
			}
		}
		if index < 0 {
			list.Items = append(list.Items, item)
		} else {
			list.Items[index] = item
		}
	}
	data, err := yaml.Marshal(list)
	if err != nil || atomicWriteFile(path, data, 0600) != nil {
		return workflowList{}, errors.New("workflowSaveFailed")
	}
	list.Revision = digestBytes(data)
	return list, nil
}

func (a *App) workflowRPC(req rpcRequest) (any, error) {
	if req.identity == nil || req.identity.owner == "" || req.identity.ctx == nil || req.identity.ctx.Err() != nil {
		return nil, errors.New("session required")
	}
	var revision, id string
	switch req.Method {
	case "ListSubscriptionWorkflows":
		dataMutationMu.Lock()
		defer dataMutationMu.Unlock()
		return readWorkflows(resolvePath(workflowFilePath))
	case "SaveSubscriptionWorkflow":
		var item subscriptionWorkflow
		if decodeRPCArgs(req.Args, &item, &revision) != nil {
			return nil, errWorkflowInvalid
		}
		return changeWorkflow(item, revision, false)
	case "DeleteSubscriptionWorkflow":
		if decodeRPCArgs(req.Args, &id, &revision) != nil {
			return nil, errWorkflowInvalid
		}
		return changeWorkflow(subscriptionWorkflow{ID: id}, revision, true)
	case "PreviewSubscriptionWorkflow":
		var query workflowQuery
		if decodeRPCArgs(req.Args, &query) != nil {
			return nil, errWorkflowInvalid
		}
		return a.previewWorkflow(req.identity, query)
	case "ConfirmWebSubscriptionWorkflow":
		var token string
		if decodeRPCArgs(req.Args, &token) != nil {
			return nil, errWorkflowInvalid
		}
		return a.confirmWebWorkflow(req.identity, token)
	case "StartSubscriptionWorkflow":
		var token, requestID string
		if decodeRPCArgs(req.Args, &token, &requestID) != nil {
			return nil, errWorkflowInvalid
		}
		return a.startWorkflow(req.identity, token, requestID)
	}
	return nil, errWorkflowInvalid
}
