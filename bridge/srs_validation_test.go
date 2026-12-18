package bridge

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixtureSRS(t *testing.T) string {
	t.Helper()
	// sing-box rule-set compile of {"version":3,"rules":[{"domain":["new.example"]}]}
	raw, err := hex.DecodeString("5352530278da62646062606400030e28236bd52aeed49c82dcc48a54bdf2d4bcff0c80000000ffff4337073a")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
func seedSRSReader(t *testing.T, body string) {
	t.Helper()
	name := launchSettings().Path
	backendFixtureWrite(t, name, "#!/bin/sh\n"+body+"\n")
	if err := os.Chmod(resolvePath(name), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestSRSVerificationInBothPaths(t *testing.T) {
	backendFixtureBase(t)
	seedSRSReader(t, "exit 0")
	valid := fixtureSRS(t)
	for _, mode := range []string{"web", "scheduled", "web-local", "scheduled-local", "web-http", "scheduled-http"} {
		for name, content := range map[string]string{
			"valid": valid, "empty": "", "html": "<p>error</p>", "half": valid[:len(valid)/2],
			"short": valid[:len(valid)-1], "missing-checksum": valid[:len(valid)-4],
			"trailing": valid + "abc", "unknown": "SRS\xff" + valid[4:],
			"oversize": valid, "expanded": valid, "missing-core": valid, "404": valid,
		} {
			if name == "404" && !strings.HasSuffix(mode, "http") {
				continue
			}
			t.Run(mode+"/"+name, func(t *testing.T) {
				if name == "oversize" {
					t.Setenv("GSB_SRS_MAX_BYTES", "43")
				}
				if name == "expanded" {
					t.Setenv("GSB_SRS_MAX_EXPANDED_BYTES", "3")
				}
				if name == "missing-core" {
					if err := os.Remove(resolvePath(launchSettings().Path)); err != nil {
						t.Fatal(err)
					}
					defer seedSRSReader(t, "exit 0")
				}
				const path = "data/rulesets/test.dat"
				original := "keep me"
				kind, source := "File", "data/local/file.srs"
				if strings.HasSuffix(mode, "local") {
					source = path
					original = content
				}
				if strings.HasSuffix(mode, "http") {
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if name == "404" {
							w.WriteHeader(404)
						}
						w.(http.Flusher).Flush()
						_, _ = w.Write([]byte(content))
					}))
					defer server.Close()
					kind, source = "Http", server.URL
				} else {
					backendFixtureWrite(t, source, content)
				}
				backendFixtureWrite(t, path, original)
				meta := fmt.Sprintf("- id: r\n  name: Rules\n  format: binary\n  type: %s\n  path: %s\n  url: %s\n", kind, path, source)
				backendFixtureWrite(t, rulesetsFilePath, meta)
				app := NewApp()
				ok := false
				if strings.HasPrefix(mode, "web") {
					stage := strings.Repeat("a", 64)
					ready := true
					if source == path {
						stage = ""
					} else {
						staged := path + ".update-" + stage
						if kind == "Http" {
							ready = app.Download("GET", source, staged, nil, "", RequestOptions{}).Flag
						} else {
							ready = app.CopyFile(source, staged).Flag
						}
						defer os.Remove(resolvePath(staged))
						if !ready {
							if _, err := os.Stat(resolvePath(staged)); !os.IsNotExist(err) {
								t.Fatal("failed download left a stage")
							}
						}
					}
					opts := IOOptions{Mode: Text, ExpectedSHA256: digestBytes([]byte(original)), ExpectedRevisions: map[string]string{rulesetsFilePath: digestBytes([]byte(meta))}, Related: []RelatedConfigFile{{Path: rulesetsFilePath, Content: meta + "  updateTime: 1000\n"}}, SourceStage: stage, SourceDigest: digestBytes([]byte(content))}
					ok = ready && app.WriteFile(path, "", opts).Flag
				} else {
					_, err := app.taskWorker().updateRulesetByID("r")
					ok = err == nil
					if matches, _ := filepath.Glob(resolvePath(path) + ".update-*"); len(matches) > 0 {
						t.Fatal(matches)
					}
				}
				expected := name == "valid"
				if ok != expected {
					t.Fatalf("accepted=%v want=%v", ok, expected)
				}
				if expected {
					original = content
				}
				if backendFixtureRead(t, path) != original || (backendFixtureRead(t, rulesetsFilePath) != meta) != expected {
					t.Fatal("incorrect file or timestamp")
				}
			})
		}
	}
}

func TestSRSRechecksAndCancellation(t *testing.T) {
	for _, change := range []string{"source", "stage", "private", "core", "branch", "cancel", "timeout", "symlink", "reject", "shell-noise"} {
		t.Run(change, func(t *testing.T) {
			backendFixtureBase(t)
			before := Config
			Config = &AppConfig{Kernel: KernelSettings{Branch: "main"}}
			t.Cleanup(func() { Config = before })
			body := "exit 0"
			if change == "reject" {
				body = "exit 1"
			}
			if change == "timeout" {
				body = "exec /bin/sleep 8"
				t.Setenv("GSB_SRS_TIMEOUT_SECONDS", "1")
			}
			if change == "shell-noise" {
				body = "/usr/bin/head -c 65536 /dev/zero >&2"
			}
			seedSRSReader(t, body)
			entry := resourceOwner{ID: "r", Type: "File", Format: "binary", Path: "data/rulesets/x", URL: "data/source"}
			data := fixtureSRS(t)
			stage := resolvePath(entry.Path) + ".update-test"
			backendFixtureWrite(t, entry.URL, data)
			backendFixtureWrite(t, entry.Path, "initial")
			if change == "symlink" {
				if err := os.Symlink(resolvePath(entry.URL), stage); err != nil {
					t.Fatal(err)
				}
			} else {
				backendFixtureWrite(t, stage, data)
			}
			c, err := prepareSRS(entry, resolvePath(entry.Path), stage, digestBytes([]byte(data)))
			if change == "symlink" {
				if err == nil {
					t.Fatal("accepted symlink")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if change == "cancel" {
				cancel()
			}
			start := time.Now()
			err = c.validate(ctx)
			if change == "cancel" || change == "reject" || change == "timeout" {
				if err == nil || time.Since(start) > 4*time.Second {
					t.Fatalf("unexpected result %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "branch":
				Config.Kernel.Branch = "alpha"
			case "stage":
				backendFixtureWrite(t, stage, "different")
			case "source":
				backendFixtureWrite(t, entry.URL, "different")
			case "private":
				backendFixtureWrite(t, c.private.Name(), "changed")
			case "core":
				seedSRSReader(t, "exit 10")
			case "shell-noise":
				if err := c.recheck(); err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(c.recheck(), errSRSChanged) {
				t.Fatal("stale input accepted")
			}
		})
	}
}

func TestSRSWithRealCores(t *testing.T) {
	bins := filepath.SplitList(os.Getenv("SING_BOX_TEST_BINARIES"))
	if len(bins) == 0 {
		t.Skip("set SING_BOX_TEST_BINARIES")
	}
	for _, binary := range bins {
		t.Run(filepath.Base(binary), func(t *testing.T) {
			backendFixtureBase(t)
			if err := os.MkdirAll(resolvePath(headlessCoreWorkingDirectory), 0700); err != nil {
				t.Fatal(err)
			}
			if err := exec.Command("cp", binary, resolvePath(launchSettings().Path)).Run(); err != nil {
				t.Fatal(err)
			}
			for version := 1; version <= 5; version++ {
				source := "data/local/test.srs"
				domain := "other.example"
				if version == 3 {
					domain = "srs-check.invalid"
				}
				backendFixtureWrite(t, source+".json", fmt.Sprintf(`{"version":%d,"rules":[{"domain":["%s"]}]}`, version, domain))
				if out, err := exec.Command(binary, "rule-set", "compile", "--disable-color", "-o", resolvePath(source), resolvePath(source+".json")).CombinedOutput(); err != nil {
					t.Fatalf("%v %s", err, out)
				}
				const path = "data/rulesets/r.srs"
				meta := "- id: r\n  name: R\n  type: File\n  path: " + path + "\n  url: " + source + "\n  format: binary\n"
				backendFixtureWrite(t, rulesetsFilePath, meta)
				app := NewApp()
				if _, err := app.taskWorker().updateRulesetByID("r"); err != nil {
					t.Fatal(err)
				}
				data := backendFixtureRead(t, source)
				if backendFixtureRead(t, path) != data {
					t.Fatal("incorrect bytes")
				}
				for _, valid := range []bool{false, true} {
					backendFixtureWrite(t, rulesetsFilePath, meta)
					stage := strings.Repeat("b", 64)
					candidate := data
					if !valid {
						candidate = data[:len(data)-1]
					}
					backendFixtureWrite(t, path+".update-"+stage, candidate)
					opts := IOOptions{Mode: Text, ExpectedSHA256: digestBytes([]byte(data)), ExpectedRevisions: map[string]string{rulesetsFilePath: digestBytes([]byte(meta))}, Related: []RelatedConfigFile{{Path: rulesetsFilePath, Content: meta + "  updateTime: 1000\n"}}, SourceStage: stage, SourceDigest: digestBytes([]byte(candidate))}
					if result := app.WriteFile(path, "", opts); result.Flag != valid {
						t.Fatalf("version %d expected %t %v", version, valid, result)
					}
					if backendFixtureRead(t, path) != data {
						t.Fatal("replaced valid bytes")
					}
				}
			}
		})
	}
}

func TestSRSPublicationStillRequiresVerifiedBytes(t *testing.T) {
	backendFixtureBase(t)
	seedSRSReader(t, "exit 0")
	e := resourceOwner{ID: "one", Format: "binary", Type: "Http", Path: "data/rulesets/main"}
	const old = "prior"
	const meta = "data/rulesets.yaml"
	backendFixtureWrite(t, meta, "updateTime: 10")
	backendFixtureWrite(t, e.Path, old)
	backendFixtureWrite(t, e.Path+".update-test", fixtureSRS(t))
	c, err := prepareSRS(e, resolvePath(e.Path), resolvePath(e.Path+".update-test"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if err = c.validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = c.recheck(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(c.private.Name(), []byte("late change"), 0600); err != nil {
		t.Fatal(err)
	}
	err = commitRuleSetFile(fileUpdate{resolvePath(meta), []byte("updateTime: 12")}, c.publish)
	if !errors.Is(err, errSRSChanged) || backendFixtureRead(t, e.Path) != old || backendFixtureRead(t, meta) != "updateTime: 10" {
		t.Fatalf("published unverified bytes or timestamp: %v", err)
	}
}

func TestSRSIndependentUpdates(t *testing.T) {
	backendFixtureBase(t)
	seedSRSReader(t, "exit 0")
	valid := fixtureSRS(t)
	const meta = `- {id: good, name: Good, type: File, path: data/rulesets/good, url: data/local/new, format: binary}
- {id: bad, name: Bad, type: File, path: data/rulesets/bad, url: data/local/bad, format: binary, updateTime: 42}
`
	backendFixtureWrite(t, rulesetsFilePath, meta)
	for path, body := range map[string]string{"data/local/new": valid, "data/local/bad": valid + "unexpected", "data/rulesets/good": "old", "data/rulesets/bad": "keep"} {
		backendFixtureWrite(t, path, body)
	}
	w := NewApp().taskWorker()
	done := make(chan error, 1)
	go func() { _, err := w.updateRulesetByID("bad"); done <- err }()
	_, err := w.updateRulesetByID("good")
	other := <-done
	updated, e := loadRulesets()
	if err != nil || other == nil || e != nil || len(updated) != 2 || updated[1].UpdateTime != 42 || updated[0].UpdateTime <= 0 || backendFixtureRead(t, "data/rulesets/good") != valid || backendFixtureRead(t, "data/rulesets/bad") != "keep" {
		t.Fatalf("independent updates failed: %v / %v / %v", err, other, e)
	}
	if names, _ := filepath.Glob(resolvePath("data/rulesets/*.update-*")); len(names) != 0 {
		t.Fatal("leftover stage")
	}
}

func TestSRSStagingLimitWithRepeatedSuffix(t *testing.T) {
	t.Setenv("GSB_SRS_MAX_BYTES", "8")
	for _, suffix := range []string{strings.Repeat("A", 26), strings.Repeat("b", 64)} {
		if err := copyResourceBytes(io.Discard, strings.NewReader("123456789"), "domain.update-old.srs.update-"+suffix); !errors.Is(err, errSRSLimit) {
			t.Fatal(err)
		}
	}
	if err := copyResourceBytes(io.Discard, strings.NewReader("123456789"), "regular.update-2026"); err != nil {
		t.Fatal(err)
	}
}

func TestSRSLargeRealFile(t *testing.T) {
	bins := filepath.SplitList(os.Getenv("SING_BOX_TEST_BINARIES"))
	if len(bins) == 0 || testing.Short() {
		t.Skip("requires installed cores")
	}
	const count = 100000
	var domains strings.Builder
	domains.WriteString(`{"version":3,"rules":[{"domain":[`)
	for i := 0; i < count; i++ {
		if i > 0 {
			domains.WriteByte(',')
		}
		fmt.Fprintf(&domains, `"%016x.test.example"`, uint64(i)*0x9e3779b97f4a7c15)
	}
	domains.WriteString("]}]}")
	for _, binary := range bins {
		t.Run(filepath.Base(binary), func(t *testing.T) {
			backendFixtureBase(t)
			if err := os.MkdirAll(resolvePath(headlessCoreWorkingDirectory), 0700); err != nil {
				t.Fatal(err)
			}
			if err := exec.Command("cp", binary, resolvePath(launchSettings().Path)).Run(); err != nil {
				t.Fatal(err)
			}
			const source = "data/local/large.srs"
			const dest = "data/rulesets/large.srs"
			backendFixtureWrite(t, source+".json", domains.String())
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(ctx, binary, "rule-set", "compile", "--disable-color", "-o", resolvePath(source), resolvePath(source+".json")).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			backendFixtureWrite(t, rulesetsFilePath, "- id: large\n  name: Large\n  type: File\n  path: "+dest+"\n  url: "+source+"\n  format: binary\n")
			worker := NewApp().taskWorker()
			started := time.Now()
			if _, err := worker.updateRulesetByID("large"); err != nil {
				t.Fatal(err)
			}
			took := time.Since(started)
			data := backendFixtureRead(t, source)
			if backendFixtureRead(t, dest) != data {
				t.Fatal("valid large file changed at publication")
			}
			t.Logf("domains=%d source=%dB compiled=%dB validate+publish=%s", count, domains.Len(), len(data), took)
		})
	}
}

func TestSRSValidationDoesNotHoldWriterLock(t *testing.T) {
	backendFixtureBase(t)
	gate := filepath.Join(t.TempDir(), "started")
	seedSRSReader(t, fmt.Sprintf("echo ready > %q\nwhile [ ! -f %q ]; do /bin/sleep 0.02; done\nexit 0", gate, gate+".release"))
	const meta = "- {id: r, name: R, format: binary, type: File, path: data/rulesets/r.srs, url: data/local/r.srs, updateTime: 45}\n"
	backendFixtureWrite(t, rulesetsFilePath, meta)
	backendFixtureWrite(t, "data/local/r.srs", fixtureSRS(t))
	backendFixtureWrite(t, "data/rulesets/r.srs", "old")
	a := NewApp()
	done := make(chan error, 1)
	go func() { _, err := a.taskWorker().updateRulesetByID("r"); done <- err }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(gate); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("validator not reached: %v", err)
		case <-time.After(10 * time.Millisecond):
			if time.Now().After(deadline) {
				_ = os.WriteFile(gate+".release", nil, 0600)
				<-done
				t.Fatal("probe did not start")
			}
		}
	}
	started := time.Now()
	saved := make(chan FlagResult, 1)
	go func() { saved <- a.WriteFile("data/unrelated.yaml", "[]", IOOptions{Mode: Text}) }()
	select {
	case result := <-saved:
		if !result.Flag {
			t.Error(result.Data)
		}
		t.Logf("unrelated write while core read was paused: %s", time.Since(started))
		backendFixtureWrite(t, "data/rulesets/r.srs", "newer")
	case <-time.After(2 * time.Second):
		t.Error("held writer lock while core was reading")
	}
	if err := os.WriteFile(gate+".release", nil, 0600); err != nil {
		t.Error(err)
	}
	if err := <-done; err == nil || backendFixtureRead(t, "data/rulesets/r.srs") != "newer" || backendFixtureRead(t, rulesetsFilePath) != meta {
		t.Fatal("concurrent edit lost or marked successful")
	}
}

func TestSRSLocalPathAliases(t *testing.T) {
	bins := filepath.SplitList(os.Getenv("SING_BOX_TEST_BINARIES"))
	if len(bins) == 0 {
		t.Skip("requires installed cores")
	}
	for _, bin := range bins {
		t.Run(filepath.Base(bin), func(t *testing.T) {
			backendFixtureBase(t)
			if err := os.MkdirAll(resolvePath(headlessCoreWorkingDirectory), 0700); err != nil {
				t.Fatal(err)
			}
			if err := exec.Command("cp", bin, resolvePath(launchSettings().Path)).Run(); err != nil {
				t.Fatal(err)
			}
			app := NewApp()
			const path = "data/rulesets/verified.srs"
			contents := fixtureSRS(t)
			backendFixtureWrite(t, path, contents)
			for _, source := range []string{path, "./" + path, resolvePath(path)} {
				meta := fmt.Sprintf("- id: local\n  name: Local\n  type: File\n  format: binary\n  path: %s\n  url: %s\n", path, source)
				backendFixtureWrite(t, rulesetsFilePath, meta)
				digest := digestBytes([]byte(contents))
				opts := IOOptions{Mode: Text, ExpectedSHA256: digest, ExpectedRevisions: map[string]string{rulesetsFilePath: digestBytes([]byte(meta))}, SourceDigest: digest, Related: []RelatedConfigFile{{Path: rulesetsFilePath, Content: meta + "  updateTime: 99\n"}}}
				// A client using literal path comparison might already have copied the source.
				if source != path {
					opts.SourceStage = strings.Repeat("a", 64)
					stage := path + ".update-" + opts.SourceStage
					if !app.CopyFile(source, stage).Flag {
						t.Fatal("failed stage")
					}
					defer os.Remove(resolvePath(stage))
					backendFixtureWrite(t, stage, contents+"changed")
					if result := app.WriteFile(path, "", opts); result.Flag || !strings.HasPrefix(result.Data, "SRS_CHANGED") || backendFixtureRead(t, rulesetsFilePath) != meta {
						t.Fatal("accepted inconsistent duplicate stage")
					}
					backendFixtureWrite(t, stage, contents)
				}
				before, _ := os.Stat(resolvePath(path))
				web := app.WriteFile(path, "", opts)
				after, _ := os.Stat(resolvePath(path))
				if !os.SameFile(before, after) {
					t.Fatal("replaced source instead of validating in place")
				}
				backendFixtureWrite(t, rulesetsFilePath, meta)
				_, scheduled := app.taskWorker().updateRulesetByID("local")
				t.Logf("source differs=%t same file=%t web=%t (%s) scheduled=%v", source != path, resourcePathKey(source) == resourcePathKey(path), web.Flag, web.Data, scheduled)
				if !web.Flag || scheduled != nil {
					t.Errorf("same local SRS should be verified successfully through either path")
				}
				if backendFixtureRead(t, path) != contents {
					t.Fatal("file changed")
				}
			}
		})
	}
}
