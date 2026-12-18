package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestScheduledSubscriptionOutcome(t *testing.T) {
	for _, successCount := range []int{2, 1, 0} {
		t.Run(fmt.Sprintf("successful_%d", successCount), func(t *testing.T) {
			backendFixtureBase(t)
			w := backendFixtureWorker(t)
			var defs strings.Builder
			for i := 0; i < 2; i++ {
				id := fmt.Sprintf("sub%d", i)
				fmt.Fprintf(&defs, "- id: %s\n  name: %s\n  type: File\n  url: data/local/%s.json\n  path: data/subscribes/%s.json\n  updatePolicy: save\n  proxies: [{id: node, tag: before, type: socks}]\n", id, id, id, id)
				backendFixtureWrite(t, "data/subscribes/"+id+".json", `[{"tag":"before","type":"socks","server":"127.0.0.1","server_port":8080}]`)
				body := "not-subscription"
				if i < successCount {
					body = `[{"tag":"after","type":"socks","server":"127.0.0.1","server_port":8080}]`
				}
				backendFixtureWrite(t, "data/local/"+id+".json", body)
			}
			backendFixtureWrite(t, subscribesFilePath, defs.String())
			result, err := w.executeTask(scheduledTaskConfig{ID: "test", Name: "test", Type: "update::all::subscription"})
			if len(result) != 2 || len(w.logs) != 1 {
				t.Fatalf("unexpected results: %+v %v %+v", result, err, w.logs)
			}
			for i, item := range result {
				if item.OK != (i < successCount) {
					t.Fatal(result)
				}
				cached := backendFixtureRead(t, fmt.Sprintf("data/subscribes/sub%d.json", i))
				if strings.Contains(cached, "after") != item.OK {
					t.Fatal("wrong cache", cached)
				}
			}
			reg := w.app.operations()
			reg.mu.Lock()
			defer reg.mu.Unlock()
			if len(reg.entries) != 1 {
				t.Fatal("expected exactly one operation")
			}
			for _, job := range reg.entries {
				want := "failed"
				if successCount == 1 {
					want = "partial"
				}
				if successCount == 2 {
					want = "succeeded"
				}
				if (err != nil) != (successCount != 2) || job.Summary == nil || job.Summary.Counts.Saved != successCount || w.logs[0].OperationID != job.ID || w.logs[0].Summary != job.Summary {
					t.Fatalf("inconsistent result: %+v", job.operation)
				}
				if job.State != want || job.Failed != 2-successCount {
					t.Errorf("operation changed: %+v", job.operation)
				}
				if successCount == 1 && (w.logs[0].Application == nil || w.logs[0].Application.Reason != "partial") {
					t.Errorf("expected partial status in log")
				}
				t.Logf("saved=%d/2; operation: State=%s Phase=%s Failed=%d Code=%q; application=%+v; aggregateError=%v", successCount, job.State, job.Phase, job.Failed, job.Code, w.logs[0].Application, err != nil)
			}
		})
	}
}

func TestSubscriptionOutcomeStages(t *testing.T) {
	saved := scheduledTaskWorkerResultItem{OK: true, Changes: &subscriptionCounts{}}
	for _, c := range []struct {
		name        string
		items       []scheduledTaskWorkerResultItem
		commit      string
		status      *subscriptionApplication
		state, code string
	}{
		{"empty", nil, "", nil, "succeeded", "noTargets"},
		{"skipped", []scheduledTaskWorkerResultItem{{Skipped: true}}, "", nil, "succeeded", "noTargets"},
		{"unchanged", []scheduledTaskWorkerResultItem{saved}, "", nil, "succeeded", "unchanged"},
		{"conflict", []scheduledTaskWorkerResultItem{saved}, "conflict", nil, "failed", "conflict"},
		{"unknown", []scheduledTaskWorkerResultItem{saved}, "commitUnknown", nil, "failed", "commitUnknown"},
		{"sync", []scheduledTaskWorkerResultItem{saved, {Action: "sync"}}, "", nil, "partial", "syncFailed"},
		{"checks", []scheduledTaskWorkerResultItem{saved}, "", &subscriptionApplication{State: "applied", Failed: 2}, "succeeded", "applied"},
		{"restored", []scheduledTaskWorkerResultItem{saved}, "", &subscriptionApplication{State: "restored"}, "restored", "restored"},
		{"failed", []scheduledTaskWorkerResultItem{saved}, "", &subscriptionApplication{Reason: "applyFailed"}, "partial", "applyFailed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := summarizeSubscriptions("batch", c.items, c.commit, c.status)
			n := o.Counts
			if o.Code != c.code || o.State != c.state || n.Failed != 0 || n.Total != n.Saved+n.Skipped+n.Uncommitted || n.Total > 1 || c.commit != "" && n.Saved != 0 {
				t.Fatal(o)
			}
		})
	}
}

func TestSubscriptionHistoryAndIsolation(t *testing.T) {
	backendFixtureBase(t)
	app := NewApp()
	w := app.taskWorker()
	const key = "sensitive=abc"
	task := scheduledTaskConfig{ID: "task-id", Name: "Repeated", Type: "update::subscription", Subscriptions: []string{"off"}}
	backendFixtureWrite(t, subscribesFilePath, "- {id: off, name: Inactive, type: File, disabled: true}\n")
	for range 2 {
		if _, err := w.executeTask(task); err != nil {
			t.Fatal(err)
		}
	}
	history, err := loadScheduledTaskWorkerLogs()
	if err != nil || len(history) != 2 || history[0].OperationID == "" || history[0].OperationID == history[1].OperationID || history[0].Summary.Batch == history[1].Summary.Batch {
		t.Fatalf("indistinguishable history: %v %+v", err, history)
	}
	for _, entry := range history {
		if entry.Summary.Code != "noTargets" || entry.Summary.Counts.Skipped != 1 || entry.Summary.Counts.Failed != 0 {
			t.Fatalf("scheduled skip: %+v", entry.Summary)
		}
	}
	payload := `{"name":"local","type":"update::subscription","source":"backend","operationId":"spoofed","startTime":1,"endTime":2,"result":[{"ok":false,"result":"https://example.invalid/?sensitive=abc"}]}`
	if !app.RecordScheduledTaskLog(payload).Flag {
		t.Fatal("web log rejected")
	}
	history, err = loadScheduledTaskWorkerLogs()
	if err != nil || len(history) != 3 || history[0].OperationID != "" || history[0].Source != "frontend" {
		t.Fatal("spoofed operation")
	}
	encoded, _ := json.Marshal(history)
	if strings.Contains(string(encoded), key) {
		t.Fatal("sensitive detail recorded")
	}
	fallback, _ := w.subscriptionResult(nil, []scheduledTaskWorkerResultItem{{Result: key}}, nil, nil)
	if strings.Contains(fallback[0].Result, key) {
		t.Fatal("missing policy bypassed redaction")
	}
	// Fail only the persistent log write, preserving the previously confirmed
	// fact of the subscription commit in the in-memory operation and event.
	path := logFilePath(scheduledTaskLogFileCategory, time.Now())
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	reg := app.operations()
	op, _, err := reg.begin(nil, "scheduledSubscription", "", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	items, outcome := w.subscriptionResult(nil, []scheduledTaskWorkerResultItem{{OK: true}}, nil, op)
	if _, err = w.finishTaskLog(task, time.Now().UnixMilli(), items, outcome, op); err != nil {
		t.Fatal(err)
	}
	if !op.Summary.HistoryUnavailable || op.Summary.Counts.Saved != 1 || op.State != "succeeded" || op.Summary != w.logs[0].Summary {
		t.Fatal("log failure changed saved facts")
	}
}

func TestSubscriptionCommitWinsLogout(t *testing.T) {
	backendFixtureBase(t)
	reg := NewApp().operations()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	who := &webIdentity{owner: "owner", ctx: ctx}
	op, _, err := reg.begin(who, workflowKind, "commit", "approved", true)
	if err != nil || !reg.commit(op) {
		t.Fatal(err)
	}
	cancel()
	reg.finishSubscription(op, summarizeSubscriptions("batch", []scheduledTaskWorkerResultItem{{OK: true}}, "", nil))
	if op.State != "succeeded" || op.Summary.Counts.Saved != 1 || op.Cancellable {
		t.Fatalf("commit marked cancelled: %+v", op.operation)
	}
}

func TestSharedSubscriptionOutcomes(t *testing.T) {
	data, err := os.ReadFile("testdata/subscription-outcomes.json")
	if err != nil {
		t.Fatal(err)
	}
	var tests []struct {
		Items                            []scheduledTaskWorkerResultItem
		Code, State, Commit, CommitError string
		Counts                           [4]int
		Application                      *subscriptionApplication
	}
	if err = json.Unmarshal(data, &tests); err != nil || len(tests) == 0 {
		t.Fatalf("fixture: %v", err)
	}
	for _, tt := range tests {
		o := summarizeSubscriptions("batch", tt.Items, tt.CommitError, tt.Application)
		c := o.Counts
		if o.Code != tt.Code || o.State != tt.State || o.Commit != tt.Commit ||
			[4]int{c.Saved, c.Failed, c.Skipped, c.Uncommitted} != tt.Counts ||
			c.Total != c.Saved+c.Failed+c.Skipped+c.Uncommitted || c.Unchanged > c.Saved {
			t.Errorf("%s: %+v", tt.Code, o)
		}
	}
}

func TestRunScheduledSubscriptionReturnsExactResult(t *testing.T) {
	backendFixtureBase(t)
	w := backendFixtureWorker(t)
	backendFixtureWrite(t, scheduledTasksFilePath, "- {id: task, name: Repeated, type: 'update::all::subscription', cron: '0 0 0 1 1 *'}\n")
	backendFixtureWrite(t, subscribesFilePath, "- {id: invalid, name: Secret, type: File, path: data/subscribes/invalid.json, url: data/local/invalid.json}\n")
	backendFixtureWrite(t, "data/local/invalid.json", "confidential-invalid-body")
	previous := ""
	for range 2 {
		r := w.app.RunScheduledTaskWorker("task")
		var log scheduledTaskWorkerLogRecord
		if r.Flag || json.Unmarshal([]byte(r.Data), &log) != nil || log.OperationID == "" || log.OperationID == previous || log.Summary == nil || log.Summary.Code != "allFailed" || strings.Contains(r.Data, "Secret") || strings.Contains(r.Data, "invalid") {
			t.Fatalf("wrong run or unredacted failure: %+v", r)
		}
		previous = log.OperationID
	}
}
