package bridge

import (
	"crypto/rand"
	"errors"
	"fmt"
)

// Subscription results distinguish a source error from a batch that never
// committed. A sync action and runtime probes are not additional sources.
type subscriptionTotals struct {
	Total       int `json:"total"`
	Saved       int `json:"saved"`
	Unchanged   int `json:"unchanged"`
	Failed      int `json:"failed"`
	Skipped     int `json:"skipped"`
	Uncommitted int `json:"uncommitted"`
}
type subscriptionOutcome struct {
	Batch              string                   `json:"batchId"`
	State              string                   `json:"state"`
	Code               string                   `json:"code,omitempty"`
	Commit             string                   `json:"commit"`
	Counts             subscriptionTotals       `json:"counts"`
	Application        *subscriptionApplication `json:"application,omitempty"`
	HistoryUnavailable bool                     `json:"historyUnavailable,omitempty"`
}

var errSubscriptionConflict = errors.New("subscription inputs changed before commit")

func subscriptionCommitError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errSubscriptionConflict) {
		return "conflict"
	}
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) && len(joined.Unwrap()) > 1 {
		return "commitUnknown"
	}
	return "saveFailed"
}

func summarizeSubscriptions(batchID string, items []scheduledTaskWorkerResultItem, commitError string, status *subscriptionApplication) *subscriptionOutcome {
	s := &subscriptionOutcome{State: "succeeded", Commit: "none", Batch: batchID, Application: status}
	c := &s.Counts
	syncFailed := false
	for _, item := range items {
		if item.Action == "sync" {
			syncFailed = !item.OK
			continue
		}
		if item.Action == "batch" {
			continue
		}
		c.Total++
		switch {
		case item.Skipped:
			c.Skipped++
		case !item.OK && !item.Uncommitted:
			c.Failed++
		case commitError != "" || item.Uncommitted:
			c.Uncommitted++
		default:
			c.Saved++
			if item.Changes != nil && *item.Changes == (subscriptionCounts{}) {
				c.Unchanged++
			}
		}
	}
	if c.Saved > 0 {
		s.Commit = "saved"
	}
	switch {
	case commitError != "":
		s.State, s.Code, s.Commit = "failed", commitError, "aborted"
		if commitError == "commitUnknown" {
			s.Commit = "unknown"
		}
	case status != nil && (status.State == "recoveryFailed" || status.State == "restored"):
		s.State, s.Code = status.State, status.State
	case c.Failed > 0 && c.Saved == 0:
		s.State, s.Code = "failed", "allFailed"
	case c.Failed > 0:
		s.State, s.Code = "partial", "partial"
	case syncFailed:
		s.State, s.Code = "partial", "syncFailed"
		if c.Saved == 0 {
			s.State = "failed"
		}
	case c.Saved == 0:
		s.Code = "noTargets"
	case status != nil && (status.Reason == "applyFailed" || status.State == "failed"):
		s.State, s.Code = "partial", "applyFailed"
	case status != nil && status.Reason != "":
		s.Code = status.Reason
	case status != nil:
		s.Code = status.State
	case c.Unchanged == c.Saved:
		s.Code = "unchanged"
	}
	return s
}

// Errors from requests, plugins and the converter may contain URLs, headers
// or subscription bodies. Never persist those strings in shared task history.
func (w *scheduledTaskWorkerSupervisor) subscriptionResult(batch *subscriptionBatch, items []scheduledTaskWorkerResultItem, err error, op *operationEntry) ([]scheduledTaskWorkerResultItem, *subscriptionOutcome) {
	code := subscriptionCommitError(err)
	var status *subscriptionApplication
	id := rand.Text()
	if batch != nil {
		id = batch.application.Batch
	}
	if code != "" && len(items) == 0 {
		items = []scheduledTaskWorkerResultItem{{Action: "batch", Result: "Subscription batch not committed."}}
	}
	for i := range items {
		item := &items[i]
		if item.Skipped {
			item.Result = fmt.Sprintf("Subscription %d skipped.", i+1)
		} else if code != "" && item.OK {
			item.OK, item.Uncommitted = false, true
			item.Result = fmt.Sprintf("Subscription %d was not confirmed saved.", i+1)
		} else if item.OK && item.Action == "" {
			item.Result = fmt.Sprintf("Subscription %d updated successfully.", i+1)
		} else if !item.OK && item.Action == "" {
			item.Result = fmt.Sprintf("Subscription update failed (item %d). Check source and conversion settings.", i+1)
		} else if !item.OK && item.Action == "sync" {
			item.Result = "Outbound synchronization failed."
		}
	}
	initial := summarizeSubscriptions(id, items, code, nil)
	if op != nil {
		w.app.operations().progress(op, "applying", nil, initial.Counts.Total, initial.Counts.Total)
	}
	switch {
	case code != "":
		status = &subscriptionApplication{Batch: id, State: "pending", Reason: code}
	case initial.Code == "allFailed" || initial.Code == "partial" || initial.Code == "noTargets" || initial.Code == "syncFailed":
		status = &subscriptionApplication{Batch: id, State: "pending", Reason: initial.Code}
	default:
		status = w.finishSubscriptionBatch(batch, items, op)
	}
	return items, summarizeSubscriptions(id, items, code, status)
}
