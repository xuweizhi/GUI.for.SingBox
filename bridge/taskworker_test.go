package bridge

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func encryptSubscriptionPayload(password string, plaintext string) string {
	key := md5.Sum([]byte(password))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		panic(err)
	}

	iv := []byte("0123456789abcdef")
	padding := aes.BlockSize - (len(plaintext) % aes.BlockSize)
	padded := append([]byte(plaintext), bytesRepeat(byte(padding), padding)...)
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)

	payload := append(append([]byte{}, iv...), ciphertext...)
	return base64.StdEncoding.EncodeToString(payload)
}

func bytesRepeat(value byte, count int) []byte {
	output := make([]byte, count)
	for index := range output {
		output[index] = value
	}
	return output
}

func seedTaskWorkerArtifacts(t *testing.T) {
	t.Helper()

	artifacts := map[string]string{
		scheduledTaskWorkerScriptSrc:     scheduledTaskWorkerScriptDst,
		scheduledTaskWorkerYamlSrc:       scheduledTaskWorkerYamlDst,
		scheduledTaskWorkerProxyUtilsSrc: scheduledTaskWorkerProxyUtilsDst,
	}

	for src, dst := range artifacts {
		data, err := os.ReadFile(src)
		if err != nil {
			data, err = os.ReadFile(filepath.Join("..", src))
		}
		if err != nil {
			t.Fatalf("read %s: %v", src, err)
		}
		target := resolvePath(dst)
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(target), err)
		}
		if err := os.WriteFile(target, data, 0644); err != nil {
			t.Fatalf("write %s: %v", target, err)
		}
	}
}

func TestNormalizeScheduledTaskSpec(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{
			name:  "prepends seconds for five-part cron",
			input: "*/5 * * * *",
			want:  "0 */5 * * * *",
		},
		{
			name:  "keeps six-part cron unchanged",
			input: "*/10 * * * * *",
			want:  "*/10 * * * * *",
		},
		{
			name:    "rejects unsupported field count",
			input:   "* * * *",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeScheduledTaskSpec(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Fatalf("normalizeScheduledTaskSpec returned error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("normalizeScheduledTaskSpec = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestUpdateScheduledTaskLastTime(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	tasks := []scheduledTaskConfig{
		{
			ID:       "task-1",
			Name:     "Example",
			Type:     "run::script",
			Script:   "return 1",
			Cron:     "*/5 * * * *",
			Disabled: false,
		},
	}

	if err := saveScheduledTasks(tasks); err != nil {
		t.Fatalf("saveScheduledTasks: %v", err)
	}

	if err := updateScheduledTaskLastTime("task-1", 123456789); err != nil {
		t.Fatalf("updateScheduledTaskLastTime: %v", err)
	}

	loaded, err := loadScheduledTasks()
	if err != nil {
		t.Fatalf("loadScheduledTasks: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected 1 scheduled task, got %d", len(loaded))
	}
	if loaded[0].LastTime != 123456789 {
		t.Fatalf("LastTime = %d, want 123456789", loaded[0].LastTime)
	}
}

func TestRecordScheduledTaskLogPersistsLastTimeAndAppendsLog(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	if err := saveScheduledTasks([]scheduledTaskConfig{{
		ID:   "task-1",
		Name: "Example",
		Type: "run::script",
		Cron: "*/5 * * * *",
	}}); err != nil {
		t.Fatalf("saveScheduledTasks: %v", err)
	}

	app := &App{}
	result := app.RecordScheduledTaskLog(`{"id":"task-1","name":"Example","startTime":111,"endTime":222,"result":[{"ok":true,"result":"ok"}]}`)
	if !result.Flag {
		t.Fatalf("RecordScheduledTaskLog failed: %s", result.Data)
	}

	loaded, err := loadScheduledTasks()
	if err != nil {
		t.Fatalf("loadScheduledTasks: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected 1 scheduled task, got %d", len(loaded))
	}
	if loaded[0].LastTime != 111 {
		t.Fatalf("LastTime = %d, want 111", loaded[0].LastTime)
	}

	logs := app.taskWorker().snapshotLogs()
	if len(logs) != 1 {
		t.Fatalf("expected 1 log record, got %d", len(logs))
	}
	if logs[0].ID != "task-1" {
		t.Fatalf("log ID = %q, want %q", logs[0].ID, "task-1")
	}
	if logs[0].StartTime != 111 || logs[0].EndTime != 222 {
		t.Fatalf("unexpected log times: start=%d end=%d", logs[0].StartTime, logs[0].EndTime)
	}
	if len(logs[0].Result) != 1 || !logs[0].Result[0].OK || logs[0].Result[0].Result != "ok" {
		t.Fatalf("unexpected log result payload: %+v", logs[0].Result)
	}
}

func TestRecordScheduledTaskLogPersistsToDiskAndHydratesNewWorker(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	app := &App{}
	result := app.RecordScheduledTaskLog(`{"id":"task-1","name":"Example","startTime":111,"endTime":222,"result":[{"ok":true,"result":"ok"}]}`)
	if !result.Flag {
		t.Fatalf("RecordScheduledTaskLog failed: %s", result.Data)
	}

	newApp := &App{}
	logsResult := newApp.GetScheduledTaskWorkerLogs()
	if !logsResult.Flag {
		t.Fatalf("GetScheduledTaskWorkerLogs failed: %s", logsResult.Data)
	}
	if logsResult.Data != `[{"source":"frontend","id":"task-1","name":"Example","startTime":111,"endTime":222,"result":[{"ok":true,"result":"ok"}]}]` {
		t.Fatalf("unexpected persisted logs: %s", logsResult.Data)
	}
}

func TestUpdateScheduledTaskLastTimeConcurrent(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	tasks := []scheduledTaskConfig{
		{ID: "task-1", Name: "One", Type: "run::script", Cron: "*/5 * * * *"},
		{ID: "task-2", Name: "Two", Type: "run::script", Cron: "*/5 * * * *"},
		{ID: "task-3", Name: "Three", Type: "run::script", Cron: "*/5 * * * *"},
	}
	if err := saveScheduledTasks(tasks); err != nil {
		t.Fatalf("saveScheduledTasks: %v", err)
	}

	expected := map[string]int64{
		"task-1": 101,
		"task-2": 202,
		"task-3": 303,
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	for id, ts := range expected {
		wg.Add(1)
		go func(id string, ts int64) {
			defer wg.Done()
			<-start
			if err := updateScheduledTaskLastTime(id, ts); err != nil {
				t.Errorf("updateScheduledTaskLastTime(%s): %v", id, err)
			}
		}(id, ts)
	}

	close(start)
	wg.Wait()

	loaded, err := loadScheduledTasks()
	if err != nil {
		t.Fatalf("loadScheduledTasks: %v", err)
	}
	for _, task := range loaded {
		if got := task.LastTime; got != expected[task.ID] {
			t.Fatalf("LastTime for %s = %d, want %d", task.ID, got, expected[task.ID])
		}
	}
}

func TestNormalizeSourceRulesetBody(t *testing.T) {
	count, pretty, err := normalizeSourceRulesetBody(
		`{"version":1,"rules":[{"domain":["a.example","b.example"],"outbound":"direct"},{"ip_cidr":"1.1.1.1/32"}]}`,
	)
	if err != nil {
		t.Fatalf("normalizeSourceRulesetBody: %v", err)
	}
	if count != 4 {
		t.Fatalf("count = %d, want 4", count)
	}
	if pretty == "" {
		t.Fatal("expected pretty-printed ruleset body")
	}
}

func TestDoUpdateRulesetCreatesMissingManualSourceFile(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	worker := (&App{}).taskWorker()
	ruleset := &rulesetConfig{
		ID:     "ruleset-1",
		Name:   "Manual Ruleset",
		Type:   "Manual",
		Format: "source",
		Path:   "data/rulesets/manual.json",
	}

	if err := saveRulesets([]rulesetConfig{*ruleset}); err != nil {
		t.Fatal(err)
	}
	if _, err := worker.updateRulesetByID(ruleset.ID); err != nil {
		t.Fatalf("doUpdateRuleset: %v", err)
	}

	content, err := os.ReadFile(resolvePath(ruleset.Path))
	if err != nil {
		t.Fatalf("expected ruleset file to be created: %v", err)
	}
	if string(content) == "" {
		t.Fatal("expected created ruleset file to contain JSON")
	}
	records, err := loadRulesets()
	if err != nil || len(records) != 1 {
		t.Fatalf("reload rulesets: %v %v", records, err)
	}
	ruleset = &records[0]
	if ruleset.Count != 0 {
		t.Fatalf("ruleset.Count = %d, want 0", ruleset.Count)
	}
	if ruleset.UpdateTime == 0 {
		t.Fatal("expected UpdateTime to be set")
	}
}

func TestValidateSubscriptionTaskSupportAllowsCustomScript(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	if err := saveSubscriptions([]subscriptionConfig{
		{
			ID:               "sub-1",
			Name:             "Subscription",
			Type:             "Http",
			URL:              "https://example.com/sub",
			Path:             "data/subscribes/sub-1.json",
			RequestProxyMode: "none",
			RequestMethod:    "GET",
			RequestTimeout:   15,
			Script:           "const onSubscribe = async () => ({})",
		},
	}); err != nil {
		t.Fatalf("saveSubscriptions: %v", err)
	}

	worker := (&App{}).taskWorker()
	err := worker.validateSubscriptionTaskSupport(scheduledTaskConfig{
		Type:          "update::subscription",
		Subscriptions: []string{"sub-1"},
	})
	if err != nil {
		t.Fatalf("expected custom subscription script to be allowed, got %v", err)
	}
}

func TestValidateSubscriptionTaskSupportAllowsActiveSubscribePlugin(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	if err := saveSubscriptions([]subscriptionConfig{
		{
			ID:               "sub-1",
			Name:             "Subscription",
			Type:             "Http",
			URL:              "https://example.com/sub",
			Path:             "data/subscribes/sub-1.json",
			RequestProxyMode: "none",
			RequestMethod:    "GET",
			RequestTimeout:   15,
			Script:           defaultSubscribeScript,
		},
	}); err != nil {
		t.Fatalf("saveSubscriptions: %v", err)
	}

	pluginYAML := "- id: plugin-1\n  name: Subscribe Hook\n  triggers:\n    - on::subscribe\n  disabled: false\n"
	if err := os.WriteFile(resolvePath(pluginsFilePath), []byte(pluginYAML), 0644); err != nil {
		t.Fatalf("write plugins yaml: %v", err)
	}

	worker := (&App{}).taskWorker()
	err := worker.validateSubscriptionTaskSupport(scheduledTaskConfig{
		Type:          "update::subscription",
		Subscriptions: []string{"sub-1"},
	})
	if err != nil {
		t.Fatalf("expected active onSubscribe plugin to be allowed, got %v", err)
	}
}

func TestSaveSubscriptionsPreservesDecryptPassword(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	if err := saveSubscriptions([]subscriptionConfig{
		{
			ID:              "sub-1",
			Name:            "Encrypted Subscription",
			Type:            "Http",
			URL:             "https://example.com/sub",
			Path:            "data/subscribes/sub-1.json",
			DecryptPassword: "V2free",
		},
	}); err != nil {
		t.Fatalf("saveSubscriptions: %v", err)
	}

	subscribes, err := loadSubscriptions()
	if err != nil {
		t.Fatalf("loadSubscriptions: %v", err)
	}
	if len(subscribes) != 1 {
		t.Fatalf("expected 1 subscription, got %d", len(subscribes))
	}
	if subscribes[0].DecryptPassword != "V2free" {
		t.Fatalf("DecryptPassword = %q, want %q", subscribes[0].DecryptPassword, "V2free")
	}
}

func TestSaveProfilesPreservesUnmodeledFields(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	profilesYAML := `- id: profile-1
  name: Main Profile
  log:
    disabled: false
    level: info
  inbounds:
    - id: inbound-mixed
      type: mixed
      tag: Mixed
  outbounds:
    - id: outbound-select
      tag: Select
      type: selector
      outbounds: []
  route:
    auto_detect_interface: true
  dns:
    final: dns-direct
  mixin:
    priority: gui
  script:
    code: return config
`
	if err := os.MkdirAll(resolvePath("data"), 0755); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.WriteFile(resolvePath(profilesFilePath), []byte(profilesYAML), 0644); err != nil {
		t.Fatalf("write profiles yaml: %v", err)
	}

	profiles, err := loadProfiles()
	if err != nil {
		t.Fatalf("loadProfiles: %v", err)
	}
	if err := saveProfiles(profiles); err != nil {
		t.Fatalf("saveProfiles: %v", err)
	}
	content, err := os.ReadFile(resolvePath(profilesFilePath))
	if err != nil {
		t.Fatalf("read profiles yaml: %v", err)
	}
	for _, want := range []string{"name: Main Profile", "log:", "inbounds:", "route:", "dns:", "mixin:", "script:"} {
		if !strings.Contains(string(content), want) {
			t.Fatalf("expected saved profiles to contain %q, got:\n%s", want, string(content))
		}
	}
}

func TestSavePluginsPreservesConfigurationMetadata(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	pluginsYAML := `- id: plugin-1
  version: v1.0.0
  name: Plugin
  description: Description
  type: Http
  url: https://example.com/plugin.js
  path: data/plugins/plugin-1.js
  triggers: []
  tags: []
  hasUI: true
  group: test
  menus: {}
  context:
    profiles: {}
    subscriptions: {}
    rulesets: {}
    plugins: {}
    scheduledtasks: {}
  configuration:
    - id: config-1
      title: Config Title
      description: Config Description
      key: token
      component: Input
      value: default-token
      options:
        - label: Default
          value: default-token
  disabled: false
  status: 0
`
	if err := os.MkdirAll(resolvePath("data"), 0755); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.WriteFile(resolvePath(pluginsFilePath), []byte(pluginsYAML), 0644); err != nil {
		t.Fatalf("write plugins yaml: %v", err)
	}

	plugins, err := loadPlugins()
	if err != nil {
		t.Fatalf("loadPlugins: %v", err)
	}
	if err := savePlugins(plugins); err != nil {
		t.Fatalf("savePlugins: %v", err)
	}
	content, err := os.ReadFile(resolvePath(pluginsFilePath))
	if err != nil {
		t.Fatalf("read plugins yaml: %v", err)
	}
	for _, want := range []string{"id: config-1", "title: Config Title", "description: Config Description", "component: Input", "options:"} {
		if !strings.Contains(string(content), want) {
			t.Fatalf("expected saved plugins to contain %q, got:\n%s", want, string(content))
		}
	}
}

func TestParseSubscriptionProxiesTreatsShareLinksAsPluginInput(t *testing.T) {
	proxies, err := parseSubscriptionProxies("vmess://example\nvless://example-2", "Http")
	if err != nil {
		t.Fatalf("parseSubscriptionProxies: %v", err)
	}
	if len(proxies) != 1 {
		t.Fatalf("expected 1 proxy placeholder, got %d", len(proxies))
	}
	if proxies[0]["base64"] == nil {
		t.Fatalf("expected base64 placeholder, got %+v", proxies[0])
	}
}

func TestDoUpdateSubscriptionHTTPConvertsShareLinksWithoutPlugin(t *testing.T) {
	previousBasePath := Env.BasePath
	previousOS := Env.OS
	Env.BasePath = t.TempDir()
	Env.OS = "linux"
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
		Env.OS = previousOS
	})

	seedTaskWorkerArtifacts(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ss://YWVzLTEyOC1nY206cGFzc3dvcmRAZXhhbXBsZS5jb206ODM4OA==#ss-node"))
	}))
	defer server.Close()

	worker := (&App{}).taskWorker()
	subscribe := &subscriptionConfig{
		ID:               "sub-share-link",
		Name:             "Share Link Subscription",
		Type:             "Http",
		URL:              server.URL,
		Path:             "data/subscribes/sub-share-link.json",
		RequestMethod:    "GET",
		RequestTimeout:   15,
		RequestProxyMode: "none",
		Header: subscriptionHeaderConfig{
			Request:  map[string]string{},
			Response: map[string]string{},
		},
	}

	if err := worker.doUpdateSubscription(subscribe, backendNetworkSettings{RequestProxyMode: "none"}); err != nil {
		t.Fatalf("doUpdateSubscription: %v", err)
	}

	if len(subscribe.Proxies) != 1 {
		t.Fatalf("expected 1 proxy after share-link conversion, got %d", len(subscribe.Proxies))
	}
	if subscribe.Proxies[0].Tag != "ss-node" {
		t.Fatalf("unexpected proxy tag: %s", subscribe.Proxies[0].Tag)
	}
	if subscribe.Proxies[0].Type != "shadowsocks" {
		t.Fatalf("unexpected proxy type: %s", subscribe.Proxies[0].Type)
	}
}

func TestDoUpdateSubscriptionManualPurePath(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	worker := (&App{}).taskWorker()
	subscribe := &subscriptionConfig{
		ID:              "sub-1",
		Name:            "Manual Subscription",
		Type:            "Manual",
		Path:            "data/subscribes/sub-1.json",
		Include:         "us|jp",
		ExcludeProtocol: "reject",
		ProxyPrefix:     "PRE-",
		Script:          defaultSubscribeScript,
	}

	if err := os.MkdirAll(resolvePath("data/subscribes"), 0755); err != nil {
		t.Fatalf("mkdir subscribes: %v", err)
	}
	payload := `[{"tag":"us-a","type":"vmess"},{"tag":"jp-b","type":"trojan"},{"tag":"block","type":"reject"}]`
	if err := os.WriteFile(resolvePath(subscribe.Path), []byte(payload), 0644); err != nil {
		t.Fatalf("write subscription file: %v", err)
	}

	if err := worker.doUpdateSubscription(subscribe, backendNetworkSettings{RequestProxyMode: "none"}); err != nil {
		t.Fatalf("doUpdateSubscription: %v", err)
	}

	if subscribe.UpdateTime == 0 {
		t.Fatal("expected UpdateTime to be set")
	}
	if len(subscribe.Proxies) != 3 {
		t.Fatalf("expected 3 unfiltered manual proxies, got %d", len(subscribe.Proxies))
	}
	if subscribe.Proxies[0].Tag != "us-a" {
		t.Fatalf("unexpected first proxy tag: %s", subscribe.Proxies[0].Tag)
	}
}

func TestDoUpdateSubscriptionHTTPFollowsRedirect(t *testing.T) {
	previousBasePath := Env.BasePath
	previousOS := Env.OS
	Env.BasePath = t.TempDir()
	Env.OS = "linux"
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
		Env.OS = previousOS
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/final", http.StatusFound)
		case "/final":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"outbounds":[{"tag":"node-a","type":"vmess"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	worker := (&App{}).taskWorker()
	subscribe := &subscriptionConfig{
		ID:               "sub-redirect",
		Name:             "Redirect Subscription",
		Type:             "Http",
		URL:              server.URL + "/redirect",
		Path:             "data/subscribes/sub-redirect.json",
		RequestMethod:    "GET",
		RequestTimeout:   15,
		RequestProxyMode: "none",
		Header: subscriptionHeaderConfig{
			Request:  map[string]string{},
			Response: map[string]string{},
		},
	}

	if err := worker.doUpdateSubscription(subscribe, backendNetworkSettings{RequestProxyMode: "none"}); err != nil {
		t.Fatalf("doUpdateSubscription: %v", err)
	}
	if len(subscribe.Proxies) != 1 {
		t.Fatalf("expected 1 proxy after redirect follow, got %d", len(subscribe.Proxies))
	}
	if subscribe.Proxies[0].Tag != "node-a" {
		t.Fatalf("unexpected proxy tag: %s", subscribe.Proxies[0].Tag)
	}
}

func TestDoUpdateSubscriptionHTTPDecryptsEncryptedPayload(t *testing.T) {
	previousBasePath := Env.BasePath
	previousOS := Env.OS
	Env.BasePath = t.TempDir()
	Env.OS = "linux"
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
		Env.OS = previousOS
	})

	encrypted := encryptSubscriptionPayload(
		"correct-password",
		`{"outbounds":[{"tag":"node-a","type":"vmess"}]}`,
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Encryption", "true")
		_, _ = w.Write([]byte(encrypted))
	}))
	defer server.Close()

	worker := (&App{}).taskWorker()
	subscribe := &subscriptionConfig{
		ID:               "sub-encrypted",
		Name:             "Encrypted Subscription",
		Type:             "Http",
		URL:              server.URL,
		Path:             "data/subscribes/sub-encrypted.json",
		DecryptPassword:  "correct-password",
		RequestMethod:    "GET",
		RequestTimeout:   15,
		RequestProxyMode: "none",
		Header: subscriptionHeaderConfig{
			Request:  map[string]string{},
			Response: map[string]string{},
		},
	}

	if err := worker.doUpdateSubscription(subscribe, backendNetworkSettings{RequestProxyMode: "none"}); err != nil {
		t.Fatalf("doUpdateSubscription: %v", err)
	}
	if len(subscribe.Proxies) != 1 {
		t.Fatalf("expected 1 proxy after decrypt, got %d", len(subscribe.Proxies))
	}
	if subscribe.Proxies[0].Tag != "node-a" {
		t.Fatalf("unexpected proxy tag: %s", subscribe.Proxies[0].Tag)
	}
}

func TestValidateBackendTaskSupportRejectsPluginKernelProxyMode(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	if err := os.MkdirAll(resolvePath("data"), 0755); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.WriteFile(resolvePath("data/user.yaml"), []byte("requestProxyMode: kernel\n"), 0644); err != nil {
		t.Fatalf("write user settings: %v", err)
	}

	worker := (&App{}).taskWorker()
	err := worker.validateBackendTaskSupport(scheduledTaskConfig{Type: "update::plugin"})
	if err == nil {
		t.Fatal("expected kernel proxy mode to be rejected for backend plugin updates")
	}
}

func TestRunAllSubscriptionsAndSyncOutboundRefsTask(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	if err := os.MkdirAll(resolvePath("data/subscribes"), 0755); err != nil {
		t.Fatalf("mkdir subscribes: %v", err)
	}
	if err := os.WriteFile(resolvePath("data/user.yaml"), []byte("kernel:\n  profile: profile-1\nrequestProxyMode: none\n"), 0644); err != nil {
		t.Fatalf("write user settings: %v", err)
	}
	if err := os.WriteFile(resolvePath("data/subscribes/sub-1.json"), []byte(`[{"tag":"node-a","type":"vmess"}]`), 0644); err != nil {
		t.Fatalf("write subscription file: %v", err)
	}
	if err := saveSubscriptions([]subscriptionConfig{{
		ID:     "sub-1",
		Name:   "Sub 1",
		Type:   "Manual",
		Path:   "data/subscribes/sub-1.json",
		Script: defaultSubscribeScript,
	}}); err != nil {
		t.Fatalf("saveSubscriptions: %v", err)
	}

	profilesYAML := `- id: profile-1
  outbounds:
    - id: outbound-select
      tag: Select
      type: selector
      outbounds:
        - id: stale-sub
          tag: stale-sub
          type: Subscription
    - id: outbound-urltest
      tag: Auto
      type: urltest
      outbounds: []
- id: profile-2
  outbounds:
    - id: outbound-select
      tag: Other Select
      type: selector
      outbounds:
        - id: stale-sub
          tag: stale-sub
          type: Subscription
`
	if err := os.WriteFile(resolvePath("data/profiles.yaml"), []byte(profilesYAML), 0644); err != nil {
		t.Fatalf("write profiles yaml: %v", err)
	}

	worker := (&App{}).taskWorker()
	result, err := worker.runGoTask(scheduledTaskConfig{Type: "update::all::subscription::sync-outbound-refs"})
	if err != nil {
		t.Fatalf("runGoTask: %v", err)
	}
	if len(result) != 2 {
		t.Fatalf("expected update and sync results, got %d", len(result))
	}

	profiles, err := loadProfiles()
	if err != nil {
		t.Fatalf("loadProfiles: %v", err)
	}
	firstSelect := profiles[0].Outbounds[0].Outbounds
	firstAuto := profiles[0].Outbounds[1].Outbounds
	secondSelect := profiles[1].Outbounds[0].Outbounds
	if len(firstSelect) != 1 || firstSelect[0].ID != "sub-1" || firstSelect[0].Type != "Subscription" {
		t.Fatalf("unexpected current profile select refs: %+v", firstSelect)
	}
	if len(firstAuto) != 1 || firstAuto[0].ID != "sub-1" || firstAuto[0].Type != "Subscription" {
		t.Fatalf("unexpected current profile auto refs: %+v", firstAuto)
	}
	if len(secondSelect) != 0 {
		t.Fatalf("expected stale refs removed from second profile, got %+v", secondSelect)
	}
}

func TestDoUpdatePluginHTTPWritesPluginFile(t *testing.T) {
	previousBasePath := Env.BasePath
	Env.BasePath = t.TempDir()
	t.Cleanup(func() {
		Env.BasePath = previousBasePath
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("export const onRun = () => 'ok'\n"))
	}))
	defer server.Close()

	worker := (&App{}).taskWorker()
	plugins := []pluginConfig{
		{
			ID:      "custom-http-plugin",
			Name:    "HTTP Plugin",
			Type:    "Http",
			URL:     server.URL,
			Path:    "data/plugins/http-plugin.js",
			Version: "v1.0.0",
		},
	}

	if err := savePlugins(plugins); err != nil {
		t.Fatal(err)
	}
	if _, err := worker.updatePluginByID(plugins[0].ID); err != nil {
		t.Fatalf("doUpdatePlugin: %v", err)
	}

	content, err := os.ReadFile(resolvePath(plugins[0].Path))
	if err != nil {
		t.Fatalf("expected plugin file to be written: %v", err)
	}
	if string(content) == "" {
		t.Fatal("expected plugin file content to be non-empty")
	}
}

func TestRulesetTasksFollowRedirects(t *testing.T) {
	backendFixtureBase(t)
	const content = `{"version":3,"rules":[]}`
	binary := fixtureSRS(t)
	seedSRSReader(t, "exit 0")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/binary" {
			_, _ = w.Write([]byte(binary))
			return
		}
		if r.URL.Path == "/latest" {
			http.Redirect(w, r, "/"+r.URL.RawQuery, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(content))
	}))
	defer server.Close()
	for _, format := range []string{"binary", "source"} {
		rule := rulesetConfig{ID: "demo", Type: "Http", Format: format, URL: server.URL + "/latest?" + format, Path: "data/" + format}
		if err := saveRulesets([]rulesetConfig{rule}); err != nil {
			t.Fatal(err)
		}
		if _, err := NewApp().taskWorker().updateRulesetByID(rule.ID); err != nil {
			t.Fatal(err)
		}
		if body := backendFixtureRead(t, rule.Path); (format == "binary" && body != binary) || (format == "source" && !strings.Contains(body, "rules")) {
			t.Fatal("did not install redirected response")
		}
	}
}

func TestLocalScheduleClaimIsExclusiveAcrossClients(t *testing.T) {
	backendFixtureBase(t)
	const spec = "* * * * * *"
	backendFixtureWrite(t, scheduledTasksFilePath, "- id: local\n  cron: '* * * * * *'\n")
	w := NewApp().taskWorker()
	results := make(chan bool, 8)
	for range cap(results) {
		go func() {
			ok, err := w.claimLocalTask("local", spec, 1000)
			if err != nil {
				t.Error(err)
			}
			results <- ok
		}()
	}
	granted := 0
	for range cap(results) {
		if <-results {
			granted++
		}
	}
	if granted != 1 {
		t.Fatalf("granted %d copies", granted)
	}
	if ok, err := w.claimLocalTask("local", spec, 2000); !ok || err != nil {
		t.Fatalf("next occurrence: %v %v", ok, err)
	}
	w.managedTaskIDs = []string{"local"}
	if ok, err := w.claimLocalTask("local", spec, 3000); ok || err != nil {
		t.Fatalf("backend-owned task: %v %v", ok, err)
	}
}

func TestManualNativeTaskDoesNotRequireNode(t *testing.T) {
	backendFixtureBase(t)
	t.Setenv("PATH", "")
	t.Setenv("GUI_FOR_CORES_NODE_PATH", "")
	backendFixtureWrite(t, scheduledTasksFilePath, "- id: r\n  type: update::all::ruleset\n  cron: '0 0 0 29 2 *'\n")
	app := NewApp()
	if err := app.StartScheduledTaskWorker(); err != nil {
		t.Fatal(err)
	}
	defer app.StopScheduledTaskWorker()
	if result := app.RunScheduledTaskWorker("r"); !result.Flag {
		t.Fatal(result.Data)
	}
}

func TestWorkerUsesYAMLAndConfiguredNetwork(t *testing.T) {
	backendFixtureBase(t)
	seedTaskWorkerArtifacts(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			http.Redirect(w, r, "/config", http.StatusFound)
		case "/config":
			w.Write([]byte("items:\n  - first\n"))
		default:
			http.Error(w, "missing", 404)
		}
	}))
	defer server.Close()
	backendFixtureWrite(t, "data/user.yaml", "requestProxyMode: custom\ncustomProxy: "+server.URL+"\n")
	backendFixtureWrite(t, "data/previous.txt", "preserved")
	worker := NewApp().taskWorker()
	defer worker.stop()
	script := `
const response = await Plugins.HttpGet("http://fixture.invalid/latest")
const value = Plugins.YAML.parse(response.body)
const name = Plugins.YAML.parse(Plugins.YAML.stringify(value)).items[0]
try {await Plugins.Download("http://fixture.invalid/missing", "data/previous.txt"); throw new Error("download should fail")}
catch (error) {if (!String(error).includes("404")) throw error}
return name
`
	result, err := worker.call("task.run", map[string]any{"task": scheduledTaskConfig{Type: "run::script", Script: script}}, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var records []scheduledTaskWorkerResultItem
	if err := json.Unmarshal(result, &records); err != nil || len(records) != 1 || !records[0].OK || records[0].Result != "first" {
		t.Fatalf("unexpected result %s (%v)", result, err)
	}
	if data := backendFixtureRead(t, "data/previous.txt"); data != "preserved" {
		t.Fatal(data)
	}
}

func TestPluginUpgradeCommitsOnlyAfterRedirectedDownload(t *testing.T) {
	backendFixtureBase(t)
	var fail atomic.Bool
	fail.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			http.Redirect(w, r, "/asset", 302)
			return
		}
		if fail.Load() {
			http.Error(w, "unavailable", 503)
			return
		}
		w.Write([]byte("new"))
	}))
	defer server.Close()
	installed := pluginConfig{ID: "plugin-one", Type: "Http", Path: "data/plugins/one.js", Version: "1.0", Status: 2, Name: "One"}
	items := []pluginConfig{installed}
	hub := installed
	hub.URL = server.URL + "/latest"
	hub.Version = "2.0"
	hub.Path = "data/unwanted.js"
	hub.Status = 0
	hub.Configuration = []pluginConfigurationConfig{{Key: "number", Value: float64(5)}}
	raw, err := json.Marshal([]pluginConfig{hub})
	if err != nil {
		t.Fatal(err)
	}
	backendFixtureWrite(t, pluginHubFilePath, string(raw))
	backendFixtureWrite(t, installed.Path, "old")
	backendFixtureWrite(t, "data/user.yaml", "pluginSettings:\n  plugin-one:\n    number: 9\n")
	if err := savePlugins(items); err != nil {
		t.Fatal(err)
	}
	worker := NewApp().taskWorker()
	if _, err := worker.updatePluginByID(installed.ID); err == nil {
		t.Fatal("expected HTTP error")
	}
	items, err = loadPlugins()
	if err != nil || len(items) != 1 {
		t.Fatalf("reload plugins: %v %v", items, err)
	}
	if items[0].Version != "1.0" || backendFixtureRead(t, installed.Path) != "old" {
		t.Fatal("failed upgrade changed installed plugin")
	}
	fail.Store(false)
	if _, err := worker.updatePluginByID(installed.ID); err != nil {
		t.Fatal(err)
	}
	items, err = loadPlugins()
	if err != nil || len(items) != 1 {
		t.Fatalf("reload plugins: %v %v", items, err)
	}
	if items[0].Path != installed.Path || items[0].Status != 2 || items[0].Version != "2.0" || backendFixtureRead(t, installed.Path) != "new" {
		t.Fatal(items[0])
	}
	if !strings.Contains(backendFixtureRead(t, "data/user.yaml"), "number: 9") {
		t.Fatal("integer override was lost")
	}
}
