package bridge

import (
	"os"
	"strings"
	"testing"
)

func TestEditorCannotRollbackConcurrentBatch(t *testing.T) {
	req := batchFixture(t)
	const path = "data/subscribes/a.json"
	editor := IOOptions{Mode: Text, ExpectedSHA256: req.Revision, ExpectedRevisions: map[string]string{path: "missing"}, Related: []RelatedConfigFile{{Path: path, Content: "editor"}}}
	result := commitSubscriptionBatch(req)
	if !result.OK {
		t.Fatal(result)
	}
	app := NewApp()
	if got := app.WriteFile(subscribesFilePath, testBatchMetadata, editor); got.Flag {
		t.Fatal("stale metadata accepted")
	}
	if got := backendFixtureRead(t, path); got != *req.Items[0].Cache {
		t.Fatal("other editor cache changed")
	}
	if digestBytes([]byte(backendFixtureRead(t, subscribesFilePath))) != result.Revision {
		t.Fatal("other editor metadata changed")
	}

	// If only the raw cache changed, the metadata guard alone cannot protect it.
	editor.ExpectedSHA256 = result.Revision
	if got := app.WriteFile(subscribesFilePath, testBatchMetadata, editor); got.Flag {
		t.Fatal("stale cache accepted")
	}
	if got := backendFixtureRead(t, path); got != *req.Items[0].Cache {
		t.Fatal("other editor cache changed")
	}
}

func TestSubscriptionTransaction(t *testing.T) {
	req := batchFixture(t)
	app := NewApp()
	const path = "data/subscribes/a.json"
	const other = "data/local/c.json"
	opts := IOOptions{Mode: Text, ExpectedSHA256: req.Revision,
		ExpectedRevisions: map[string]string{path: "missing", other: "missing", nodeGroupsMetadata: "missing"},
		Related:           []RelatedConfigFile{{Path: path, Content: "first"}, {Path: other, Content: "second"}, {Path: nodeGroupsMetadata, Content: "[]"}}}
	meta := testBatchMetadata + "\n"
	backendFixtureWrite(t, nodeGroupsMetadata, "concurrent")
	if app.WriteFile(subscribesFilePath, meta, opts).Flag {
		t.Fatal("stale groups")
	}
	if _, err := os.Stat(resolvePath(path)); !os.IsNotExist(err) {
		t.Fatal("wrote before validating")
	}
	opts.ExpectedRevisions[nodeGroupsMetadata] = digestBytes([]byte("concurrent"))
	if result := app.WriteFile(subscribesFilePath, meta, opts); !result.Flag {
		t.Fatal(result.Data)
	}
	for name, want := range map[string]string{path: "first", other: "second", nodeGroupsMetadata: "[]", subscribesFilePath: meta} {
		if got := backendFixtureRead(t, name); got != want {
			t.Errorf("%s changed: %q", name, got)
		}
	}
}

func TestSubscriptionTransactionRequiresRegisteredCachesAndVerifiedStaging(t *testing.T) {
	req := batchFixture(t)
	app := NewApp()
	const path = "data/subscribes/a.json"
	stage := strings.Repeat("a", 64)
	backendFixtureWrite(t, "data/.subscription-stage/"+stage, "payload")
	opts := IOOptions{Mode: Text, ExpectedSHA256: req.Revision, ExpectedRevisions: map[string]string{path: "missing"}, Related: []RelatedConfigFile{{Path: path, Stage: stage, Digest: digestBytes([]byte("other"))}}}
	if app.WriteFile(subscribesFilePath, testBatchMetadata, opts).Flag {
		t.Fatal("unverified stage")
	}
	opts.Related[0].Digest = digestBytes([]byte("payload"))
	if got := app.WriteFile(subscribesFilePath, testBatchMetadata, opts); !got.Flag || backendFixtureRead(t, path) != "payload" {
		t.Fatal(got)
	}
	opts.Related[0].Path = "data/subscribes/unregistered.json"
	opts.ExpectedRevisions = map[string]string{opts.Related[0].Path: "missing"}
	if app.WriteFile(subscribesFilePath, testBatchMetadata, opts).Flag {
		t.Fatal("unregistered cache")
	}
	opts.Related[0].Path = path
	opts.ExpectedRevisions = nil
	if app.WriteFile(subscribesFilePath, testBatchMetadata, opts).Flag {
		t.Fatal("unversioned cache")
	}
}

func TestCreateSubscriptionWithProfile(t *testing.T) {
	backendFixtureBase(t)
	const path = "data/subscribes/a.json"
	opts := IOOptions{Mode: Text, ExpectedSHA256: "missing", ExpectedRevisions: map[string]string{subscribesFilePath: "missing", path: "missing"}, Related: []RelatedConfigFile{{Path: subscribesFilePath, Content: testBatchMetadata}, {Path: path, Content: "[]"}}}
	if result := NewApp().WriteFile(profilesFilePath, "[]", opts); !result.Flag {
		t.Fatal(result.Data)
	}
	if backendFixtureRead(t, path) != "[]" || backendFixtureRead(t, subscribesFilePath) != testBatchMetadata {
		t.Fatal("missing related data")
	}
}

func TestSubscriptionCacheSharedWithAnotherSource(t *testing.T) {
	batchFixture(t)
	const path = "data/subscribes/a.json"
	const raw = testBatchMetadata + "- id: other\n  type: File\n  url: ./data/subscribes/a.json\n  path: data/local/other.json\n"
	backendFixtureWrite(t, subscribesFilePath, raw)
	opts := IOOptions{Mode: Text, ExpectedSHA256: digestBytes([]byte(raw)),
		ExpectedRevisions: map[string]string{path: "missing"},
		Related:           []RelatedConfigFile{{Path: path, Content: "[]"}}}
	if got := NewApp().WriteFile(subscribesFilePath, raw, opts); got.Flag {
		t.Fatal("overwrote a file source")
	}
	if _, err := os.Stat(resolvePath(path)); !os.IsNotExist(err) {
		t.Fatal("created shared cache")
	}
}

func TestSubscriptionStageCleanup(t *testing.T) {
	backendFixtureBase(t)
	stage := subscriptionStage + "/" + strings.Repeat("a", 64)
	backendFixtureWrite(t, stage, "payload")
	backendFixtureWrite(t, subscriptionStage+"/keep", "other")
	cleanupSubscriptionStage()
	if _, err := os.Stat(resolvePath(stage)); !os.IsNotExist(err) {
		t.Fatal("left obsolete stage")
	}
	if backendFixtureRead(t, subscriptionStage+"/keep") != "other" {
		t.Fatal("removed unrelated file")
	}
}

func TestDeletionChecksReadOnlyDependencies(t *testing.T) {
	backendFixtureBase(t)
	app := NewApp()
	backendFixtureWrite(t, profilesFilePath, "another page added a reference")
	for _, path := range []string{nodeGroupsMetadata, subscribesFilePath, rulesetsFilePath} {
		t.Run(path, func(t *testing.T) {
			const before = "- id: item\n"
			backendFixtureWrite(t, path, before)
			opts := IOOptions{Mode: Text, ExpectedSHA256: digestBytes([]byte(before)), ExpectedRevisions: map[string]string{profilesFilePath: "missing"}}
			if res := app.WriteFile(path, "[]", opts); res.Flag || !strings.Contains(res.Data, "changed") {
				t.Fatal("stale profile revision did not reject the deletion", res)
			}
			if got := backendFixtureRead(t, path); got != before {
				t.Fatalf("stale deletion wrote %q", got)
			}
			revision := backendFixtureRead(t, profilesFilePath)
			opts.ExpectedRevisions[profilesFilePath] = digestBytes([]byte(revision))
			if res := app.WriteFile(path, "[]", opts); !res.Flag {
				t.Fatal(res)
			}
			if got := backendFixtureRead(t, profilesFilePath); got != revision {
				t.Fatal("read dependency was overwritten")
			}
		})
	}
}
