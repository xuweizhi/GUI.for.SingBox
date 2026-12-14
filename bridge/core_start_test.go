package bridge

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func testCoreRevisions(t *testing.T) map[string]string {
	t.Helper()
	revisions := map[string]string{}
	for _, path := range coreRevisionPaths {
		revision, err := fileRevision(resolvePath(path))
		if err != nil {
			t.Fatal(err)
		}
		revisions[path] = revision
	}
	return revisions
}

func assertStagedStartRejected(t *testing.T, app *App, revisions map[string]string, reason string) {
	t.Helper()
	prev := backendFixtureRead(t, headlessCoreConfigFilePath)
	catalog := backendFixtureRead(t, nodeIdentityPath)
	const config = `{"mode":"next"}`
	const op = "1-2-3-4"
	stage := headlessCoreConfigFilePath + ".staged-" + op
	backendFixtureWrite(t, stage, config)
	request := &coreStartCandidate{
		Operation: op,
		Catalog:   json.RawMessage(fmt.Sprintf(`{"profileId":"next","configDigest":"%x"}`, md5.Sum([]byte(config)))),
		Revisions: revisions,
	}
	launch := launchSettings()
	options := ExecOptions{PidFile: headlessCorePidFilePath, LogFile: headlessCoreLogFilePath, Candidate: request}
	res, err := app.startStagedCore(launch.Path, launch.Args, "", "", options)
	if res.Flag || err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("expected %q, got %v %v", reason, res, err)
	}
	if _, err := os.Stat(resolvePath(stage)); !os.IsNotExist(err) {
		t.Errorf("stage was not cleaned: %v", err)
	}
	if backendFixtureRead(t, headlessCoreConfigFilePath) != prev || backendFixtureRead(t, nodeIdentityPath) != catalog {
		t.Error("rejected start modified installed files")
	}
}

func TestStagedStartRejectsStaleOrUncertainSources(t *testing.T) {
	backendFixtureBase(t)
	if err := installRuntime([]byte(`{"mode":"old"}`), []byte("original")); err != nil {
		t.Fatal(err)
	}
	app := NewApp()
	assertStagedStartRejected(t, app, nil, "incomplete")
	for _, path := range coreRevisionPaths {
		revs := testCoreRevisions(t)
		backendFixtureWrite(t, path, "# editor changed this\n")
		assertStagedStartRejected(t, app, revs, "changed")
	}
	backendFixtureWrite(t, headlessCorePidFilePath, fmt.Sprint(os.Getpid()))
	assertStagedStartRejected(t, app, testCoreRevisions(t), "cannot confirm")
}

func TestStagedStartLeavesVerifiedCoreRunning(t *testing.T) {
	app, _, before := setupManagedTestCore(t)
	assertStagedStartRejected(t, app, testCoreRevisions(t), "already running")
	after, err := app.applySnapshot()
	if err != nil || after != before {
		t.Fatalf("process or config changed: %v %v", after, err)
	}
}
