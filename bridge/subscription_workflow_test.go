package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func workflowCall(a *App, who *webIdentity, method string, args ...any) (any, error) {
	req := rpcRequest{Method: method, identity: who}
	for _, arg := range args {
		data, _ := json.Marshal(arg)
		req.Args = append(req.Args, data)
	}
	return a.dispatchRPCCall(req)
}
func mustWorkflowRPC[T any](t *testing.T, a *App, who *webIdentity, method string, args ...any) T {
	t.Helper()
	out, err := workflowCall(a, who, method, args...)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return out.(T)
}
func workflowRunResult(t *testing.T, a *App, who *webIdentity, id string) operation {
	t.Helper()
	done := make(chan struct{})
	go func() { a.operations().wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("workflow still running")
	}
	return mustWorkflowRPC[operation](t, a, who, "GetOperation", id)
}
func testWorkflow(t *testing.T, ids ...string) (*App, *webIdentity, workflowQuery) {
	t.Helper()
	w := backendFixtureWorker(t)
	a := w.app
	t.Cleanup(a.operations().shutdown)
	who := &webIdentity{owner: "session", ctx: t.Context()}
	flow := subscriptionWorkflow{Name: " Evening ", Mode: "none", After: "save", IDs: ids}
	list := mustWorkflowRPC[workflowList](t, a, who, "SaveSubscriptionWorkflow", flow, "missing")
	return a, who, workflowQuery{ID: list.Items[0].ID, Revision: list.Revision}
}

func TestSubscriptionWorkflowDefinitions(t *testing.T) {
	backendFixtureBase(t)
	a, who, q := testWorkflow(t, "a", "b", "a")
	list := mustWorkflowRPC[workflowList](t, a, who, "ListSubscriptionWorkflows")
	if len(list.Items) != 1 || list.Items[0].Name != "Evening" || !slices.Equal(list.Items[0].IDs, []string{"a", "b"}) {
		t.Fatal(list)
	}
	if _, err := workflowCall(a, nil, "ListSubscriptionWorkflows"); err == nil {
		t.Fatal("unauthenticated")
	}
	if _, err := workflowCall(a, who, "DeleteSubscriptionWorkflow", q.ID, "missing"); !errors.Is(err, errWorkflowConflict) {
		t.Fatal(err)
	}
	for _, edit := range []func(*subscriptionWorkflow){
		func(item *subscriptionWorkflow) { item.ID = "new" },
		func(item *subscriptionWorkflow) { item.Name = strings.Repeat("x", 65) },
		func(item *subscriptionWorkflow) { item.IDs = []string{} },
		func(item *subscriptionWorkflow) { item.Mode = "custom://credentials" },
		func(item *subscriptionWorkflow) { item.IDs = []string{"https://private"} },
		func(item *subscriptionWorkflow) { item.After = "unsafe" },
	} {
		item := list.Items[0]
		edit(&item)
		if _, err := changeWorkflow(item, list.Revision, false); err == nil {
			t.Fatalf("accepted %v", item)
		}
	}
	stage := t.TempDir()
	preview, err := stageBackup(backupTestArchive(t, resolvePath("data")), stage)
	if err != nil || preview.WorkflowsAbsent || preview.Counts["subscription-workflows"] != 1 {
		t.Fatal(preview, err)
	}
	if raw, err := readWorkflows(filepath.Join(stage, workflowFileName)); err != nil || raw.Revision != q.Revision {
		t.Fatal(raw, err)
	}
	after := mustWorkflowRPC[workflowList](t, a, who, "DeleteSubscriptionWorkflow", q.ID, q.Revision)
	if len(after.Items) != 0 {
		t.Fatal(after)
	}
	if err := os.Remove(resolvePath(workflowFilePath)); err != nil {
		t.Fatal(err)
	}
	backendFixtureWrite(t, subscribesFilePath, "[]")
	prior, err := stageBackup(backupTestArchive(t, resolvePath("data")), t.TempDir())
	if err != nil || !prior.WorkflowsAbsent {
		t.Fatal(prior, err)
	}
	const future = "version: 42\nitems: []\n"
	backendFixtureWrite(t, workflowFilePath, future)
	if _, err := changeWorkflow(list.Items[0], digestBytes([]byte(future)), false); err == nil {
		t.Fatal("overwrote newer format")
	}
	if _, err := stageBackup(backupTestArchive(t, resolvePath("data")), t.TempDir()); err == nil {
		t.Fatal("restored future version")
	}
	if backendFixtureRead(t, workflowFilePath) != future {
		t.Fatal("changed unknown version")
	}
}

func TestSubscriptionWorkflowPreview(t *testing.T) {
	backendFixtureBase(t)
	a, who, q := testWorkflow(t, "a", "b", "c", "d", "lost", "e")
	backendFixtureWrite(t, subscribesFilePath, `- {id: a, type: Http, url: 'https://provider.invalid/?private', path: data/subscribes/a, requestProxyMode: kernel, updatePolicy: apply-test}
- {id: b, type: Manual, path: data/local/b}
- {id: c, type: File, disabled: true}
- {id: d, type: File, url: data/local/d, path: data/subscribes/d}
- {id: e, type: File, url: data/local/e, path: data/subscribes/d}
`)
	preview := mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	if preview.Executor != "blocked" || preview.Token != "" || preview.Items[0].Mode != "none" || preview.Items[0].After != "save" {
		t.Fatal(preview)
	}
	for i, code := range []string{"", "manual", "disabled", "shared", "missing", "shared"} {
		if preview.Items[i].Reason != code {
			t.Fatal(preview)
		}
	}
	for _, subset := range [][]string{{}, {"a", "a"}, {"x"}} {
		q.IDs = subset
		if _, err := a.previewWorkflow(who, q); err == nil {
			t.Fatal("accepted empty or invalid targets")
		}
	}
	q.IDs = []string{"a"}
	preview, _ = a.previewWorkflow(who, q)
	if preview.Executor != "server" || len(preview.Items) != 1 {
		t.Fatal(preview)
	}
	if _, err := a.startWorkflow(&webIdentity{owner: "b", ctx: t.Context()}, preview.Token, "req"); !errors.Is(err, errWorkflowExpired) {
		t.Fatal(err)
	}
	list := mustWorkflowRPC[workflowList](t, a, who, "ListSubscriptionWorkflows")
	item := list.Items[0]
	for _, mode := range []string{"inherit", "custom", "system", "none", "kernel"} {
		item.Mode = mode
		item.After = "apply"
		list = mustWorkflowRPC[workflowList](t, a, who, "SaveSubscriptionWorkflow", item, q.Revision)
		q.Revision = list.Revision
		preview = mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
		expected := map[string]string{"inherit": "web", "kernel": "web", "custom": "blocked", "none": "server", "system": "server"}[mode]
		if preview.Executor != expected || preview.Items[0].After != "apply" {
			t.Fatal(mode, preview)
		}
		if _, err := a.startWorkflow(who, "expired", "id"); err == nil {
			t.Fatal("expired")
		}
	}
	backendFixtureWrite(t, pluginsFilePath, "- {id: ui, hasUI: true, triggers: ['on::subscribe']}\n")
	item.Mode = "none"
	list = mustWorkflowRPC[workflowList](t, a, who, "SaveSubscriptionWorkflow", item, q.Revision)
	q.Revision = list.Revision
	preview = mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	if preview.Executor != "web" || preview.Items[0].Reason != "plugin" {
		t.Fatal(preview)
	}
	backendFixtureWrite(t, pluginsFilePath, "- {id: lifecycle, triggers: ['on::before::core::start']}\n")
	preview = mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	if preview.Executor != "server" || preview.Application != "web" {
		t.Fatal(preview)
	}
	backendFixtureWrite(t, "data/user.yaml", "customProxy: http://user:secret@127.0.0.1:1234\n")
	if _, err := a.startWorkflow(who, preview.Token, "stale"); !errors.Is(err, errWorkflowConflict) {
		t.Fatal(err)
	}
}

const workflowBody = `[{"type":"socks","tag":"node","server":"127.0.0.1","server_port":1080}]`

func TestSubscriptionWorkflowIsolatedExecution(t *testing.T) {
	backendFixtureBase(t)
	a, who, q := testWorkflow(t, "http", "bad")
	var called atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		fmt.Fprint(w, workflowBody)
	}))
	defer server.Close()
	backendFixtureWrite(t, subscribesFilePath, fmt.Sprintf(`- {id: http, name: 'https://private.example', type: Http, path: data/subscribes/a, url: '%s?secret', requestMethod: GET, requestProxyMode: kernel, updatePolicy: apply-test}
- {id: bad, type: File, url: data/local/input, path: data/subscribes/b}
- {id: other, type: Http, url: '%s', path: data/subscribes/other}
`, server.URL, server.URL))
	backendFixtureWrite(t, "data/local/input", "bad-subscription")
	backendFixtureWrite(t, scheduledTasksFilePath, "- {id: s, lastTime: 41}")
	preview := mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	if preview.Executor != "server" || called.Load() != 0 {
		t.Fatal(preview)
	}
	id := mustWorkflowRPC[string](t, a, who, "StartSubscriptionWorkflow", preview.Token, "req")
	if again := mustWorkflowRPC[string](t, a, who, "StartSubscriptionWorkflow", preview.Token, "req"); id != again {
		t.Fatal("duplicate")
	}
	op := workflowRunResult(t, a, who, id)
	if op.State != "partial" || op.Summary == nil || op.Summary.Counts.Saved != 1 || op.Summary.Counts.Failed != 1 || op.Summary.Application.Reason != "partial" {
		t.Fatal(op)
	}
	if again := mustWorkflowRPC[string](t, a, who, "StartSubscriptionWorkflow", preview.Token, "req"); id != again || called.Load() != 1 {
		t.Fatal("replay caused second download")
	}
	if _, err := a.startWorkflow(who, "different", "req"); err == nil {
		t.Fatal("different input reused id")
	}
	if _, err := a.startWorkflow(who, preview.Token, "another"); err == nil {
		t.Fatal("preview reused")
	}
	detail := mustWorkflowRPC[workflowResult](t, a, who, "GetSubscriptionWorkflowResult", id)
	if len(detail.Items) != 2 || detail.Items[0].Retryable || !detail.Items[1].Retryable {
		t.Fatal(detail)
	}
	if _, err := workflowCall(a, &webIdentity{owner: "other", ctx: t.Context()}, "GetSubscriptionWorkflowResult", id); err == nil {
		t.Fatal("details exposed")
	}
	data, _ := json.Marshal([]any{detail, op, preview})
	if strings.Contains(string(data), "private") || strings.Contains(string(data), "secret") || strings.Contains(string(data), "127.0.0.1") {
		t.Fatal("sensitive operation data")
	}
	subs, err := loadSubscriptions()
	if err != nil || subs[0].RequestProxyMode != "kernel" || subs[0].UpdatePolicy != "apply-test" || subs[1].UpdateTime != 0 || subs[2].UpdateTime != 0 {
		t.Fatal("source settings changed", err)
	}
	if backendFixtureRead(t, scheduledTasksFilePath) != "- {id: s, lastTime: 41}" || len(a.taskWorker().snapshotLogs()) != 0 {
		t.Fatal("altered scheduled tasks")
	}
	backendFixtureWrite(t, "data/local/input", workflowBody)
	q.IDs = []string{"bad"}
	retry := mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	id = mustWorkflowRPC[string](t, a, who, "StartSubscriptionWorkflow", retry.Token, "retry")
	op = workflowRunResult(t, a, who, id)
	if op.State != "succeeded" || op.Summary.Counts.Saved != 1 || op.Summary.Application.Reason != "saveOnly" || called.Load() != 1 {
		t.Fatal(op)
	}
	r := a.operations()
	r.mu.Lock()
	r.entries[id].Finished = time.Now().Add(-6 * time.Minute).UnixMilli()
	r.mu.Unlock()
	if _, err := workflowCall(a, who, "GetSubscriptionWorkflowResult", id); err == nil {
		t.Fatal("expired details retained")
	}
}

func TestSubscriptionWorkflowCommitGuard(t *testing.T) {
	for _, change := range []string{"cancel", "logout", "workflow", "source", "plugin", "settings", "cache", "workerBusy", "maintenance"} {
		t.Run(change, func(t *testing.T) {
			backendFixtureBase(t)
			a, who, q := testWorkflow(t, "a")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			who.ctx = ctx
			started := make(chan struct{})
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				select {
				case <-release:
					fmt.Fprint(w, workflowBody)
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
				}
			}))
			defer server.Close()
			meta := "- {id: a, type: Http, path: data/subscribes/a, url: '" + server.URL + "', requestMethod: GET}\n"
			backendFixtureWrite(t, subscribesFilePath, meta)
			preview := mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
			if change == "workerBusy" {
				a.taskWorker().taskMu.Lock()
				defer a.taskWorker().taskMu.Unlock()
			}
			if change == "maintenance" {
				a.maintenance.Lock()
				defer a.maintenance.Unlock()
			}
			id := mustWorkflowRPC[string](t, a, who, "StartSubscriptionWorkflow", preview.Token, "request")
			if change == "workerBusy" || change == "maintenance" {
				if op := workflowRunResult(t, a, who, id); op.Code != "busy" {
					t.Fatal(op)
				}
				return
			}
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("no request")
			}
			if !dataMutationMu.TryLock() {
				t.Fatal("writer lock held during download")
			}
			dataMutationMu.Unlock()
			switch change {
			case "cancel":
				if result := mustWorkflowRPC[string](t, a, who, "CancelOperation", id); result != "accepted" {
					t.Fatal(result)
				}
			case "logout":
				cancel()
			case "workflow":
				backendFixtureWrite(t, workflowFilePath, "version: 1\nitems: []")
			case "source":
				meta += "# changed"
				backendFixtureWrite(t, subscribesFilePath, meta)
			case "plugin":
				backendFixtureWrite(t, pluginsFilePath, "[]")
			case "settings":
				backendFixtureWrite(t, "data/user.yaml", "requestProxyMode: system")
			case "cache":
				backendFixtureWrite(t, "data/subscribes/a", "newer")
			}
			if change != "cancel" && change != "logout" {
				close(release)
			}
			op := workflowRunResult(t, a, who, id)
			if change == "cancel" || change == "logout" {
				if op.State != "cancelled" {
					t.Fatal(op)
				}
			} else if op.Code != "conflict" || op.Summary.Counts.Uncommitted != 1 {
				t.Fatal(op)
			}
			if backendFixtureRead(t, subscribesFilePath) != meta {
				t.Fatal("committed stale source")
			}
			if change == "cache" && backendFixtureRead(t, "data/subscribes/a") != "newer" {
				t.Fatal("overwrote cache")
			}
		})
	}
}

func TestWebWorkflowCommit(t *testing.T) {
	req := batchFixture(t)
	a, who, q := testWorkflow(t, "a")
	raw := strings.Replace(testBatchMetadata, "type: Http", "type: Http\n  url: http://example.invalid", 1)
	backendFixtureWrite(t, subscribesFilePath, raw)
	backendFixtureWrite(t, pluginsFilePath, "- {id: ui, hasUI: true, triggers: ['on::subscribe']}")
	req.Revision = digestBytes([]byte(raw))
	preview := mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	if preview.Executor != "web" {
		t.Fatal(preview)
	}
	req.WorkflowToken = preview.Token
	if a.commitWebWorkflow(who, req).OK {
		t.Fatal("unconfirmed preview accepted")
	}
	mustWorkflowRPC[bool](t, a, who, "ConfirmWebSubscriptionWorkflow", preview.Token)
	if a.commitWebWorkflow(who, req).OK {
		t.Fatal("committed unrelated row")
	}
	preview = mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	req.WorkflowToken = preview.Token
	req.Items = req.Items[:1]
	mustWorkflowRPC[bool](t, a, who, "ConfirmWebSubscriptionWorkflow", preview.Token)
	if !a.commitWebWorkflow(who, req).OK {
		t.Fatal("failed to commit valid confirmed web update")
	}
}

func TestWorkflowRetryKeepsPendingProfileChanges(t *testing.T) {
	backendFixtureBase(t)
	a, who, q := testWorkflow(t, "a", "b")
	list := mustWorkflowRPC[workflowList](t, a, who, "ListSubscriptionWorkflows")
	item := list.Items[0]
	item.After = "apply"
	q.Revision = mustWorkflowRPC[workflowList](t, a, who, "SaveSubscriptionWorkflow", item, list.Revision).Revision
	backendFixtureWrite(t, subscribesFilePath, `- {id: a, type: Http, url: https://one.example, path: data/subscribes/a.json, updatePolicy: apply, lastDiff: {version: latest, versionChanged: true}}
- {id: b, type: Http, url: https://two.example, path: data/subscribes/b.json, updatePolicy: apply}
`)
	backendFixtureWrite(t, nodeIdentityPath, `{"subscriptionVersions":{},"subscriptionDependencies":["a","b"]}`)
	preview := mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	if !preview.Items[0].Pending || preview.Application != "review" {
		t.Fatal(preview)
	}
	q.IDs = []string{"b"}
	subset := mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	if subset.Application != "review" || len(subset.Items) != 1 || subset.Items[0].ID != "b" {
		t.Fatal(subset)
	}
	backendFixtureWrite(t, nodeIdentityPath, `{"subscriptionVersions":{"a":"latest"},"subscriptionDependencies":["a","b"]}`)
	if _, err := a.startWorkflow(who, subset.Token, "stale"); !errors.Is(err, errWorkflowConflict) {
		t.Fatal("old preview accepted after runtime update", err)
	}
	subset = mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	if subset.Application != "server" {
		t.Fatal(subset)
	}
}

func TestSubscriptionWorkflowProxySource(t *testing.T) {
	for _, tc := range []struct{ source, mode, want string }{
		{"global", "inherit", "global"}, {"custom", "inherit", "subscription"},
		{"", "inherit", "global"}, {"global", "custom", "subscription"},
	} {
		t.Run(tc.source+"-"+tc.mode, func(t *testing.T) {
			backendFixtureBase(t)
			a, who, q := testWorkflow(t, "a")
			list := mustWorkflowRPC[workflowList](t, a, who, "ListSubscriptionWorkflows")
			item := list.Items[0]
			item.Mode = tc.mode
			q.Revision = mustWorkflowRPC[workflowList](t, a, who, "SaveSubscriptionWorkflow", item, q.Revision).Revision
			var global, local, direct atomic.Int32
			mock := func(counter *atomic.Int32) *httptest.Server {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					counter.Add(1)
					fmt.Fprint(w, `[{"tag":"local","server":"127.0.0.1","server_port":32195,"type":"socks"}]`)
				}))
				t.Cleanup(server.Close)
				return server
			}
			globalServer, oldLocal, origin := mock(&global), mock(&local), mock(&direct)
			backendFixtureWrite(t, "data/user.yaml", fmt.Sprintf("requestProxyMode: custom\ncustomProxy: %q\n", globalServer.URL))
			backendFixtureWrite(t, subscribesFilePath, fmt.Sprintf("- {id: a, name: Local, type: Http, url: %q, path: data/subscribes/a, requestMethod: GET, requestProxyMode: %q, customProxy: %q}\n", origin.URL, tc.source, oldLocal.URL))
			preview := mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
			if preview.Executor != "server" || preview.Items[0].Mode != "custom" || preview.Items[0].CustomProxySource != tc.want {
				t.Fatal(preview)
			}
			if raw, _ := json.Marshal(preview); strings.Contains(string(raw), "127.0.0.1") {
				t.Fatal("proxy address leaked into preview")
			}
			id := mustWorkflowRPC[string](t, a, who, "StartSubscriptionWorkflow", preview.Token, "route")
			result := workflowRunResult(t, a, who, id)
			t.Logf("source=%q preview=%s global=%d subscriptionCustom=%d direct=%d state=%s", tc.source, preview.Items[0].Mode, global.Load(), local.Load(), direct.Load(), result.State)
			if result.State != "succeeded" || direct.Load() != 0 || tc.want == "subscription" && local.Load() != 1 || tc.want == "global" && global.Load() != 1 {
				t.Error("workflow execution did not use the previewed proxy source")
			}
		})
	}
}

func TestWorkflowProxyIgnoresInactiveCustomAddress(t *testing.T) {
	sub := subscriptionConfig{RequestProxyMode: "global", CustomProxy: "http://old.proxy.invalid:8080"}
	settings := backendNetworkSettings{RequestProxyMode: "custom"}
	if _, _, err := workflowProxy(sub, settings, "inherit"); err == nil {
		t.Fatal("fell back to stale source address")
	}
	settings.CustomProxy = "global.proxy.invalid:8080"
	sub.CustomProxy = "invalid://obsolete"
	if got, err := NewApp().taskWorker().resolveSubscriptionProxy(&sub, settings); err != nil || got != "http://global.proxy.invalid:8080" {
		t.Fatal("global proxy not applied")
	}
	if _, _, err := workflowProxy(sub, settings, "custom"); err == nil {
		t.Fatal("invalid explicit source override allowed")
	}
	sub.CustomProxy = ""
	if mode, source, err := workflowProxy(sub, settings, "custom"); err != nil || mode != "custom" || source != "global" {
		t.Fatal("empty explicit custom proxy should use configured global custom proxy")
	}
}

type checkedWorkflowSession struct {
	context.Context
	once    sync.Once
	checked chan struct{}
}

func (x *checkedWorkflowSession) Err() error {
	err := x.Context.Err()
	x.once.Do(func() { close(x.checked) })
	return err
}

func TestWebWorkflowLogoutWhileWaitingForWriter(t *testing.T) {
	req := batchFixture(t)
	a, who, q := testWorkflow(t, "a")
	raw := strings.Replace(testBatchMetadata, "type: Http", "type: Http\n  url: http://example.invalid", 1)
	backendFixtureWrite(t, subscribesFilePath, raw)
	backendFixtureWrite(t, pluginsFilePath, "- {id: ui, hasUI: true, triggers: ['on::subscribe']}")
	req.Revision = digestBytes([]byte(raw))
	preview := mustWorkflowRPC[workflowPreview](t, a, who, "PreviewSubscriptionWorkflow", q)
	if preview.Executor != "web" {
		t.Fatal(preview)
	}
	req.Items = req.Items[:1]
	req.WorkflowToken = preview.Token
	mustWorkflowRPC[bool](t, a, who, "ConfirmWebSubscriptionWorkflow", preview.Token)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	gate := &checkedWorkflowSession{Context: ctx, checked: make(chan struct{})}
	who.ctx = gate
	done := make(chan subscriptionBatchResult, 1)
	dataMutationMu.Lock()
	go func() { done <- a.commitWebWorkflow(who, req) }()
	select {
	case <-gate.checked:
		cancel()
		dataMutationMu.Unlock()
	case <-time.After(2 * time.Second):
		cancel()
		dataMutationMu.Unlock()
		<-done
		t.Fatal("no context check")
	}
	answer := <-done
	_, e := os.Stat(resolvePath("data/subscribes/a.json"))
	changed := backendFixtureRead(t, subscribesFilePath) != raw
	t.Logf("logged out before writer lock, ok=%v, cache written=%t, metadata changed=%t", answer.OK, e == nil, changed)
	if answer.OK || answer.Code != "conflict" || !os.IsNotExist(e) || changed {
		t.Error("cancellation before the write lock must prevent a web commit")
	}
}
