package bridge

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

func setupManagedTestCore(t *testing.T) (*App, []byte, coreApplySnapshot) {
	t.Helper()
	backendFixtureBase(t)
	old := Config
	Config = &AppConfig{Kernel: KernelSettings{Branch: "main", Profile: "p"}}
	t.Cleanup(func() { Config = old })
	launch := launchSettings()
	if out, err := exec.Command("go", "build", "-o", resolvePath(launch.Path), "./testdata/applycore").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	config := []byte(fmt.Sprintf(`{"mode":"test","experimental":{"clash_api":{"external_controller":%q}}}`, addr))
	if err := installRuntime(config, []byte("catalog")); err != nil {
		t.Fatal(err)
	}
	app := NewApp()
	pid, err := app.launchReady(launch, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		coreStartMu.Lock()
		if app.coreProcess != nil {
			pid = app.coreProcess.Pid
		}
		coreStartMu.Unlock()
		_ = app.stopOwnedCore(pid, 2)
	})
	snap, err := app.applySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	return app, config, snap
}

func TestRecoveryRequiresCatalogWithRunningCore(t *testing.T) {
	_, cfg, snap := setupManagedTestCore(t)
	old := []byte("{}")
	before := snap
	before.Active = digestBytes(old)
	r := applyRecord{Config: old, Catalog: []byte("previous"), Previous: before, Candidate: digestBytes(cfg), CandidateCatalog: digestBytes([]byte("catalog"))}
	if err := r.persist("installed"); err != nil {
		t.Fatal(err)
	}
	backendFixtureWrite(t, nodeIdentityPath, "different")
	if r.verifyRuntime() == nil {
		t.Fatal("fixture needs mismatched catalog")
	}
	restart := NewApp()
	handled, err := restart.recoverCoreState()
	if !handled || err == nil || checkCoreRecovery() == nil {
		t.Errorf("mismatch not blocked, handled=%v error=%v journal gone=%v", handled, err, checkCoreRecovery() == nil)
	}
}

func TestCoreUncertaintyDuringRestore(t *testing.T) {
	backendFixtureBase(t)
	// Simulate unverified process ownership with a stale PID belonging to this test.
	// Never signal the test process. The fixture contains no core executable.
	src := []byte(`{"marker":"original"}`)
	next := []byte(`{"marker":"replacement"}`)
	launch := launchSettings()
	if err := installRuntime(next, nil); err != nil {
		t.Fatal(err)
	}
	r := applyRecord{Config: src, Previous: coreApplySnapshot{Runtime: launch.digest(), Active: digestBytes(src)}, Candidate: digestBytes(next), CandidateCatalog: digestBytes(nil)}
	if err := r.persist("installed"); err != nil {
		t.Fatal(err)
	}
	backendFixtureWrite(t, headlessCorePidFilePath, fmt.Sprint(os.Getpid()))
	if !uncertainProcess() {
		t.Fatal("fixture needs uncertain pid")
	}
	// no executable supplied
	_, err := NewApp().recoverCoreState()
	if got := backendFixtureRead(t, headlessCoreConfigFilePath); got != string(next) {
		t.Errorf("overwrote current config despite unresolved pid: got=%s err=%v", got, err)
	}
}

func TestAutomaticApplyAfterPreservedMtime(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/rule.json"
	if err := os.WriteFile(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Truncate(time.Second)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	bin := dir + "/core-fixture"
	if err := os.WriteFile(bin, []byte("fixed"), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot := snapshotRuntimeFiles(bin, dir, []byte(`{"route":{"rule_set":[{"type":"local","path":"rule.json"}]}}`))
	if err := os.WriteFile(path, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	if snapshot.unchanged() {
		t.Error("different file contents classified unchanged")
	}
}
