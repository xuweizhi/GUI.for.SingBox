package bridge

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"testing"
)

func indexedFixture(t *testing.T) ([]byte, selectionCatalog) {
	t.Helper()
	data, err := os.ReadFile("testdata/selector-identity.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Config    json.RawMessage
		ProfileID string
		Nodes     [][2]string
		Indexed   selectionCatalog
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	c := fixture.Indexed
	c.ConfigDigest, c.ProfileID, c.Nodes = configMD5(fixture.Config), fixture.ProfileID, fixture.Nodes
	return fixture.Config, c
}

func TestSelectorCatalogCompatibility(t *testing.T) {
	legacy, _, _ := selectorFixture(t, "B")
	config, c := indexedFixture(t)
	raw, _ := json.Marshal(c)
	indexed, err := candidateGraph(config, raw)
	if err != nil || !indexed.valid {
		t.Fatalf("invalid shared fixture: %v", err)
	}
	for tag, members := range legacy.groups {
		for _, name := range members {
			if !reflect.DeepEqual(legacy.identities[tag].member(name), indexed.identities[tag].member(name)) {
				t.Fatalf("identity mismatch for %s in %s", name, tag)
			}
		}
	}
	current := selectorPositions{"父/组": "子/组", "子/组": "B"}
	for _, pair := range [][2]*selectorGraph{{legacy, indexed}, {indexed, legacy}, {indexed, indexed}} {
		plan := planSelectorContinuity(pair[0], pair[1], current)
		if plan.Review != nil || !maps.Equal(plan.Expected, current) {
			t.Fatal("version change disturbed the current selection")
		}
	}
	var extra map[string]json.RawMessage
	if err := json.Unmarshal(raw, &extra); err != nil {
		t.Fatal(err)
	}
	extra["extension"] = json.RawMessage(`{"id":9007199254740993}`)
	raw, _ = json.Marshal(extra)
	plan := selectorPlan{Defaults: map[string]string{"子/组": "B"}}
	doc, overlay, err := plan.prepareCandidate(indexed, config, raw)
	if err != nil || !bytes.Contains(overlay, extra["extension"]) {
		t.Fatal("lost catalog extension", err)
	}
	if g, err := candidateGraph(doc, overlay); err != nil || !g.valid || g.catalog.RuntimeDefaults["子/组"] != "B" {
		t.Fatal("overlay invalidated catalog", err)
	}
}

func TestSelectorCatalogRejectsInvalidReferences(t *testing.T) {
	for name, change := range map[string]func(*selectionCatalog){
		"zero":          func(c *selectionCatalog) { c.Selectors[0].MemberIDs[0] = 0 },
		"out of bounds": func(c *selectionCatalog) { c.Selectors[1].MemberIDs[1] = ^uint32(0) },
		"order":         func(c *selectionCatalog) { c.Selectors[0].MemberIDs = []uint32{2, 1} },
		"extra":         func(c *selectionCatalog) { c.Selectors[0].MemberIDs = []uint32{1, 2, 1} },
		"missing":       func(c *selectionCatalog) { c.Selectors[1].MemberIDs = nil },
		"duplicate":     func(c *selectionCatalog) { c.SelectorMembers[2] = c.SelectorMembers[3] },
		"unused": func(c *selectionCatalog) {
			c.SelectorMembers = append(c.SelectorMembers, c.Selectors[0].selectorMember)
		},
		"wrong type":    func(c *selectionCatalog) { c.SelectorMembers[0].Kind = "socks" },
		"wrong key":     func(c *selectionCatalog) { c.SelectorMembers[0].Key = "wrong" },
		"mixed":         func(c *selectionCatalog) { c.Selectors[1].Members = c.SelectorMembers[2:] },
		"other config":  func(c *selectionCatalog) { c.ConfigDigest = "other" },
		"other version": func(c *selectionCatalog) { c.SelectionVersion = 3 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg, c := indexedFixture(t)
			change(&c)
			raw, _ := json.Marshal(c)
			if _, err := candidateGraph(cfg, raw); err == nil {
				t.Fatal("accepted an invalid selector table")
			}
		})
	}
	cfg, c := indexedFixture(t)
	raw, _ := json.Marshal(c)
	for _, id := range []string{"null", "-1", "1.25", "4294967296"} {
		bad := bytes.Replace(raw, []byte(`"memberIds":[1,2]`), []byte(`"memberIds":[`+id+`,2]`), 1)
		if _, err := candidateGraph(cfg, bad); err == nil {
			t.Fatalf("accepted %s", id)
		}
	}
}
