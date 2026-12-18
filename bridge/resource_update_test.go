package bridge

import (
	"os"
	"strings"
	"testing"
)

func TestResourceUpdateChecksBothRevisions(t *testing.T) {
	backendFixtureBase(t)
	app := NewApp()
	const path = "data/plugins/p.js"
	const before = "- id: p\n  type: Http\n  path: " + path + "\n"
	const after = before + "  version: 2\n"
	backendFixtureWrite(t, pluginsFilePath, before)
	backendFixtureWrite(t, path, "v1")
	opts := IOOptions{Mode: Text, ExpectedSHA256: digestBytes([]byte("v1")), ExpectedRevisions: map[string]string{pluginsFilePath: digestBytes([]byte(before))},
		Related: []RelatedConfigFile{{Path: pluginsFilePath, Content: after}}}
	backendFixtureWrite(t, pluginsFilePath, before+"  name: changed\n")
	if app.WriteFile(path, "v2", opts).Flag || backendFixtureRead(t, path) != "v1" {
		t.Fatal("accepted stale plugin metadata")
	}
	backendFixtureWrite(t, pluginsFilePath, before)
	backendFixtureWrite(t, path, "concurrent")
	if app.WriteFile(path, "v2", opts).Flag || backendFixtureRead(t, pluginsFilePath) != before {
		t.Fatal("accepted stale source")
	}
	backendFixtureWrite(t, path, "v1")
	if res := app.WriteFile(path, "v2", opts); !res.Flag {
		t.Fatal(res.Data)
	}
	if backendFixtureRead(t, path) != "v2" || backendFixtureRead(t, pluginsFilePath) != after {
		t.Fatal("inconsistent resource")
	}
}

func TestBinaryRulesetRejectsChangedStage(t *testing.T) {
	backendFixtureBase(t)
	const path = "data/rulesets/r.srs"
	binary := fixtureSRS(t)
	seedSRSReader(t, "exit 0")
	const metadata = "- id: r\n  type: Http\n  format: binary\n  path: " + path + "\n"
	const next = metadata + "  updateTime: 1000\n"
	stage := strings.Repeat("a", 64)
	backendFixtureWrite(t, path, "initial")
	backendFixtureWrite(t, rulesetsFilePath, metadata)
	opts := IOOptions{Mode: Text, ExpectedSHA256: digestBytes([]byte("initial")), ExpectedRevisions: map[string]string{rulesetsFilePath: digestBytes([]byte(metadata))},
		Related: []RelatedConfigFile{{Path: rulesetsFilePath, Content: next}}, SourceStage: stage, SourceDigest: digestBytes([]byte(binary))}
	staged := path + ".update-" + stage
	app := NewApp()
	backendFixtureWrite(t, staged, "changed")
	if app.WriteFile(path, "", opts).Flag || backendFixtureRead(t, path) != "initial" || backendFixtureRead(t, rulesetsFilePath) != metadata {
		t.Fatal("accepted changed stage")
	}
	backendFixtureWrite(t, staged, binary)
	if res := app.WriteFile(path, "", opts); !res.Flag {
		t.Fatal(res.Data)
	}
	if backendFixtureRead(t, path) != binary || backendFixtureRead(t, rulesetsFilePath) != next {
		t.Fatal("inconsistent ruleset")
	}
}

func TestReleaseChecksAllLocalSourcesAndDigest(t *testing.T) {
	backendFixtureBase(t)
	const path = "data/plugins/source.js"
	digest := digestBytes([]byte("original"))
	backendFixtureWrite(t, path, "original")
	backendFixtureWrite(t, pluginsFilePath, "[]")
	backendFixtureWrite(t, subscribesFilePath, "- id: reader\n  type: File\n  url: data/local/../plugins/source.js\n")
	if err := releaseResourceCache(path, digest, ""); err != nil || backendFixtureRead(t, path) != "original" {
		t.Fatal("removed a shared resource", err)
	}
	backendFixtureWrite(t, subscribesFilePath, "[]")
	backendFixtureWrite(t, path, "local")
	if err := releaseResourceCache(path, digest, ""); err == nil || backendFixtureRead(t, path) != "local" {
		t.Fatal("removed a modified resource")
	}
	backendFixtureWrite(t, path, "original")
	if err := releaseResourceCache(path, digest, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(resolvePath(path)); !os.IsNotExist(err) {
		t.Fatal("unreferenced generated file remains")
	}
}

func TestReleasePreservesRemovedLocalSourceAlias(t *testing.T) {
	backendFixtureBase(t)
	const cache = "data/rulesets/cache.json"
	const source = "data/original.json"
	backendFixtureWrite(t, cache, "user source")
	if err := os.Symlink(resolvePath(cache), resolvePath(source)); err != nil {
		t.Fatal(err)
	}
	if err := releaseResourceCache(cache, "", source); err != nil {
		t.Fatal(err)
	}
	if got := backendFixtureRead(t, source); got != "user source" {
		t.Fatal("removed a local file behind the source alias")
	}
}

func TestSubscriptionWritesProtectOtherResourceSources(t *testing.T) {
	req := batchFixture(t)
	const path = "data/subscribes/a.json"
	backendFixtureWrite(t, rulesetsFilePath, "- id: reader\n  type: File\n  url: data/subscribes/../subscribes/a.json\n  path: data/rulesets/input.json\n")
	if res := commitSubscriptionBatch(req); res.OK {
		t.Fatal("batch accepted another resource's source as a destination")
	}
	records, err := loadSubscriptions()
	if err != nil {
		t.Fatal(err)
	}
	if err := saveSubscriptionUpdates(records, []preparedSubscriptionUpdate{
		{WriteCache: true, CachePath: resolvePath(path), Cache: []byte("[]")},
	}); err == nil {
		t.Fatal("scheduled refresh wrote to another resource's source")
	}
	opts := IOOptions{Mode: Text, ExpectedSHA256: req.Revision,
		ExpectedRevisions: map[string]string{path: "missing"},
		Related:           []RelatedConfigFile{{Path: path, Content: "[]"}}}
	if NewApp().WriteFile(subscribesFilePath, testBatchMetadata, opts).Flag {
		t.Fatal("editor wrote to another resource's source")
	}
	if _, err := os.Stat(resolvePath(path)); !os.IsNotExist(err) || backendFixtureRead(t, subscribesFilePath) != testBatchMetadata {
		t.Fatal("failed writes changed local data")
	}
}
