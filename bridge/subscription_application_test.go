package bridge

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"testing"
)

func TestBackendSubscriptionApplication(t *testing.T) {
	exerciseSubscriptionApplication(t, "normal")
}

func TestReviewBatch(t *testing.T) {
	for _, scenario := range []string{"mixed", "saveOnly", "cacheChange"} {
		t.Run(scenario, func(t *testing.T) { exerciseSubscriptionApplication(t, scenario) })
	}
}

func exerciseSubscriptionApplication(t *testing.T, scenario string) {
	if runtime.GOOS != "linux" {
		t.Skip("requires procfs")
	}
	if _, err := findNodeBinary(); err != nil {
		t.Skip("Node unavailable")
	}
	raw, err := os.ReadFile("../" + scheduledTaskWorkerGenerationSrc)
	if os.IsNotExist(err) {
		t.Skip("build the frontend worker first")
	}
	root := t.TempDir()
	previous, config := Env.BasePath, Config
	Env.BasePath = root
	Config = &AppConfig{Kernel: KernelSettings{Branch: "main", Profile: "test", TestURL: "http://127.0.0.1:1"}}
	a := NewApp()
	w := a.taskWorker()
	defer func() {
		w.stop()
		coreStartMu.Lock()
		pid := 0
		if a.coreProcess != nil {
			pid = a.coreProcess.Pid
		}
		coreStartMu.Unlock()
		if pid > 0 {
			_ = a.stopOwnedCore(pid, 2)
		}
		Env.BasePath = previous
		Config = config
	}()
	seedTaskWorkerArtifacts(t)
	write := func(path string, bytes []byte) {
		t.Helper()
		if err := atomicWriteFile(resolvePath(path), bytes, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(scheduledTaskWorkerGenerationDst, raw)
	launch := launchSettings()
	if out, err := exec.Command("go", "build", "-o", resolvePath(launch.Path), "./testdata/applycore").CombinedOutput(); err != nil {
		t.Fatalf("build fake core: %v %s", err, out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	profileText := fmt.Sprintf(`{"id":"test","name":"Test","script":{"code":"const onGenerate = async (config) => {\n  return config\n}"},"mixin":{"priority":"mixin","config":""},"log":{},"experimental":{"clash_api":{"external_controller":%q},"cache_file":{}},"inbounds":[],"outbounds":[{"type":"selector","id":"out","tag":"exit","outbounds":[{"id":"direct","type":"Built-in"},{"id":"a","type":"Subscription"},{"id":"b","type":"Subscription"}]}],"route":{"final":"out","rule_set":[],"rules":[],"default_domain_resolver":{}},"dns":{"strategy":"default","servers":[],"rules":[]}}`, addr)
	write(profilesFilePath, []byte("["+profileText+"]"))
	write("data/user.yaml", []byte("kernel:\n  profile: test\n"))
	var profile map[string]any
	if err := json.Unmarshal([]byte(profileText), &profile); err != nil {
		t.Fatal(err)
	}
	input := &generationSnapshot{Profile: profile, Branch: "main", Rulesets: []map[string]any{}, Groups: []map[string]any{}, Caches: map[string]string{}}
	nodes := func(tag string, port int) []byte {
		return []byte(fmt.Sprintf(`[{"tag":%q,"type":"socks","server":"127.0.0.1","server_port":%d}]`, tag, port))
	}
	for _, id := range []string{"a", "b", "unused"} {
		path := "data/subscribes/" + id + ".json"
		source := "data/local/" + id + ".json"
		write(source, nodes(id, 2345))
		write(path, nodes(id, 1234))
		input.Caches[path] = string(nodes(id, 1234))
		input.Subscriptions = append(input.Subscriptions, subscriptionConfig{ID: id, Name: id, Type: "File", Path: path, URL: source, UpdatePolicy: "apply-test", Proxies: []subscriptionProxyConfig{{ID: "one", Tag: id, Type: "socks"}}})
	}
	switch scenario {
	case "mixed":
		input.Subscriptions[1].UpdatePolicy = "save"
		write("data/local/b.json", nodes("b", 1234))
	case "saveOnly":
		for i, sub := range input.Subscriptions {
			input.Subscriptions[i].UpdatePolicy = "save"
			write(sub.URL, nodes(sub.ID, 1234))
		}
	}
	if err := saveSubscriptions(input.Subscriptions); err != nil {
		t.Fatal(err)
	}
	doc, err := w.generateSnapshot(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := installRuntime([]byte(doc.Text), doc.Catalog); err != nil {
		t.Fatal(err)
	}
	pid, err := a.launchReady(launch, []byte(doc.Text))
	if err != nil {
		t.Fatal(err)
	}
	run := func() *subscriptionApplication {
		t.Helper()
		task := scheduledTaskConfig{ID: "refresh", Type: "update::all::subscription"}
		if _, err := w.executeTask(task); err != nil {
			t.Fatal(err)
		}
		status := w.logs[0].Application
		if status == nil {
			t.Fatal("expected backend application status")
		}
		return status
	}
	switch scenario {
	case "mixed":
		status := run()
		if status.State != "applied" || status.Tested != 1 {
			t.Fatalf("only a changed: %+v", status)
		}
		return
	case "saveOnly":
		if status := run(); status.State != "unchanged" {
			t.Fatalf("no changes: %+v", status)
		}
		return
	case "cacheChange":
		prev, err := a.applySnapshot()
		if err != nil {
			t.Fatal(err)
		}
		write("data/subscribes/a.json", nodes("a", 32001))
		after, err := a.applySnapshot()
		if err != nil {
			t.Fatal(err)
		}
		if prev == after {
			t.Fatal("node cache updated but revision stayed equal")
		}
		return
	}
	if status := run(); status.State != "applied" || status.Tested != 2 || status.Failed != 0 {
		t.Fatalf("apply: %+v", status)
	}
	next, err := a.applySnapshot()
	if err != nil || next.PID == pid {
		t.Fatal("not switched", err)
	}
	if status := run(); status.State != "unchanged" {
		t.Fatalf("identical refresh: %+v", status)
	}
	if current, _ := a.applySnapshot(); current.PID != next.PID {
		t.Fatal("duplicate switch")
	}
	subscriptions, err := loadSubscriptions()
	if err != nil {
		t.Fatal(err)
	}
	subscriptions[0].UpdatePolicy = "save"
	if err := saveSubscriptions(subscriptions); err != nil {
		t.Fatal(err)
	}
	write("data/local/a.json", nodes("a", 3456))
	if status := run(); status.State != "pending" || status.Reason != "mixed" {
		t.Fatalf("policy conflict: %+v", status)
	}
	if current, _ := a.applySnapshot(); current.PID != next.PID {
		t.Fatal("save-only change was applied")
	}
}
