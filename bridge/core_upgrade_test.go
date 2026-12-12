package bridge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCoreArchive(t *testing.T) {
	release := coreRelease{Version: "1.2.3", Name: releaseName("1.2.3")}
	pack := func(name string) []byte {
		var data bytes.Buffer
		gz := gzip.NewWriter(&data)
		ar := tar.NewWriter(gz)
		ar.WriteHeader(&tar.Header{Name: name, Size: 3, Mode: 0700})
		ar.Write([]byte("exe"))
		ar.Close()
		gz.Close()
		return data.Bytes()
	}
	correct := pack(fmt.Sprintf("sing-box-1.2.3-%s-%s/sing-box", runtime.GOOS, runtime.GOARCH))
	if _, err := unpackCore(t.Context(), correct, release); err == nil {
		t.Fatal("digest required")
	}
	release.SHA = digestBytes(correct)
	if out, err := unpackCore(t.Context(), correct, release); err != nil || string(out) != "exe" {
		t.Fatal(err)
	}
	for _, name := range []string{"../sing-box", "evil/sing-box", "/sing-box", "sing-box-1.2.3-macos-arm/sing-box"} {
		data := pack(name)
		release.SHA = digestBytes(data)
		if _, err := unpackCore(t.Context(), data, release); err == nil {
			t.Fatal(name)
		}
	}
}

func isolatedUpgrade(t *testing.T) *App {
	if runtime.GOOS != "linux" {
		t.Skip("needs procfs")
	}
	old, config := Env.BasePath, Config
	Env.BasePath = t.TempDir()
	Config = &AppConfig{Kernel: KernelSettings{Branch: "main"}}
	a := NewApp()
	t.Cleanup(func() {
		if pid := a.findOwnedCore("main", launchSettings().Args); pid > 1 {
			a.stopOwnedCore(pid, 2)
		}
		a.operations().shutdown()
		Env.BasePath, Config = old, config
	})
	return a
}
func stageTestImage(t *testing.T, b, path string) coreImage {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	v, err := verifyImage(t.Context(), path, branchLaunch(b), false)
	if err != nil {
		t.Fatal(err)
	}
	m := coreImage{rand.Text(), v, digestBytes(data)}
	if atomicWriteFile(imagePath(b, m), data, 0700) != nil || writeUpgradeJSON(filepath.Join(upgradeDir(b), "candidate.json"), m) != nil {
		t.Fatal("stage")
	}
	return m
}
func testUpgrade(t *testing.T, a *App, name string, s upgradeStatus) string {
	t.Helper()
	id := s.Candidate.ID
	if name == "RollbackCoreUpgrade" {
		id = s.Previous.ID
	}
	op, _, err := a.operations().begin(&webIdentity{ctx: context.Background(), owner: "tester"}, "coreUpgrade", rand.Text(), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer a.operations().finish(op, "succeeded", "", 0)
	return a.runUpgrade(name, upgradeRequest{Branch: s.Branch, Expected: s.Expected, Candidate: id}, op)
}
func setupUpgradeConfig(t *testing.T) []byte {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	cfg := []byte(fmt.Sprintf(`{"outbounds":[{"type":"direct","tag":"ok"}],"experimental":{"clash_api":{"external_controller":%q}}}`, addr))
	if err := installRuntime(cfg, []byte(`{"profileId":"test"}`)); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestCoreUpgradeAndRollback(t *testing.T) {
	a := isolatedUpgrade(t)
	bins := filepath.SplitList(os.Getenv("SING_BOX_TEST_BINARIES"))
	build := func(v string) string {
		path := filepath.Join(t.TempDir(), "sing-box")
		if out, e := exec.Command("go", "build", "-o", path, "-ldflags", "-X main.version="+v, "./testdata/applycore").CombinedOutput(); e != nil {
			t.Fatal(e, string(out))
		}
		return path
	}
	if len(bins) < 2 {
		bins = []string{build("1.0.0"), build("1.1.0")}
	}
	status := func(b string) upgradeStatus {
		s := a.upgradeStatus(t.Context(), b)
		if s.Blocked != "" {
			t.Fatal(s.Blocked)
		}
		return s
	}
	apply := func(b, path, want string) {
		stageTestImage(t, b, path)
		if got := testUpgrade(t, a, "ApplyCoreUpgrade", status(b)); got != want {
			t.Fatalf("expected %s, got %s", want, got)
		}
	}
	apply("main", bins[0], "installed")
	if s := status("main"); s.Running || s.HasConfig || s.Previous.ID != "" {
		t.Fatal(s)
	}
	cfg := setupUpgradeConfig(t)
	pid, err := a.launchReady(launchSettings(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	apply("alpha", bins[1], "installed")
	if s := status("main"); s.PID != pid || !s.Running {
		t.Fatal(s)
	}
	stageTestImage(t, "main", bins[1])
	stale := status("main")
	if err := atomicWriteFile(resolvePath(nodeIdentityPath), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := testUpgrade(t, a, "ApplyCoreUpgrade", stale); got != "stale" || status("main").PID != pid {
		t.Fatal(got)
	}
	apply("main", bins[1], "installed")
	changed := status("main")
	if changed.PID == pid || !changed.Running || changed.Previous.Version != stale.Version || !changed.Result.CoreRestarted {
		t.Fatal(changed)
	}
	if got := testUpgrade(t, a, "RollbackCoreUpgrade", changed); got != "installed" {
		t.Fatal(got)
	}
	if back := status("main"); !back.Running || back.Version != stale.Version || back.Previous.Version != changed.Version {
		t.Fatal(back)
	}
	apply("main", build("2.0.0"), "restored")
	if s := status("main"); !s.Running || s.Version != stale.Version || !s.Result.FilesRestored || !s.Result.CoreRestarted || s.Result.RestartRequired {
		t.Fatal(s)
	}
}

func TestPendingUpgradeUsesCurrentJournal(t *testing.T) {
	isolatedUpgrade(t)
	r := upgradeRecord{Format: 1, Before: upgradeSnapshot{Branch: "main", PID: 1234},
		Next:   coreImage{Digest: digestBytes([]byte("new"))},
		Result: upgradeResult{FilesRestored: true, RestartRequired: true}}
	if err := r.persist("recoveryFailed"); err != nil {
		t.Fatal(err)
	}
	if info := pendingUpgradeInfo("main"); info == nil || !info.FilesRestored || !info.RestartRequired || info.OriginalPID != 1234 {
		t.Fatal(info)
	}
	if pendingUpgradeInfo("alpha") != nil {
		t.Fatal("wrong branch")
	}
}

func TestInterruptedUpgrade(t *testing.T) {
	a := isolatedUpgrade(t)
	target := branchLaunch("alpha").Path
	old, next := []byte("before"), []byte("after")
	if err := atomicWriteFile(resolvePath(target), old, 0700); err != nil {
		t.Fatal(err)
	}
	snap, err := a.upgradeSnapshot("alpha")
	if err != nil {
		t.Fatal(err)
	}
	r := upgradeRecord{Format: 1, Operation: rand.Text(), Before: snap, Old: coreImage{"old", "1.0.0", digestBytes(old)}, Next: coreImage{"new", "2.0.0", digestBytes(next)}}
	if atomicWriteFile(imagePath("alpha", r.Old), old, 0700) != nil || r.persist("installing") != nil || installImage(target, next, r.Next.Digest) != nil {
		t.Fatal("stage")
	}
	if checkCoreRecovery() == nil {
		t.Fatal("missed pending upgrade")
	}
	if handled, e := a.recoverCoreState(); e != nil || !handled {
		t.Fatal(e)
	}
	if digest, _ := optionalDigest(target); digest != snap.Binary || checkCoreRecovery() != nil {
		t.Fatal("did not restore")
	}
	if r.persist("installing") != nil || atomicWriteFile(resolvePath(target), []byte("user edit"), 0700) != nil {
		t.Fatal("setup")
	}
	if _, e := a.recoverCoreState(); e == nil || checkCoreRecovery() == nil {
		t.Fatal("unexpected recovery")
	}
	if digest, _ := optionalDigest(target); digest != digestBytes([]byte("user edit")) {
		t.Fatal("overwrote user edit")
	}
	if (&applyRecord{}).persist("stopped") != nil {
		t.Fatal("setup")
	}
	if _, e := a.recoverCoreState(); e == nil {
		t.Fatal("two journals")
	}
}

func TestCoreReleaseSelection(t *testing.T) {
	hash := digestBytes([]byte("asset"))
	name := releaseName("1.0.0")
	var metadata []releaseMetadata
	raw := fmt.Sprintf(`[{"tag_name":"v1.0.0","prerelease":false,"assets":[{"name":"wrong","digest":"sha256:%s"},{"name":%q,"digest":"sha256:%s","uploader":{"login":"github-actions[bot]"}}]}]`, hash, name, hash)
	if err := json.Unmarshal([]byte(raw), &metadata); err != nil {
		t.Fatal(err)
	}
	r, err := chooseRelease("main", metadata)
	if err != nil || r.Name != name || r.SHA != hash || r.Uploader != "github-actions[bot]" {
		t.Fatal(r, err)
	}
	if _, err = chooseRelease("alpha", metadata); err == nil {
		t.Fatal("accepted stable as prerelease")
	}
	metadata[0].Assets[1].Digest = "sha256:1234"
	if _, err = chooseRelease("main", metadata); err == nil {
		t.Fatal("accepted invalid release digest")
	}
	metadata[0].Tag = "v../../other"
	if _, err = chooseRelease("main", metadata); err == nil {
		t.Fatal("invalid tag")
	}
}

func TestStoppedUpgradeRejectsUnmanagedConfig(t *testing.T) {
	a := isolatedUpgrade(t)
	setupUpgradeConfig(t)
	custom := filepath.Join(Env.BasePath, "custom.json")
	if err := os.WriteFile(custom, []byte(`{"mode":"invalid"}`), 0600); err != nil {
		t.Fatal(err)
	}
	Config.Kernel.Main.Args = []string{"run", "-c", custom}
	path := filepath.Join(t.TempDir(), "sing-box")
	if out, err := exec.Command("go", "build", "-o", path, "./testdata/applycore").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	if exec.Command(path, "check", "-c", custom).Run() == nil {
		t.Fatal("broken fixture")
	}
	staged := stageTestImage(t, "main", path)
	s := a.upgradeStatus(t.Context(), "main")
	s.Candidate = staged // Simulate a previously submitted request.
	if s.Blocked != "arguments" || testUpgrade(t, a, "ApplyCoreUpgrade", s) != "arguments" {
		t.Fatalf("accepted unmanaged config: %+v", s)
	}
	if _, err := os.Stat(resolvePath(branchLaunch("main").Path)); !os.IsNotExist(err) {
		t.Fatal("installed without verifying configured file")
	}
	Config.Kernel.Alpha.Args = Config.Kernel.Main.Args
	if got := a.upgradeStatus(t.Context(), "alpha"); got.Blocked != "arguments" {
		t.Fatal(got)
	}
}

func TestUpgradeCheckUsesBranchArguments(t *testing.T) {
	isolatedUpgrade(t)
	cfg := resolvePath(headlessCoreConfigFilePath)
	dir := t.TempDir()
	for _, args := range [][]string{
		{"run", "-c", cfg, "-c", cfg},
		{"run", "-c", cfg, "--config-directory", dir},
		{"run", "-c", cfg, "--unknown"},
		{"run", "-D", dir},
		{"run", "-c", cfg, "-D", dir, "-D", dir},
	} {
		if _, err := upgradeCheckArgs(coreLaunch{Args: args}); err == nil {
			t.Fatal(args)
		}
	}
	args := []string{"run", "--config=" + cfg, "--directory", dir}
	check, err := upgradeCheckArgs(coreLaunch{Args: args})
	if err != nil || check[0] != "check" || args[0] != "run" || fmt.Sprint(check[1:]) != fmt.Sprint(args[1:]) {
		t.Fatal(check, err)
	}
}
