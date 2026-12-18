package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"testing"
	"time"
)

func selectorFixture(t testing.TB, name string) (*selectorGraph, []byte, []byte) {
	t.Helper()
	b, err := os.ReadFile("testdata/selector-identity.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		selectionCatalog
		Config json.RawMessage
	}
	if err := json.Unmarshal(bytes.ReplaceAll(b, []byte(`"B"`), []byte(fmt.Sprintf("%q", name))), &f); err != nil {
		t.Fatal(err)
	}
	f.ConfigDigest = configMD5(f.Config)
	f.SelectionVersion = 1
	cat, _ := json.Marshal(f.selectionCatalog)
	g, err := selectorGraphFor(f.Config, cat)
	if err != nil || !g.valid {
		t.Fatalf("invalid shared fixture: %v", err)
	}
	return g, f.Config, cat
}

func TestSelectorDecisions(t *testing.T) {
	current := selectorPositions{"父/组": "子/组", "子/组": "B"}
	for _, tc := range []struct {
		name   string
		mutate func(*selectorGraph, *selectorGraph)
		reason string
	}{
		{"unchanged", func(o, n *selectorGraph) {}, ""},
		{"old default cannot rely on cache over an explicit new default", func(o, n *selectorGraph) {
			o.nodes["子/组"]["default"] = "B"
			n.nodes["子/组"]["default"] = "A"
		}, "selectionConflict"},
		{"invalid", func(o, n *selectorGraph) { n.valid = false }, "selectionUnknown"},
		{"stale group", func(o, n *selectorGraph) { x := n.identities["子/组"]; x.Key = "renamed"; n.identities[x.Tag] = x }, "selectionUnknown"},
		{"ID recycled after auth change", func(o, n *selectorGraph) { n.nodes["B"]["password"] = "private" }, "selectionChanged"},
		{"new upstream endpoint", func(o, n *selectorGraph) { n.nodes["via"]["server"] = "localhost" }, "selectionChanged"},
		{"detour identity", func(o, n *selectorGraph) { n.identities["子/组"].Members[1].Chain = []string{"other"} }, "selectionMissing"},
		{"group changed", func(o, n *selectorGraph) { n.identities["子/组"].Members[1].Key = "moved" }, "selectionMissing"},
		{"two alternatives", func(o, n *selectorGraph) { n.identities["子/组"].Members[0] = n.identities["子/组"].Members[1] }, "selectionMissing"},
		{"ambiguous before", func(o, n *selectorGraph) { o.identities["子/组"].Members[0] = o.identities["子/组"].Members[1] }, "selectionMissing"},
		{"cache moved", func(o, n *selectorGraph) {
			n.root["experimental"].(map[string]any)["cache_file"].(map[string]any)["path"] = "other"
		}, "selectionConflict"},
		{"loop", func(o, n *selectorGraph) { n.nodes["via"]["detour"] = "B" }, "selectionChanged"},
		{"retired member returned", func(o, n *selectorGraph) { o.catalog.Retired = map[string][]string{"子/组": {"A"}} }, "selectionConflict"},
		{"unknown old cache with new member", func(o, n *selectorGraph) { n.groups["父/组"] = append(n.groups["父/组"], "other") }, "selectionConflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _, _ := selectorFixture(t, "B")
			n, _, _ := selectorFixture(t, "B")
			tc.mutate(o, n)
			p := planSelectorContinuity(o, n, current)
			if tc.reason == "" {
				if p.Review != nil || !maps.Equal(current, p.Expected) || len(p.Defaults) != 0 {
					t.Fatal("stable selection did not survive")
				}
			} else if p.Review == nil || p.Review.Groups[0].Reason != tc.reason {
				t.Fatalf("expected %s, got %+v", tc.reason, p.Review)
			}
			if data, _ := json.Marshal(p.Review); bytes.Contains(data, []byte("private")) {
				t.Fatal("authentication parameter in review")
			}
		})
	}
	old, _, _ := selectorFixture(t, "B")
	n, _, _ := selectorFixture(t, "B2")
	n.nodes["子/组"]["default"] = "A"
	p := planSelectorContinuity(old, n, current)
	if p.Review == nil || p.Review.Groups[0].Reason != "selectionConflict" || !slices.Equal(p.Review.Groups[0].Origin.Via, []string{"via"}) || p.Review.Groups[0].Proposed.Subscription != "s" {
		t.Fatalf("explicit default should require review: %+v", p.Review)
	}
	delete(n.nodes["子/组"], "default")
	delete(n.root, "experimental")
	delete(old.root, "experimental")
	actual := selectorPositions{"父/组": "auto", "子/组": "B"}
	p = planSelectorContinuity(old, n, actual)
	if p.Review != nil || !maps.Equal(p.Defaults, selectorPositions{"父/组": "auto", "子/组": "B2"}) || len(p.Expected) != 2 {
		t.Fatalf("cache disabled, never pin URL-test leaf: %+v", p)
	}
}

func TestSelectorRuntimeOverlay(t *testing.T) {
	old, _, _ := selectorFixture(t, "B")
	next, _, _ := selectorFixture(t, "B2")
	next.root["extra"] = json.Number("9007199254740993")
	cfg, _ := json.Marshal(next.root)
	next.catalog.ConfigDigest = configMD5(cfg)
	cat, _ := json.Marshal(next.catalog)
	p := planSelectorContinuity(old, next, selectorPositions{"子/组": "B", "父/组": "子/组"})
	active, installed, err := p.prepareCandidate(next, cfg, cat)
	if err != nil || !bytes.Contains(active, []byte("9007199254740993")) || !equivalentGenerated(active, cfg, installed) {
		t.Fatalf("overlay comparison: %v", err)
	}
	for _, bad := range [][]byte{bytes.ReplaceAll(cfg, []byte("993"), []byte("992")), bytes.ReplaceAll(cfg, []byte("1091"), []byte("1092"))} {
		if equivalentGenerated(active, bad, installed) {
			t.Fatal("unrelated changes were swallowed")
		}
	}
	var c selectionCatalog
	if err := json.Unmarshal(installed, &c); err != nil {
		t.Fatal(err)
	}
	c.RuntimeDefaultKeys["子/组"] = "mismatched-group"
	invalid, _ := json.Marshal(c)
	if equivalentGenerated(active, cfg, invalid) {
		t.Fatal("accepted an override for a different group")
	}
	if !slices.Equal(c.Retired["子/组"], []string{"B"}) {
		t.Fatal("missing retired tag")
	}
	legacy, _ := json.Marshal(map[string]any{"configDigest": configMD5(cfg), "nodes": c.Nodes, "profileId": c.ProfileID})
	doc := generatedDocument{Text: string(cfg), Catalog: cat}
	oldGraph, _ := selectorGraphFor(cfg, legacy)
	if !legacySelectorGraph(oldGraph, cfg, legacy, doc).valid || legacySelectorGraph(oldGraph, cfg, []byte("{}"), doc).valid {
		t.Fatal("legacy reconstruction not tied to matching old snapshot")
	}
}

func TestOneTimeSelectionApproval(t *testing.T) {
	a := NewApp()
	prepare := func() (*selectorPlan, coreApplyRequest) {
		o, _, _ := selectorFixture(t, "B")
		n, _, _ := selectorFixture(t, "B2")
		n.nodes["B"] = map[string]any{"type": "direct"}
		p := planSelectorContinuity(o, n, selectorPositions{"子/组": "B"})
		req := coreApplyRequest{owner: "owner", Operation: "1-2-3-4", Revisions: map[string]string{"x": "version"}}
		if a.approveSelection(p, req, nil, nil) || p.Review.Token == "" {
			t.Fatal("review needs explicit confirmation")
		}
		req.Approval = &selectionApproval{Token: p.Review.Token, Choices: selectorPositions{"子/组": "B2"}}
		return p, req
	}
	for _, change := range []func(*coreApplyRequest){
		func(r *coreApplyRequest) { r.owner = "other" },
		func(r *coreApplyRequest) { r.Expected.PID = 99 },
		func(r *coreApplyRequest) { r.Approval.Choices["子/组"] = "unknown" },
		func(r *coreApplyRequest) { r.Revisions["x"] = "newer" },
		func(r *coreApplyRequest) { r.Automatic = true },
		func(r *coreApplyRequest) {
			c := a.selectionTickets[r.Operation]
			c.until = time.Time{}
			a.selectionTickets[r.Operation] = c
		},
	} {
		p, r := prepare()
		change(&r)
		if a.approveSelection(p, r, nil, nil) {
			t.Fatal("accepted stale or unbound approval")
		}
	}
	p, r := prepare()
	if !a.approveSelection(p, r, nil, nil) || a.approveSelection(p, r, nil, nil) {
		t.Fatal("approval was not single use")
	}
}

func TestWrongSelectionRestoresAtMostOnce(t *testing.T) {
	for _, failStop := range []bool{false, true} {
		t.Run(fmt.Sprint(failStop), func(t *testing.T) {
			backendFixtureBase(t)
			_, old, cat := selectorFixture(t, "B")
			if err := installRuntime(old, cat); err != nil {
				t.Fatal(err)
			}
			r := &applyRecord{Config: old, Catalog: cat, Previous: coreApplySnapshot{PID: 11, Active: digestBytes(old), Runtime: coreLaunch{}.digest()}, ExpectedPositions: selectorPositions{"子/组": "B2"}}
			stops, starts := 0, 0
			tx := coreSwitch{stop: func(pid, timeout int) error {
				stops++
				if failStop && pid == 12 {
					return errors.New("uncertain")
				}
				return nil
			}, start: func(_ coreLaunch, _ []byte) (int, error) { starts++; return 11 + starts, nil }}
			_, next, updated := selectorFixture(t, "B2")
			result, err := tx.run(r, next, updated)
			if failStop {
				if err == nil || result.State != "recoveryFailed" || starts != 1 || stops != 2 || checkCoreRecovery() == nil {
					t.Fatalf("second instance risk: %+v", result)
				}
			} else if err != nil || result.State != "restored" || result.Reason != "selectionVerifyFailed" || starts != 2 || stops != 2 || checkCoreRecovery() != nil {
				t.Fatalf("restore path: %+v %v", result, err)
			}
		})
	}
}

func BenchmarkSelectorContinuity(b *testing.B) {
	for _, size := range []struct{ nodes, groups int }{{10, 1}, {100, 10}, {1000, 50}} {
		b.Run(fmt.Sprintf("nodes=%d/groups=%d", size.nodes, size.groups), func(b *testing.B) {
			doc := []map[string]any{}
			positions := selectorPositions{}
			c := selectionCatalog{SelectionVersion: 2, ProfileID: "bench"}
			ids := make([]uint32, size.nodes)
			members := make([]selectorMember, size.nodes)
			tags := make([]string, size.nodes)
			for i := range tags {
				tag := fmt.Sprintf("node-%d", i)
				key := fmt.Sprintf(`["subscription","sample","%d"]`, i)
				tags[i] = tag
				members[i] = selectorMember{Tag: tag, Kind: "socks", Key: key}
				ids[i] = uint32(i + 1)
				c.Nodes = append(c.Nodes, [2]string{tag, key})
				doc = append(doc, map[string]any{"type": "socks", "tag": tag, "server": "127.0.0.1", "server_port": 1000 + i})
			}
			c.SelectorMembers = members
			for i := range size.groups {
				tag := fmt.Sprintf("g%d", i)
				key := fmt.Sprintf(`["outbound","bench","%d"]`, i)
				c.Nodes = append(c.Nodes, [2]string{tag, key})
				c.Selectors = append(c.Selectors, selectorIdentity{selectorMember: selectorMember{Kind: "selector", Tag: tag, Key: key}, MemberIDs: ids})
				positions[tag] = tags[len(tags)-1]
				doc = append(doc, map[string]any{"type": "selector", "tag": tag, "outbounds": tags})
			}
			cfg, _ := json.Marshal(map[string]any{"outbounds": doc})
			c.ConfigDigest = configMD5(cfg)
			catalog, _ := json.Marshal(c)
			b.ReportAllocs()
			for b.Loop() {
				before, e1 := selectorGraphFor(cfg, catalog)
				after, e2 := selectorGraphFor(cfg, catalog)
				if e1 != nil || e2 != nil || !before.valid || !after.valid {
					b.Fatal("invalid graph")
				}
				p := planSelectorContinuity(before, after, positions)
				if p.Review != nil || !maps.Equal(positions, p.Expected) {
					b.Fatal("lost selections")
				}
			}
			b.ReportMetric(float64(len(catalog)), "catalog-bytes")
		})
	}
}

func TestSelectionPreviewCleanup(t *testing.T) {
	backendFixtureBase(t)
	a := NewApp()
	now := time.Now()
	a.selectionTickets = map[string]selectionTicket{}
	for _, op := range []string{"1-2-3-1", "1-2-3-2", "1-2-3-3", "1-2-3-4"} {
		expiry := now.Add(time.Minute)
		if op == "1-2-3-3" || op == "1-2-3-4" {
			expiry = now.Add(-time.Second)
		}
		a.selectionTickets[op] = selectionTicket{until: expiry, config: digestBytes([]byte("preview"))}
	}
	stage := headlessCoreConfigFilePath + ".staged-"
	backendFixtureWrite(t, stage+"1-2-3-2", "preview")
	backendFixtureWrite(t, stage+"1-2-3-3", "preview")
	backendFixtureWrite(t, stage+"1-2-3-4", "modified")
	for op, ticket := range a.selectionTickets {
		ticket.seal = previewSeal(privatePreviewInfo(stagedConfig(op)), ticket.config)
		a.selectionTickets[op] = ticket
	}
	a.sweepSelectionTickets(now)
	if len(a.selectionTickets) != 1 || a.selectionTickets["1-2-3-2"].config == "" {
		t.Fatal("stale or cancelled approval was retained")
	}
	if _, err := os.Stat(resolvePath(stage + "1-2-3-3")); !os.IsNotExist(err) || backendFixtureRead(t, stage+"1-2-3-4") != "modified" {
		t.Fatal("unsafe preview cleanup")
	}
}

func TestSelectionVerificationDetectsReplacedCatalog(t *testing.T) {
	backendFixtureBase(t)
	_, old, cat := selectorFixture(t, "B")
	if err := installRuntime(old, cat); err != nil {
		t.Fatal(err)
	}
	r := &applyRecord{Config: old, Catalog: cat, Previous: coreApplySnapshot{PID: 11, Active: digestBytes(old), Runtime: coreLaunch{}.digest()}, ExpectedPositions: selectorPositions{"子/组": "B2"}}
	starts := 0
	tx := coreSwitch{stop: func(int, int) error { return nil }, start: func(_ coreLaunch, _ []byte) (int, error) {
		starts++
		backendFixtureWrite(t, nodeIdentityPath, "other")
		return 12, nil
	}}
	_, next, updated := selectorFixture(t, "B2")
	result, err := tx.run(r, next, updated)
	if err == nil || result.State != "recoveryFailed" || result.Selection != "unknown" || starts != 1 || checkCoreRecovery() == nil || backendFixtureRead(t, nodeIdentityPath) != "other" {
		t.Fatalf("unexpected overwrite or successful verification %+v", result)
	}
}
