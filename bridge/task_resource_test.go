package bridge

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScheduledResourceRechecksInputsAfterDownload(t *testing.T) {
	for _, tc := range []struct {
		name, metadata, kind, path, format, body string
		changeMetadata                           bool
	}{
		{"plugin", pluginsFilePath, "plugin", "data/plugins/p.js", "", "new code", false},
		{"source", rulesetsFilePath, "ruleset", "data/rulesets/r.json", "source", `{"version":1,"rules":[]}`, true},
		{"binary", rulesetsFilePath, "ruleset", "data/rulesets/r.srs", "binary", "new binary", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backendFixtureBase(t)
			worker := NewApp().taskWorker()
			waiting, release := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(waiting)
				<-release
				w.Write([]byte(tc.body))
			}))
			defer server.Close()
			meta := "- id: test\n  name: test\n  type: Http\n  format: " + tc.format + "\n  url: " + server.URL + "\n  path: " + tc.path + "\n"
			backendFixtureWrite(t, tc.metadata, meta)
			backendFixtureWrite(t, tc.path, "original")
			done := make(chan []scheduledTaskWorkerResultItem, 1)
			go func() {
				results, _ := worker.executeTask(scheduledTaskConfig{ID: "all", Type: "update::all::" + tc.kind})
				done <- results
			}()
			select {
			case <-waiting:
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("request did not start", <-done)
			}
			saved := make(chan FlagResult, 1)
			wantFile := "original"
			if tc.changeMetadata {
				meta += "  disabled: true\n"
			} else {
				wantFile = "edited"
			}
			go func() {
				result := worker.app.WriteFile("data/other.yaml", "[]", IOOptions{Mode: Text})
				if result.Flag {
					if tc.changeMetadata {
						result = worker.app.WriteFile(tc.metadata, meta, IOOptions{Mode: Text})
					} else {
						result = worker.app.WriteFile(tc.path, wantFile, IOOptions{Mode: Text})
					}
				}
				saved <- result
			}()
			select {
			case result := <-saved:
				close(release)
				if !result.Flag {
					t.Error(result.Data)
				}
			case <-time.After(2 * time.Second):
				close(release)
				<-saved
				t.Error("writing was blocked by the download")
			}
			result := <-done
			if len(result) != 1 || result[0].OK || !strings.Contains(result[0].Result, "changed") {
				t.Fatalf("stale result %v", result)
			}
			if backendFixtureRead(t, tc.path) != wantFile || backendFixtureRead(t, tc.metadata) != meta {
				t.Error("stale response changed the resource")
			}
			if stages, err := filepath.Glob(resolvePath(tc.path) + ".update-*"); err != nil || len(stages) > 0 {
				t.Errorf("leaked stages %v %v", stages, err)
			}
		})
	}
}

func TestScheduledPluginHonorsOtherResourceSources(t *testing.T) {
	backendFixtureBase(t)
	const path = "data/plugins/mine.js"
	const code = "export const run = () => true"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(code))
	}))
	defer server.Close()
	worker := NewApp().taskWorker()
	backendFixtureWrite(t, path, "v1")
	backendFixtureWrite(t, pluginsFilePath, "- id: mine\n  type: Http\n  url: "+server.URL+"\n  path: "+path+"\n  managedDigest: "+digestBytes([]byte("v1"))+"\n")
	backendFixtureWrite(t, rulesetsFilePath, "- id: input\n  type: File\n  url: "+path+"\n  path: data/rulesets/r.json\n")
	if _, err := worker.updatePluginByID("mine"); err == nil || backendFixtureRead(t, path) != "v1" {
		t.Fatal("overwrote another resource's source")
	}
	backendFixtureWrite(t, rulesetsFilePath, "[]")
	if _, err := worker.updatePluginByID("mine"); err != nil {
		t.Fatal(err)
	}
	plugins, err := loadPlugins()
	if err != nil || len(plugins) != 1 || plugins[0].Extra["managedDigest"] != digestBytes([]byte(code)) || backendFixtureRead(t, path) != code {
		t.Fatal("managed plugin and digest not updated together", plugins, err)
	}
}
