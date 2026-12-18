package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSubscriptionSelectorContinuity(t *testing.T) {
	binaries := filepath.SplitList(os.Getenv("SING_BOX_TEST_BINARIES"))
	if len(binaries) == 0 {
		t.Skip("set SING_BOX_TEST_BINARIES for isolated controller tests")
	}
	for _, binary := range binaries {
		t.Run(filepath.Base(binary), func(t *testing.T) { exerciseRealSelector(t, binary) })
	}
}

func exerciseRealSelector(t *testing.T, binary string) {
	version, err := exec.Command(binary, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(string(version), "\n")
	// Other versions must keep the active process and request manual review.
	// Keep this expectation independent from the production version detector.
	canRename := line == "sing-box version 1.14.4" || line == "sing-box version 1.15.0-alpha.13"
	t.Logf("%s, automatic rename expected: %t", line, canRename)
	for _, scenario := range []string{"stable-tag", "renamed", "no-cache", "renamed-tag-reused", "removed", "stop-during-download",
		"reorder", "reorder-reselect", "reorder-after-rename"} {
		t.Run(scenario, func(t *testing.T) {
			backendFixtureBase(t)
			oldCfg := Config
			Config = &AppConfig{Kernel: KernelSettings{Branch: "main", Profile: "test"}}
			t.Cleanup(func() { Config = oldCfg })
			w := backendFixtureWorker(t)
			a := w.app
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
			}()
			write := func(path, body string) { t.Helper(); backendFixtureWrite(t, path, body) }
			source, err := os.ReadFile("../" + scheduledTaskWorkerGenerationSrc)
			if err != nil {
				t.Fatal(err)
			}
			write(scheduledTaskWorkerGenerationDst, string(source))
			launch := launchSettings()
			if err := os.MkdirAll(resolvePath(headlessCoreWorkingDirectory), 0700); err != nil {
				t.Fatal(err)
			}
			if err := exec.Command("cp", binary, resolvePath(launch.Path)).Run(); err != nil {
				t.Fatal(err)
			}
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := l.Addr().String()
			l.Close()
			profileText := fmt.Sprintf(`{"id":"test","name":"Test","script":{"code":"const onGenerate = async (config) => {\n  return config\n}"},"mixin":{"priority":"mixin","config":""},"log":{},"experimental":{"clash_api":{"external_controller":%q,"secret":"local-test"},"cache_file":{"enabled":true,"cache_id":"test"}},"inbounds":[],"outbounds":[{"type":"selector","id":"out","tag":"exit","outbounds":[{"id":"s","type":"Subscription"}]}],"route":{"final":"out","rule_set":[],"rules":[],"default_domain_resolver":{}},"dns":{"strategy":"default","servers":[],"rules":[]}}`, addr)
			if scenario == "no-cache" {
				profileText = strings.Replace(profileText, `"enabled":true`, `"enabled":false`, 1)
			}
			write(profilesFilePath, "["+profileText+"]")
			write("data/user.yaml", "kernel:\n  profile: test\n")
			var profile map[string]any
			if err := json.Unmarshal([]byte(profileText), &profile); err != nil {
				t.Fatal(err)
			}
			node := func(name string, port int) string {
				return fmt.Sprintf(`{"tag":%q,"type":"socks","server":"127.0.0.1","server_port":%d}`, name, port)
			}
			before := "[" + node("A", 11001) + "," + node("B", 11002) + "]"
			next := map[string]string{
				"reorder":              "[" + node("B", 11002) + "," + node("A", 11001) + "]",
				"reorder-reselect":     "[" + node("B", 11002) + "," + node("A", 11001) + "]",
				"reorder-after-rename": "[" + node("B2", 11002) + "," + node("A", 11001) + "]",
				"stable-tag":           "[" + node("A", 11003) + "," + node("B", 11002) + "]",
				"no-cache":             "[" + node("A", 11001) + "," + node("B2", 11002) + "]",
				"renamed":              "[" + node("A", 11001) + "," + node("B2", 11002) + "]",
				"renamed-tag-reused":   "[" + node("A", 11001) + "," + node("B2", 11002) + "," + node("B", 11003) + "]",
				"removed":              "[" + node("A", 11001) + "]",
			}[scenario]
			sub := subscriptionConfig{ID: "s", Name: "sub", Type: "File", Path: "data/subscribes/s.json", URL: "data/local/s.json", UpdatePolicy: "apply", Proxies: []subscriptionProxyConfig{{ID: "node-a", Tag: "A", Type: "socks"}, {ID: "node-b", Tag: "B", Type: "socks"}}}
			write(sub.URL, next)
			write(sub.Path, before)
			input := &generationSnapshot{Profile: profile, Branch: "main", Rulesets: []map[string]any{}, Groups: []map[string]any{}, Caches: map[string]string{sub.Path: before}, Subscriptions: []subscriptionConfig{sub}}
			if err := saveSubscriptions(input.Subscriptions); err != nil {
				t.Fatal(err)
			}
			doc, err := w.generateSnapshot(input)
			if err != nil {
				t.Fatal(err)
			}
			if err := installRuntime([]byte(doc.Text), doc.Catalog); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command(resolvePath(launch.Path), "check", "--disable-color", "-c", resolvePath(headlessCoreConfigFilePath), "-D", resolvePath(headlessCoreWorkingDirectory)).CombinedOutput(); err != nil {
				t.Fatalf("check: %v %s %s", err, out, doc.Text)
			}
			pid, err := a.launchReady(launch, []byte(doc.Text))
			if err != nil {
				t.Fatalf("core: %s %s", err, doc.Text)
			}
			client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second}
			controller := func(method, body string) string {
				t.Helper()
				req, err := http.NewRequest(method, "http://"+addr+"/proxies/exit", strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer local-test")
				req.Header.Set("Content-Type", "application/json")
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if resp.StatusCode < 200 || resp.StatusCode >= 300 {
					t.Fatalf("controller: %s", resp.Status)
				}
				if method == "GET" {
					var out struct{ Now string }
					if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
						t.Fatal(err)
					}
					return out.Now
				}
				return ""
			}
			initial := "B"
			if scenario == "reorder" || scenario == "reorder-reselect" {
				initial = "A"
			}
			if scenario != "reorder" {
				controller("PUT", fmt.Sprintf(`{"name":%q}`, initial))
			}
			if controller("GET", "") != initial {
				t.Fatalf("expected initial selection %s", initial)
			}
			if scenario == "stop-during-download" {
				var stopped atomic.Bool
				source := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
					_, err := a.dispatchRPCCall(rpcRequest{Method: "StopOwnedCore", Args: []json.RawMessage{json.RawMessage(fmt.Sprint(pid)), json.RawMessage("2")}})
					if err != nil {
						t.Error(err)
						out.WriteHeader(http.StatusConflict)
						return
					}
					stopped.Store(true)
					fmt.Fprint(out, "["+node("A", 11001)+","+node("B2", 11002)+"]")
				}))
				defer source.Close()
				sub.Type, sub.URL, sub.RequestMethod, sub.RequestProxyMode = "Http", source.URL, "GET", "none"
				if err := saveSubscriptions([]subscriptionConfig{sub}); err != nil {
					t.Fatal(err)
				}
				if _, err := w.executeTask(scheduledTaskConfig{ID: "interrupted", Type: "update::all::subscription"}); err != nil {
					t.Fatal(err)
				}
				result := w.logs[0].Summary
				if !stopped.Load() || result == nil || result.Counts.Saved != 1 || result.Application == nil || result.Application.State != "pending" ||
					a.findOwnedCore(currentConfig().Kernel.Branch, launch.Args) > 0 ||
					backendFixtureRead(t, headlessCoreConfigFilePath) != doc.Text ||
					!strings.Contains(backendFixtureRead(t, sub.Path), "B2") {
					t.Fatalf("manual stop lost or subscription not saved: %+v", result)
				}
				return
			}
			if _, err := w.executeTask(scheduledTaskConfig{ID: "review", Name: "review", Type: "update::all::subscription"}); err != nil {
				t.Fatal(err)
			}
			s := w.logs[0].Application
			current, err := a.applySnapshot()
			if err != nil || s == nil {
				t.Fatalf("read state: %+v %v", s, err)
			}
			rename := scenario == "renamed" || scenario == "no-cache" || scenario == "reorder-after-rename"
			unverifiedRename := !canRename && rename
			if scenario == "removed" || scenario == "renamed-tag-reused" || unverifiedRename {
				if s.State != "pending" || s.Reason != "selectionReview" || current.PID != pid || controller("GET", "") != "B" || backendFixtureRead(t, headlessCoreConfigFilePath) != doc.Text {
					t.Fatalf("unprotected change: %+v", s)
				}
				if scenario == "renamed-tag-reused" {
					snapshot := w.generationSnapshot()
					updated, err := w.generateSnapshot(snapshot)
					if err != nil {
						t.Fatal(err)
					}
					operation := "100-200-300-400"
					stage := headlessCoreConfigFilePath + ".staged-" + operation
					write(stage, updated.Text)
					req := coreApplyRequest{Expected: current, Operation: operation, Profile: "test", Catalog: updated.Catalog, Subscription: true}
					stamp := a.selectionStamp()
					controller("PUT", `{"name":"A"}`)
					auto := req
					auto.Automatic, auto.StartSelection = true, &stamp
					res, err := a.applyCandidate(auto)
					if err != nil || res.State != "pending" || res.Reason != "selectionChanged" || res.PID != pid || controller("GET", "") != "A" {
						t.Fatalf("overwrote change during download: %+v %v", res, err)
					}
					approve := func() coreApplyRequest {
						t.Helper()
						controller("PUT", `{"name":"B"}`)
						write(stage, updated.Text)
						result, err := a.applyCandidate(req)
						if err != nil || result.Review == nil || result.Review.Groups[0].Suggested != "B2" {
							t.Fatalf("manual preview: %+v %v", result, err)
						}
						confirmed := req
						confirmed.Approval = &selectionApproval{Token: result.Review.Token, Choices: selectorPositions{"exit": "B2"}}
						return confirmed
					}
					stale := approve()
					controller("PUT", `{"name":"A"}`)
					if _, err = a.applyCandidate(stale); err == nil || controller("GET", "") != "A" {
						t.Fatal("approval survived a concurrent selection")
					}
					expired := approve()
					ctx, cancel := context.WithCancel(context.Background())
					expired.session = ctx
					cancel()
					if _, err = a.applyCandidate(expired); err == nil || controller("GET", "") != "B" {
						t.Fatal("approval survived logout")
					}
					res, err = a.applyCandidate(approve())
					if err != nil || res.State != "applied" || res.Selection != "confirmed" || controller("GET", "") != "B2" {
						t.Fatalf("manual apply: %+v %v", res, err)
					}
				}
				return
			}
			want := initial
			if rename {
				want = "B2"
			}
			if current.PID == pid || s.State != "applied" || s.Selection != "preserved" || controller("GET", "") != want {
				t.Fatalf("did not retain %s: %+v", want, s)
			}
			if scenario == "reorder-after-rename" {
				write(sub.URL, "["+node("A", 11001)+","+node("B2", 11002)+"]")
				if _, err := w.executeTask(scheduledTaskConfig{ID: "reorder", Type: "update::all::subscription"}); err != nil {
					t.Fatal(err)
				}
				if s := w.logs[0].Application; s == nil || s.State != "applied" || s.Selection != "preserved" || controller("GET", "") != want {
					t.Fatalf("lost renamed initial member on reorder: %+v", s)
				}
			}
			graph, err := candidateGraph([]byte(backendFixtureRead(t, headlessCoreConfigFilePath)), []byte(backendFixtureRead(t, nodeIdentityPath)))
			if err != nil || !graph.valid || graph.catalog.SelectionVersion != 2 {
				t.Fatalf("invalid installed selector catalog: %v", err)
			}
			cat := &graph.catalog
			key := fmt.Sprintf(`["subscription","s","node-%s"]`, strings.ToLower(initial))
			if len(cat.Selectors) != 1 || graph.identities["exit"].member(want).Key != key {
				t.Fatal("wrong member identity")
			}
			if strings.HasPrefix(scenario, "reorder") && cat.RuntimeDefaults["exit"] != want {
				t.Fatal("new process would fall back to the wrong first member")
			}
			if scenario == "renamed" || scenario == "no-cache" {
				// A regular UI restart generates the profile again without the
				// temporary default. It must retain the current selection.
				generated, err := w.generateSnapshot(w.generationSnapshot())
				if err != nil {
					t.Fatal(err)
				}
				operation := "121-211-312-414"
				write(headlessCoreConfigFilePath+".staged-"+operation, generated.Text)
				res, err := a.applyCandidate(coreApplyRequest{Expected: current, Profile: "test", Operation: operation, Catalog: generated.Catalog})
				if err != nil || res.State != "applied" || res.Selection != "preserved" || controller("GET", "") != "B2" {
					t.Fatalf("regeneration dropped selector: %+v %v", res, err)
				}
				if scenario == "no-cache" {
					return
				}
				write(sub.URL, "["+node("A", 11004)+","+node("B2", 11002)+"]")
				run := func() *subscriptionApplication {
					if _, err := w.executeTask(scheduledTaskConfig{ID: "repeat", Name: "repeat", Type: "update::all::subscription"}); err != nil {
						t.Fatal(err)
					}
					return w.logs[0].Application
				}
				if next := run(); next.State != "applied" || controller("GET", "") != "B2" {
					t.Fatalf("runtime default was treated as a pending edit or lost: %+v", next)
				}
				write(sub.URL, "["+node("A", 11004)+","+node("B2", 11002)+","+node("B", 11003)+"]")
				if next := run(); next.State != "pending" || next.Reason != "selectionReview" || controller("GET", "") != "B2" {
					t.Fatalf("late alias reuse: %+v", next)
				}
			}
		})
	}
}

func TestSelectionControllerBatchesReads(t *testing.T) {
	var hits atomic.Int64
	groups := map[string]controllerGroup{}
	var outbounds []any
	members := make([]string, 1000)
	for i := range members {
		members[i] = fmt.Sprintf("n%d", i)
	}
	for i := range 50 {
		name := fmt.Sprintf("组/%d", i)
		groups[name] = controllerGroup{Now: members[i], All: members}
		outbounds = append(outbounds, map[string]any{"tag": name, "type": "selector", "outbounds": members})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != "GET" || r.URL.RequestURI() != "/proxies" || r.Header.Get("Authorization") != "Bearer test" {
			t.Errorf("wrong controller request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"proxies": groups}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	config, _ := json.Marshal(map[string]any{"outbounds": outbounds, "experimental": map[string]any{"clash_api": map[string]any{"external_controller": strings.TrimPrefix(server.URL, "http://"), "secret": "test"}}})
	started := time.Now()
	positions, err := readSelections(os.Getpid(), config)
	if err != nil || len(positions) != 50 || positions["组/49"] != "n49" || hits.Load() != 1 {
		t.Fatalf("expected one verified GET, calls=%d positions=%d err=%v", hits.Load(), len(positions), err)
	}
	t.Logf("1000 nodes x 50 selectors: %d GET, %s", hits.Load(), time.Since(started))
	if _, err := readSelections(1, config); err == nil || hits.Load() != 1 {
		t.Fatal("queried a controller without proof of ownership")
	}
}
