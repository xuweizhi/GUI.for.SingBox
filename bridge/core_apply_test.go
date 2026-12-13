package bridge

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"testing"
)

func TestReviewPreserveLaterConfig(t *testing.T) {
	previous, config := Env.BasePath, Config
	Env.BasePath = t.TempDir()
	Config = &AppConfig{Kernel: KernelSettings{Branch: "main"}}
	defer func() { Env.BasePath = previous; Config = config }()
	a := NewApp()
	prev := []byte(`{"name":"old"}`)
	active := []byte(`{"name":"different-current"}`)
	if err := installRuntime(active, nil); err != nil {
		t.Fatal(err)
	}
	record := applyRecord{Previous: coreApplySnapshot{Active: digestBytes(prev), Runtime: launchSettings().digest()}, Config: prev, Candidate: digestBytes([]byte(`{"name":"candidate"}`)), CandidateCatalog: digestBytes(nil)}
	if err := record.persist("installed"); err != nil {
		t.Fatal(err)
	}
	handled, err := a.recoverCoreApply()
	if !handled || err == nil {
		t.Fatal("unexpected configuration must pause recovery")
	}
	if err := checkCoreRecovery(); err == nil {
		t.Fatal("unsafe recovery discarded the journal")
	}
	got, readErr := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	if readErr != nil || string(got) != string(active) {
		t.Fatalf("runtime overwritten: %s; recovery err: %v; read err: %v", got, err, readErr)
	}
}

func TestPausedRecoveryRejectsManagedLaunchRPC(t *testing.T) {
	previous := Env.BasePath
	Env.BasePath = t.TempDir()
	defer func() { Env.BasePath = previous }()
	if err := (&applyRecord{}).persist("restoring"); err != nil {
		t.Fatal(err)
	}
	launch := launchSettings()
	var args []json.RawMessage
	for _, arg := range []any{launch.Path, launch.Args, "", "", ExecOptions{PidFile: headlessCorePidFilePath, LogFile: headlessCoreLogFilePath}} {
		data, err := json.Marshal(arg)
		if err != nil {
			t.Fatal(err)
		}
		args = append(args, data)
	}
	if _, err := NewApp().dispatchRPCCall(rpcRequest{Method: "ExecBackground", Args: args}); err == nil || err.Error() != "unfinished core recovery requires attention" {
		t.Fatalf("launch did not respect the recovery journal: %v", err)
	}
}

func TestCoreRecoveryChecksBothFiles(t *testing.T) {
	previous := Env.BasePath
	Env.BasePath = t.TempDir()
	defer func() { Env.BasePath = previous }()
	old, next := []byte("old"), []byte("next")
	record := applyRecord{
		Previous: coreApplySnapshot{Active: digestBytes(old)}, Config: old, Catalog: old,
		Candidate: digestBytes(next), CandidateCatalog: digestBytes(next),
	}
	for _, test := range []struct {
		phase           string
		config, catalog []byte
		allowed         bool
	}{
		{"prepared", old, old, true},
		{"prepared", next, next, false},
		{"stopped", old, old, true},
		{"stopped", next, old, true},
		{"stopped", next, next, true},
		{"stopped", old, next, false},
		{"installed", next, next, true},
		{"installed", next, []byte("later"), false},
		{"installed", next, nil, false},
		{"ready", old, old, false},
	} {
		record.Phase = test.phase
		if err := installRuntime(test.config, test.catalog); err != nil {
			t.Fatal(err)
		}
		if err := record.verifyRuntime(); (err == nil) != test.allowed {
			t.Errorf("phase %s, config %q, catalog %q: %v", test.phase, test.config, test.catalog, err)
		}
	}
	if err := os.Remove(resolvePath(headlessCoreConfigFilePath)); err != nil {
		t.Fatal(err)
	}
	if err := record.verifyRuntime(); err == nil {
		t.Fatal("missing runtime config accepted")
	}
}

func TestApplyCoreTransaction(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires procfs listener ownership")
	}
	root := t.TempDir()
	prevBase, prevConfig := Env.BasePath, Config
	Env.BasePath = root
	Config = &AppConfig{Kernel: KernelSettings{Branch: "main"}}
	a := NewApp()
	launch := launchSettings()
	defer func() {
		coreStartMu.Lock()
		pid := 0
		if a.coreProcess != nil {
			pid = a.coreProcess.Pid
		}
		coreStartMu.Unlock()
		if pid > 0 {
			_ = a.stopOwnedCore(pid, 2)
		}
		Env.BasePath = prevBase
		Config = prevConfig
	}()
	if out, err := exec.Command("go", "build", "-o", resolvePath(launch.Path), "./testdata/applycore").CombinedOutput(); err != nil {
		t.Fatalf("build fake core: %v %s", err, out)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	config := func(mode string) []byte {
		return []byte(fmt.Sprintf(`{"mode":%q,"experimental":{"clash_api":{"external_controller":%q}}}`, mode, address))
	}
	catalog := func(data []byte) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"profileId":"test","configDigest":"%x","nodes":[]}`, md5.Sum(data)))
	}
	old := config("old")
	if err := installRuntime(old, catalog(old)); err != nil {
		t.Fatal(err)
	}
	pid, err := a.launchReady(launch, old)
	if err != nil {
		t.Fatal(err)
	}
	if sample, state := a.statisticsSnapshot(context.Background(), false); sample == nil || sample.upload != 100 {
		t.Fatalf("collector state %s", state)
	}
	snapshot := func() coreApplySnapshot {
		s, err := a.applySnapshot()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	request := func(mode, operation string) coreApplyRequest {
		data := config(mode)
		if err := atomicWriteFile(resolvePath(headlessCoreConfigFilePath+".staged-"+operation), data, 0600); err != nil {
			t.Fatal(err)
		}
		return coreApplyRequest{Expected: snapshot(), Operation: operation, Catalog: catalog(data), Profile: "test", Automatic: true}
	}
	if err := os.Remove(resolvePath(nodeIdentityPath)); err != nil {
		t.Fatal(err)
	}
	same := request("old", "0-0-0-1")
	unchanged, err := a.applyCandidate(same)
	if err != nil || unchanged.State != "unchanged" || unchanged.PID != pid || snapshot() != same.Expected {
		t.Fatalf("same automatic candidate interrupted the running core: %+v %v", unchanged, err)
	}
	if again, err := a.applyCandidate(same); err != nil || again != unchanged {
		t.Fatal("unchanged operation was not idempotent")
	}
	if data, err := os.ReadFile(resolvePath(nodeIdentityPath)); err != nil || string(data) != string(catalog(old)) {
		t.Fatal("unchanged core did not receive the latest catalog")
	}
	if err := checkCoreRecovery(); err != nil {
		t.Fatal(err)
	}
	manual := request("old", "0-0-0-2")
	manual.Automatic = false
	forced, err := a.applyCandidate(manual)
	if err != nil || forced.State != "applied" || forced.PID == pid {
		t.Fatalf("manual restart skipped: %+v %v", forced, err)
	}
	pid = forced.PID
	// A config written to disk behind the manager's back is not yet active.
	if err := installRuntime(config("external"), catalog(config("external"))); err != nil {
		t.Fatal(err)
	}
	external := snapshot()
	if a.coreInputsUnchanged(external) {
		t.Fatal("on-disk config mistaken for launched config")
	}
	if err := installRuntime(old, catalog(old)); err != nil {
		t.Fatal(err)
	}
	changedEnv := launch
	changedEnv.Env = map[string]string{"TEST_ENV": "changed"}
	different := snapshot()
	different.Runtime = changedEnv.digest()
	if a.coreInputsUnchanged(different) {
		t.Fatal("changed launch settings were ignored")
	}
	invalid := request("invalid", "1-1-1-1")
	if _, err := a.applyCandidate(invalid); err == nil || snapshot().PID != pid {
		t.Fatal("invalid candidate stopped core")
	}
	stale := request("old", "2-2-2-2")
	stale.Expected.Started++
	if _, err := a.applyCandidate(stale); err == nil || snapshot().PID != pid {
		t.Fatal("stale request stopped core")
	}
	broken := request("broken", "3-3-3-3")
	result, err := a.applyCandidate(broken)
	if err != nil || result.State != "restored" || result.PID == pid || snapshot().Active != digestBytes(old) {
		t.Fatalf("restore: %+v %v", result, err)
	}
	restored, err := os.ReadFile(resolvePath(nodeIdentityPath))
	if err != nil || string(restored) != string(catalog(old)) {
		t.Fatal("previous catalog not restored")
	}
	next := request("new", "4-4-4-4")
	result, err = a.applyCandidate(next)
	if err != nil || result.State != "applied" || snapshot().Active != digestBytes(config("new")) {
		t.Fatalf("apply: %+v %v", result, err)
	}
	if again, err := a.applyCandidate(next); err != nil || again != result {
		t.Fatal("duplicate operation")
	}
	journal := applyRecord{Previous: snapshot(), Config: config("new"), Catalog: catalog(config("new")), Candidate: digestBytes(config("broken")), CandidateCatalog: digestBytes(nil)}
	if err := journal.persist("stopped"); err != nil {
		t.Fatal(err)
	}
	if err := a.stopOwnedCore(result.PID, 2); err != nil {
		t.Fatal(err)
	}
	if err := installRuntime(config("broken"), nil); err != nil {
		t.Fatal(err)
	}
	if handled, err := a.recoverCoreApply(); err != nil || !handled || snapshot().Active != journal.Previous.Active {
		t.Fatal(handled, err)
	}
}

func TestCoreApplyRecoveryFailureDoesNotLoop(t *testing.T) {
	prev := Env.BasePath
	Env.BasePath = t.TempDir()
	defer func() { Env.BasePath = prev }()
	launch := launchSettings()
	record := applyRecord{Config: []byte("old"), Previous: coreApplySnapshot{Runtime: launch.digest(), Active: digestBytes([]byte("old"))}}
	calls := 0
	tx := coreSwitch{stop: func(int, int) error { return nil }, start: func(coreLaunch, []byte) (int, error) { calls++; return 0, fmt.Errorf("failure") }, launch: launch}
	result, err := tx.run(&record, []byte("new"), nil)
	if err == nil || calls != 2 || result.State != "recoveryFailed" {
		t.Fatal(calls, result, err)
	}
	if handled, err := NewApp().recoverCoreApply(); !handled || err == nil {
		t.Fatal("unbounded recovery")
	}
}
