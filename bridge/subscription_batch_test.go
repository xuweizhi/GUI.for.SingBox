package bridge

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const testBatchMetadata = `- id: a
  type: Http
  upload: 42
  futureSetting: retained
  path: data/subscribes/a.json
- id: b
  type: File
  url: data/local/b.json
  path: data/local/b.json
- id: c
  type: Manual
  path: data/local/c.json
  futureSetting: keep
`

func batchFixture(t *testing.T) subscriptionBatchRequest {
	t.Helper()
	backendFixtureBase(t)
	backendFixtureWrite(t, subscribesFilePath, testBatchMetadata)
	backendFixtureWrite(t, "data/local/b.json", "[]")
	cache := `[{"type":"trojan","tag":"HK01"}]`
	item := func(id string) subscriptionBatchItem {
		return subscriptionBatchItem{ID: id, Previous: "missing", Target: "missing", Cache: &cache, Fields: map[string]any{
			"updateTime": 123, "proxies": []map[string]string{{"id": "n", "type": "trojan", "tag": "HK01"}},
		}}
	}
	a, b := item("a"), item("b")
	b.Source = digestBytes([]byte("[]"))
	b.Previous = b.Source
	return subscriptionBatchRequest{BatchID: "batch", Revision: digestBytes([]byte(testBatchMetadata)), Items: []subscriptionBatchItem{a, b}}
}

func TestCommitSubscriptionBatch(t *testing.T) {
	req := batchFixture(t)
	payload, _ := json.Marshal(req)
	result, err := NewApp().dispatchRPCCall(rpcRequest{Method: "CommitSubscriptionBatch", Args: []json.RawMessage{payload}})
	if err != nil {
		t.Fatal(err)
	}
	got := result.(subscriptionBatchResult)
	raw := backendFixtureRead(t, subscribesFilePath)
	if !got.OK || got.Revision != digestBytes([]byte(raw)) || len(got.Diffs["a"].Added) != 1 {
		t.Fatalf("bad response %+v", got)
	}
	var saved []map[string]any
	if err := yaml.Unmarshal([]byte(raw), &saved); err != nil {
		t.Fatal(err)
	}
	if saved[0]["upload"] != 42 || saved[0]["futureSetting"] != "retained" || saved[2]["futureSetting"] != "keep" {
		t.Fatal("unrelated metadata changed")
	}
	processed := processedSubscriptionPath("b", "data/local/b.json")
	if saved[1]["path"] != processed || backendFixtureRead(t, processed) != *req.Items[1].Cache || backendFixtureRead(t, "data/local/b.json") != "[]" {
		t.Fatal("file source was replaced")
	}
	if again := commitSubscriptionBatch(req); again.Code != "conflict" {
		t.Fatal(again)
	}
}

func TestCommitSubscriptionBatchCancelledAtWriteBoundary(t *testing.T) {
	req := batchFixture(t)
	calls := 0
	dataMutationMu.Lock()
	result := commitSubscriptionBatchLocked(req, func() bool {
		calls++
		return false
	})
	dataMutationMu.Unlock()
	if result.OK || result.Code != "conflict" || calls != 1 {
		t.Fatalf("commit guard was skipped: result=%+v calls=%d", result, calls)
	}
	if backendFixtureRead(t, subscribesFilePath) != testBatchMetadata || backendFixtureRead(t, "data/local/b.json") != "[]" {
		t.Fatal("cancelled batch modified its inputs")
	}
	for _, path := range []string{"data/subscribes/a.json", processedSubscriptionPath("b", "data/local/b.json")} {
		if _, err := os.Stat(resolvePath(path)); !os.IsNotExist(err) {
			t.Fatalf("unexpected cache after cancellation: %s", path)
		}
	}
}

func TestCommitSubscriptionBatchRejectsStaleOrInvalid(t *testing.T) {
	for name, mutate := range map[string]func(*testing.T, *subscriptionBatchRequest){
		"empty patch": func(t *testing.T, r *subscriptionBatchRequest) { r.Items[1].Fields = nil },
		"wrong identity": func(t *testing.T, r *subscriptionBatchRequest) {
			r.Items[1].Fields["proxies"] = []map[string]string{{"id": "x", "tag": "other", "type": "trojan"}}
		},
		"unknown":      func(t *testing.T, r *subscriptionBatchRequest) { r.Items[1].ID = "unknown" },
		"manual":       func(t *testing.T, r *subscriptionBatchRequest) { r.Items[1].ID = "c" },
		"duplicate":    func(t *testing.T, r *subscriptionBatchRequest) { r.Items[1].ID = "a" },
		"settings":     func(t *testing.T, r *subscriptionBatchRequest) { r.Items[1].Fields["path"] = "data/user.yaml" },
		"stale cache":  func(t *testing.T, r *subscriptionBatchRequest) { r.Items[1].Previous = "missing" },
		"stale source": func(t *testing.T, r *subscriptionBatchRequest) { r.Items[1].Source = "bad" },
		"stale destination": func(t *testing.T, r *subscriptionBatchRequest) {
			backendFixtureWrite(t, processedSubscriptionPath("b", "data/local/b.json"), "[]")
		},
		"bad cache": func(t *testing.T, r *subscriptionBatchRequest) { v := "[]"; r.Items[1].Cache = &v },
		"shared": func(t *testing.T, r *subscriptionBatchRequest) {
			v := testBatchMetadata + "- id: other\n  path: data/subscribes/a.json\n"
			backendFixtureWrite(t, subscribesFilePath, v)
			r.Revision = digestBytes([]byte(v))
		},
	} {
		t.Run(name, func(t *testing.T) {
			req := batchFixture(t)
			mutate(t, &req)
			if result := commitSubscriptionBatch(req); result.OK || result.Code == "" {
				t.Fatal(result)
			}
			if _, err := os.Stat(resolvePath("data/subscribes/a.json")); !os.IsNotExist(err) {
				t.Fatal("wrote first cache before validation")
			}
			if digestBytes([]byte(backendFixtureRead(t, subscribesFilePath))) != req.Revision {
				t.Fatal("changed metadata")
			}
		})
	}
}

func TestGroupSaveChecksDependencies(t *testing.T) {
	backendFixtureBase(t)
	backendFixtureWrite(t, "data/node-groups.yaml", "[]")
	result := NewApp().WriteFile(profilesFilePath, "[]", IOOptions{Mode: Text, ExpectedSHA256: "missing", ExpectedRevisions: map[string]string{"data/node-groups.yaml": "missing"}, Related: []RelatedConfigFile{{Path: "data/node-groups.yaml", Content: "new"}}})
	if result.Flag || backendFixtureRead(t, "data/node-groups.yaml") != "[]" {
		t.Fatal("overwrote stale groups")
	}
}

func TestBatchProbeNamesVerifyCatalogAndVersions(t *testing.T) {
	req := batchProbeRequest{Profile: "profile", Versions: map[string]string{"a": "v1", "b": "v2"}}
	subs := []subscriptionConfig{
		{ID: "a", LastDiff: &subscriptionDiff{Version: "v1", Added: []string{"new"}, Changed: []string{"changed"}, Renamed: []string{"renamed"}}},
		{ID: "b", LastDiff: &subscriptionDiff{Version: "v2", Added: []string{"new"}}},
	}
	config := `{"outbounds":[{"type":"trojan","tag":"left"},{"type":"trojan","tag":"right"},{"type":"direct","tag":"ignored"},{"type":"trojan","tag":"old"}]}`
	nodes := [][2]string{{"left", `["subscription","a","new"]`}, {"right", `["subscription","a","new"]`},
		{"right", `["subscription","a","new"]`}, {"ignored", `["subscription","a","changed"]`}, {"old", `["subscription","a","renamed"]`}}
	catalog, _ := json.Marshal(map[string]any{"configDigest": fmt.Sprintf("%x", md5.Sum([]byte(config))), "nodes": nodes, "profileId": req.Profile, "subscriptionVersions": map[string]string{"a": "v1", "b": "old"}})
	doc := generatedDocument{Text: config, Catalog: catalog}
	result, err := batchProbeNames(req, doc, subs)
	if err != nil || strings.Join(result.Names, ",") != "left,right" || result.Skipped != 1 || result.Unavailable != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	doc.Text += " "
	if _, err = batchProbeNames(req, doc, subs); err == nil {
		t.Fatal("accepted mismatched digest")
	}
}

func TestCommitSubscriptionBatchRollbackSecondWrite(t *testing.T) {
	req := batchFixture(t)
	const first = "data/subscribes/a.json"
	backendFixtureWrite(t, first, "[]")
	req.Items[0].Previous = digestBytes([]byte("[]"))
	req.Items[0].Target = req.Items[0].Previous
	// The destination fits NAME_MAX, but its atomic temp file name does not.
	longPath := "data/subscribes/" + strings.Repeat("b", 254)
	metadata := strings.ReplaceAll(testBatchMetadata, "data/local/b.json", longPath)
	metadata = strings.Replace(metadata, "type: File", "type: Http", 1)
	backendFixtureWrite(t, subscribesFilePath, metadata)
	req.Revision = digestBytes([]byte(metadata))
	req.Items[1].Previous = "missing"
	if got := commitSubscriptionBatch(req); got.Code != "save" {
		t.Fatalf("%+v", got)
	}
	if backendFixtureRead(t, first) != "[]" || backendFixtureRead(t, subscribesFilePath) != metadata {
		t.Fatal("partial batch")
	}
}

func TestBatchNoTransformationNeverWritesSource(t *testing.T) {
	req := batchFixture(t)
	item := req.Items[1]
	item.Cache = nil
	item.Fields["proxies"] = []any{}
	req.Items = []subscriptionBatchItem{item}
	if result := commitSubscriptionBatch(req); !result.OK || len(result.Diffs["b"].Added) != 0 {
		t.Fatal(result)
	}
	if backendFixtureRead(t, "data/local/b.json") != "[]" {
		t.Fatal("source modified")
	}
	if !rpcRequiresBackupLock("CommitSubscriptionBatch") {
		t.Fatal("commit not serialized with backups")
	}
}
