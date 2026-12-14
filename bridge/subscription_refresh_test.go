package bridge

import (
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"
)

func TestInvalidSubscriptionKeepsCache(t *testing.T) {
	backendFixtureBase(t)
	w := backendFixtureWorker(t)
	const old = `[{"type":"socks","tag":"old","server":"demo.invalid","server_port":1234}]`
	const cache = "data/subscribes/good.json"
	backendFixtureWrite(t, cache, old)
	backendFixtureWrite(t, "data/local/input.txt", "not-subscription")
	backendFixtureWrite(t, subscribesFilePath, "- id: s\n  name: demo\n  type: File\n  url: data/local/input.txt\n  path: "+cache+"\n  proxies: [{id: a, type: socks, tag: old}]\n")
	items, err := w.runAllSubscriptionsTask()
	subs, loadErr := loadSubscriptions()
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if len(subs) != 1 || len(items) != 1 {
		t.Fatalf("expected a single subscription and result, got %d, %d, err=%v", len(subs), len(items), err)
	}
	got := backendFixtureRead(t, cache)
	if got != old || len(subs[0].Proxies) != 1 || (err == nil && items[0].OK) {
		t.Errorf("unexpected success=%t err=%v cache=%q metadata entries=%d", items[0].OK, err, got, len(subs[0].Proxies))
	}
}

func TestDisabledSubscriptionDoesNotDisableBatch(t *testing.T) {
	backendFixtureBase(t)
	backendFixtureWrite(t, subscribesFilePath, "- id: enabled\n  type: Http\n  requestProxyMode: none\n- id: inactive\n  name: inactive\n  type: Http\n  disabled: true\n  requestProxyMode: kernel\n")
	w := NewApp().taskWorker()
	defer w.stop()
	task := scheduledTaskConfig{ID: "task", Name: "test", Type: "update::all::subscription", Cron: "0 0 1 1 *"}
	if err := w.reloadTasks([]scheduledTaskConfig{task}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(w.info().ManagedTaskIDs, task.ID) {
		t.Errorf("enabled task dropped by scheduler: %+v", w.info())
	}
}

func TestWorkerStatus(t *testing.T) {
	backendFixtureBase(t)
	app := NewApp()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GUI_FOR_CORES_NODE_PATH", "")
	if err := app.StartScheduledTaskWorker(); err != nil {
		t.Fatal(err)
	}
	app.StopScheduledTaskWorker()
	info, err := app.dispatchRPCCall(rpcRequest{Method: "GetRuntimeStatus"})
	if err != nil {
		t.Fatal(err)
	}
	if info.(map[string]bool)["worker"] {
		t.Errorf("reported worker=true with no Node and stopped scheduler: %v", info)
	}
}

func TestSharedCacheScheduled(t *testing.T) {
	backendFixtureBase(t)
	w := NewApp().taskWorker()
	backendFixtureWrite(t, subscribesFilePath, "- id: A\n  type: File\n  url: data/local/a.json\n  path: data/subscribes/shared.json\n- id: B\n  type: File\n  url: data/local/b.json\n  path: data/subscribes/shared.json\n")
	backendFixtureWrite(t, "data/local/a.json", `[{"tag":"A","type":"socks"}]`)
	backendFixtureWrite(t, "data/local/b.json", `[{"tag":"B","type":"socks"}]`)
	items, err := w.runAllSubscriptionsTask()
	if err != nil {
		return
	}
	if len(items) != 2 {
		t.Fatalf("expected two results, got %v", items)
	}
	if items[0].OK && items[1].OK {
		subs, err := loadSubscriptions()
		if err != nil || len(subs) != 2 || len(subs[0].Proxies) != 1 || len(subs[1].Proxies) != 1 {
			t.Fatalf("unexpected metadata after two successful updates: %v %v", subs, err)
		}
		t.Errorf("both successful, metadata=%v,%v shared file=%v", subs[0].Proxies[0].Tag, subs[1].Proxies[0].Tag, backendFixtureRead(t, "data/subscribes/shared.json"))
	}
}

func TestSlowSubscriptionAllowsUnrelatedWrites(t *testing.T) {
	backendFixtureBase(t)
	w := NewApp().taskWorker()
	waiting, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		close(waiting)
		<-release
		out.Write([]byte(`[{"type":"socks","tag":"demo"}]`))
	}))
	defer server.Close()
	backendFixtureWrite(t, subscribesFilePath, "- id: enabled\n  type: Http\n  requestProxyMode: none\n  requestMethod: GET\n  url: "+server.URL+"\n  path: data/subscribes/demo.json\n")
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.executeTask(scheduledTaskConfig{ID: "batch", Name: "batch", Type: "update::all::subscription"})
	}()
	select {
	case <-waiting:
	case <-time.After(3 * time.Second):
		close(release)
		<-done
		t.Fatal("never fetched")
	}
	saved := make(chan FlagResult, 1)
	go func() { saved <- w.app.WriteFile("data/other.yaml", "[]", IOOptions{Mode: Text}) }()
	select {
	case <-time.After(2 * time.Second):
		t.Error("unrelated write blocked by network I/O")
		close(release)
		<-saved
	case result := <-saved:
		close(release)
		if !result.Flag {
			t.Error(result.Data)
		}
	}
	<-done
}

func TestHTTPStreamTimeoutOnError(t *testing.T) {
	backendFixtureBase(t)
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		out.WriteHeader(503)
		out.(http.Flusher).Flush()
		select {
		case <-time.After(2 * time.Second):
			out.Write([]byte("late"))
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	start := time.Now()
	result := NewApp().Requests("GET", server.URL, nil, "", RequestOptions{Stream: "demo", Proxy: "direct", Timeout: 1})
	if time.Since(start) > 1500*time.Millisecond && result.Body == "late" {
		t.Errorf("1s timeout ignored, received body after %v", time.Since(start))
	}
}

func TestSubscriptionCacheDirectoryAlias(t *testing.T) {
	backendFixtureBase(t)
	if err := os.MkdirAll(resolvePath("data/subscribes"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(resolvePath("data/subscribes"), resolvePath("data/alias")); err != nil {
		t.Skip(err)
	}
	const name = "data/subscribes/shared.json"
	records := []subscriptionConfig{{ID: "a", Path: name}, {ID: "b", Path: "data/alias/shared.json", Disabled: true}}
	updates := []preparedSubscriptionUpdate{{WriteCache: true, CachePath: resolvePath(name), Cache: []byte("[]")}}
	for _, exists := range []bool{false, true} {
		if exists {
			backendFixtureWrite(t, name, "keep me")
		}
		if err := saveSubscriptionUpdates(records, updates); err == nil {
			t.Fatal("shared path was written")
		}
		if exists && backendFixtureRead(t, name) != "keep me" {
			t.Fatal("changed cache")
		}
	}
}
