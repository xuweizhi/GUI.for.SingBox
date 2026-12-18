package bridge

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"sort"
	"time"
)

type selectorMember struct {
	Kind  string   `json:"kind"`
	Tag   string   `json:"tag"`
	Key   string   `json:"key"`
	Chain []string `json:"chain"`
}
type selectorIdentity struct {
	selectorMember
	Members   []selectorMember `json:"members,omitempty"`   // v1
	MemberIDs []uint32         `json:"memberIds,omitempty"` // v2, one-based
	table     []selectorMember // valid only after checking every ID against the actual group
}

func (m selectorMember) matches(other selectorMember) bool {
	return m.Key != "" && m.Kind == other.Kind && m.Key == other.Key && slices.Equal(m.Chain, other.Chain)
}
func (s *selectorIdentity) memberCount() int {
	if s.table != nil {
		return len(s.MemberIDs)
	}
	return len(s.Members)
}
func (s *selectorIdentity) memberAt(i int) selectorMember {
	if s.table != nil {
		return s.table[s.MemberIDs[i]-1]
	}
	return s.Members[i]
}
func (s selectorIdentity) member(tag string) selectorMember {
	for i := range s.memberCount() {
		m := s.memberAt(i)
		if m.Tag == tag {
			return m
		}
	}
	return selectorMember{}
}

type selectionCatalog struct {
	ConfigDigest       string              `json:"configDigest"`
	ProfileID          string              `json:"profileId"`
	SelectionVersion   int                 `json:"selectionVersion"`
	Selectors          []selectorIdentity  `json:"selectors"`
	SelectorMembers    []selectorMember    `json:"selectorMembers,omitempty"`
	Nodes              [][2]string         `json:"nodes"`
	RuntimeDefaults    map[string]string   `json:"runtimeDefaults"`
	RuntimeDefaultKeys map[string]string   `json:"runtimeDefaultKeys"`
	ProfileDigest      string              `json:"profileDigest"`
	BaseDigest         string              `json:"selectionBaseDigest"`
	Retired            map[string][]string `json:"retiredTags"`
	Versions           map[string]string   `json:"subscriptionVersions"`
}
type selectorOrigin struct {
	Subscription string   `json:"subscription,omitempty"`
	Via          []string `json:"via,omitempty"`
}
type selectorIssue struct {
	Previous  []string        `json:"previous"`
	Origin    *selectorOrigin `json:"origin,omitempty"`
	Proposed  *selectorOrigin `json:"proposed,omitempty"`
	Group     string          `json:"group"`
	Current   string          `json:"current"`
	Suggested string          `json:"suggested,omitempty"`
	Reason    string          `json:"reason"`
	Members   []string        `json:"members"`
}
type selectionReview struct {
	Token  string          `json:"token"`
	Groups []selectorIssue `json:"groups"`
}
type selectionApproval struct {
	Token   string            `json:"token"`
	Choices selectorPositions `json:"choices"`
}
type selectorPlan struct {
	renamed  []selectorIssue
	Before   selectorPositions
	Expected selectorPositions
	Manual   selectorPositions
	Review   *selectionReview
	Defaults map[string]string
	Retired  map[string][]string
}

type selectorGraph struct {
	root       map[string]any
	nodes      map[string]map[string]any
	groups     map[string][]string
	identities map[string]selectorIdentity
	catalog    selectionCatalog
	valid      bool
}

func parseDocument(data []byte) (map[string]any, error) {
	var doc map[string]any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(&doc); err != nil || doc == nil || !json.Valid(data) {
		return nil, errors.New("invalid runtime configuration")
	}
	return doc, nil
}
func canonicalDigest(doc map[string]any) string {
	raw, _ := json.Marshal(doc)
	return digestBytes(raw)
}
func configMD5(raw []byte) string { return fmt.Sprintf("%x", md5.Sum(raw)) }
func selectorGraphFor(config, catalog []byte) (*selectorGraph, error) {
	doc, err := parseDocument(config)
	if err != nil {
		return nil, err
	}
	g := &selectorGraph{root: doc, nodes: map[string]map[string]any{}, groups: map[string][]string{}, identities: map[string]selectorIdentity{}}
	for _, field := range []string{"outbounds", "endpoints"} {
		entries, _ := doc[field].([]any)
		for _, entry := range entries {
			n, _ := entry.(map[string]any)
			tag, _ := n["tag"].(string)
			if tag == "" {
				continue
			}
			if g.nodes[tag] != nil {
				return nil, errors.New("duplicate runtime tag")
			}
			g.nodes[tag] = n
			if n["type"] == "selector" {
				members, _ := n["outbounds"].([]any)
				list := make([]string, 0, len(members))
				seen := make(map[string]bool, len(members))
				for _, raw := range members {
					member, _ := raw.(string)
					if member == "" || seen[member] {
						return nil, errors.New("invalid selector member")
					}
					seen[member] = true
					list = append(list, member)
				}
				g.groups[tag] = list
			}
		}
	}
	c := &g.catalog
	if json.Unmarshal(catalog, c) != nil {
		g.catalog = selectionCatalog{}
		return g, nil
	}
	if c.ConfigDigest != configMD5(config) || len(g.groups) != len(c.Selectors) {
		return g, nil
	}
	g.valid = g.bindSelectors()
	return g, nil
}

// Validate references against the staged configuration, never against counts
// provided by the catalog alone. Keep the ID slices and a single shared table:
// decoding v2 does not allocate a copy of each identity for every group.
func (g *selectorGraph) bindSelectors() bool {
	c := &g.catalog
	indexed := c.SelectionVersion == 2
	if (!indexed && (c.SelectionVersion != 1 || c.SelectorMembers != nil)) || len(c.SelectorMembers) > len(g.nodes) {
		return false
	}
	keys := make(map[string]string, len(c.Nodes))
	for _, e := range c.Nodes {
		if _, exists := keys[e[0]]; e[0] == "" || exists {
			return false
		}
		keys[e[0]] = e[1]
	}
	valid := func(m selectorMember) bool {
		if g.nodes[m.Tag] == nil || g.nodes[m.Tag]["type"] != m.Kind {
			return false
		}
		builtin := (m.Tag == "direct" || m.Tag == "block") && m.Kind == m.Tag && m.Key == fmt.Sprintf(`["builtin",%q]`, m.Tag)
		return builtin || keys[m.Tag] == m.Key
	}
	seen := make(map[string]bool, len(c.SelectorMembers))
	for _, member := range c.SelectorMembers {
		if seen[member.Tag] || !valid(member) {
			return false
		}
		seen[member.Tag] = true
	}
	for _, group := range c.Selectors {
		members, ok := g.groups[group.Tag]
		if !ok || group.Kind != "selector" || g.identities[group.Tag].Tag != "" || keys[group.Tag] != group.Key {
			return false
		}
		if indexed {
			if group.Members != nil || len(members) != len(group.MemberIDs) {
				return false
			}
			for i, id := range group.MemberIDs {
				if id == 0 || uint64(id) > uint64(len(c.SelectorMembers)) || c.SelectorMembers[id-1].Tag != members[i] {
					return false
				}
				delete(seen, members[i])
			}
			group.table = c.SelectorMembers
		} else {
			if group.MemberIDs != nil || len(members) != len(group.Members) {
				return false
			}
			for i, m := range group.Members {
				if members[i] != m.Tag || !valid(m) {
					return false
				}
			}
		}
		g.identities[group.Tag] = group
	}
	return len(seen) == 0
}

func candidateGraph(config, catalog []byte) (*selectorGraph, error) {
	g, err := selectorGraphFor(config, catalog)
	if err != nil || g.catalog.ProfileID == "" {
		return nil, errors.New("configuration catalog mismatch")
	}
	// A valid graph has already verified the configuration digest. Older
	// catalogs can lack selection data and still describe a valid document.
	if !g.valid && (g.catalog.SelectionVersion >= 2 || g.catalog.SelectorMembers != nil || g.catalog.ConfigDigest != configMD5(config)) {
		return nil, errors.New("configuration catalog mismatch")
	}
	return g, nil
}

func (g *selectorGraph) cache() (bool, string, string) {
	exp, _ := g.root["experimental"].(map[string]any)
	cache, _ := exp["cache_file"].(map[string]any)
	enabled, _ := cache["enabled"].(bool)
	id, _ := cache["cache_id"].(string)
	path, _ := cache["path"].(string)
	return enabled, id, path
}

// Compare actual parameters, not only IDs. The subscription matcher can
// retain an ID by name alone. A changed upstream leaf also requires review.
func sameRuntimeMember(old, next *selectorGraph, from, to string) bool {
	seen := map[string]bool{}
	for from != "" && to != "" {
		if seen[from] {
			return false
		}
		seen[from] = true
		a, b := old.nodes[from], next.nodes[to]
		if a == nil || b == nil || a["type"] != b["type"] {
			return false
		}
		if a["type"] == "selector" || a["type"] == "urltest" {
			return from == to
		}
		left, right := maps.Clone(a), maps.Clone(b)
		for _, k := range []string{"tag", "detour"} {
			delete(left, k)
			delete(right, k)
		}
		if !reflect.DeepEqual(left, right) {
			return false
		}
		from, _ = a["detour"].(string)
		to, _ = b["detour"].(string)
	}
	return from == to
}

func (g *selectorGraph) removeDefaults() bool {
	if !g.valid || len(g.catalog.RuntimeDefaults) == 0 || g.catalog.BaseDigest == "" {
		return false
	}
	for tag, value := range g.catalog.RuntimeDefaults {
		group := g.identities[tag]
		if group.Key == "" || g.catalog.RuntimeDefaultKeys[tag] != group.Key || !slices.Contains(g.groups[tag], value) || g.nodes[tag]["default"] != value {
			return false
		}
		delete(g.nodes[tag], "default")
	}
	return canonicalDigest(g.root) == g.catalog.BaseDigest
}

func equivalentGenerated(active, generated, catalog []byte) bool {
	if equivalentConfig(active, generated) {
		return true
	}
	g, err := selectorGraphFor(active, catalog)
	if err != nil || !g.removeDefaults() {
		return false
	}
	doc, err := parseDocument(generated)
	return err == nil && reflect.DeepEqual(g.root, doc)
}

// If cached selections survive a rename they may take precedence over the
// configured default on a later refresh. Never reintroduce those aliases
// unattended. Keep a bounded history and fail closed once history is full.
const maxRetired = 256

func initialSelection(g *selectorGraph, tag string) string {
	if v, _ := g.nodes[tag]["default"].(string); v != "" {
		return v
	}
	if len(g.groups[tag]) == 0 {
		return ""
	}
	return g.groups[tag][0]
}
func planSelectorContinuity(old, next *selectorGraph, current selectorPositions) *selectorPlan {
	p := &selectorPlan{Before: current, Expected: selectorPositions{}, Defaults: map[string]string{}, Retired: map[string][]string{}}
	cache, id, path := old.cache()
	enabled, nextID, nextPath := next.cache()
	groups := make([]string, 0, len(current))
	for tag := range current {
		groups = append(groups, tag)
	}
	sort.Strings(groups)
	for _, tag := range groups {
		chosen := current[tag]
		before, after := old.identities[tag], next.identities[tag]
		values := next.groups[tag]
		selected := before.member(chosen)
		issue := selectorIssue{Group: tag, Current: chosen, Previous: old.groups[tag], Members: values, Origin: old.origin(selected)}
		previousMatches := 0
		for i := range before.memberCount() {
			if selected.matches(before.memberAt(i)) {
				previousMatches++
			}
		}
		matches := 0
		for i := range after.memberCount() {
			m := after.memberAt(i)
			if selected.matches(m) {
				matches++
				issue.Suggested = m.Tag
			}
		}
		if matches != 1 || previousMatches != 1 {
			issue.Suggested = ""
		}
		target := issue.Suggested
		if target != "" {
			issue.Proposed = next.origin(after.member(target))
		}
		def, _ := next.nodes[tag]["default"].(string)
		fallback := def
		if fallback == "" && len(values) > 0 {
			fallback = values[0]
		}
		retired := slices.Clone(old.catalog.Retired[tag])
		blocked := len(retired) >= maxRetired
		if cache {
			for _, name := range retired {
				if name != chosen && slices.Contains(values, name) {
					blocked = true
				}
			}
			if !slices.Contains(values, chosen) && !slices.Contains(retired, chosen) && len(retired) < maxRetired {
				retired = append(retired, chosen)
			}
			if len(retired) > 0 {
				p.Retired[tag] = retired
			}
		}
		// Selecting the initial member (even explicitly) need not write the
		// cache. A reorder must therefore be safe with an empty cache, too.
		initial := chosen == initialSelection(old, tag)
		needsDefault := target != fallback && (!enabled || chosen != target || initial || old.catalog.RuntimeDefaults[tag] != "")
		if cache && initial {
			// A stale cache value can be invisible when the current default is
			// selected. Do not add a possible cached alias without confirmation.
			previous := make(map[string]bool, len(old.groups[tag]))
			for _, name := range old.groups[tag] {
				previous[name] = true
			}
			for _, name := range values {
				if name != target && !previous[name] {
					blocked = true
					break
				}
			}
		}
		switch {
		case !old.valid || !next.valid || old.catalog.ProfileID != next.catalog.ProfileID || selected.Key == "" || !before.matches(after.selectorMember):
			issue.Reason = "selectionUnknown"
		case cache != enabled || cache && (id != nextID || path != nextPath):
			issue.Reason = "selectionConflict"
		case target == "":
			issue.Reason = "selectionMissing"
		case target != chosen && next.nodes[chosen] != nil:
			issue.Reason = "selectionReused"
		case !sameRuntimeMember(old, next, chosen, target):
			issue.Reason = "selectionChanged"
		case blocked || needsDefault && def != "":
			issue.Reason = "selectionConflict"
		default:
			p.Expected[tag] = target
			if target != chosen {
				p.renamed = append(p.renamed, issue)
			}
			if needsDefault {
				p.Defaults[tag] = target
			}
		}
		if issue.Reason != "" {
			if issue.Reason == "selectionChanged" || issue.Reason == "selectionUnknown" {
				issue.Suggested = ""
				issue.Proposed = nil
			}
			if p.Review == nil {
				p.Review = &selectionReview{}
			}
			p.Review.Groups = append(p.Review.Groups, issue)
		}
	}
	return p
}

// The candidate is generated once. Approvals cannot outlive this process, or
// be used for a different staged document, source revision, session or PID.
func (a *App) approveSelection(p *selectorPlan, req coreApplyRequest, config, oldCatalog []byte) bool {
	approval := req.Approval
	if p.Review == nil {
		return approval == nil
	}
	if req.Automatic {
		return false
	}
	proof, _ := json.Marshal([]any{req.owner, req.Operation, req.Expected, req.Revisions, req.Profile, req.Subscription, digestBytes(config), digestBytes(oldCatalog), digestBytes(req.Catalog), p.Before, p.Review.Groups})
	if approval == nil {
		if a.selectionTickets == nil {
			a.selectionTickets = map[string]selectionTicket{}
		}
		if len(a.selectionTickets) >= 64 {
			return false
		}
		p.Review.Token = rand.Text()
		a.selectionTickets[req.Operation] = selectionTicket{
			owner: req.owner, token: p.Review.Token, proof: digestBytes(proof), config: digestBytes(config),
			session: req.session, until: time.Now().Add(5 * time.Minute),
		}
		return false
	}
	ticket := a.selectionTickets[req.Operation]
	if ticket.owner != req.owner {
		return false
	}
	delete(a.selectionTickets, req.Operation)
	if ticket.token == "" || ticket.token != approval.Token || !ticket.live(time.Now()) || digestBytes(proof) != ticket.proof {
		return false
	}
	p.Manual = selectorPositions{}
	for _, group := range p.Review.Groups {
		name := approval.Choices[group.Group]
		if len(group.Members) == 0 {
			if name != "" {
				return false
			}
			continue
		}
		if name == "" || !slices.Contains(group.Members, name) {
			return false
		}
		p.Manual[group.Group] = name
		p.Expected[group.Group] = name
	}
	return len(p.Manual) == len(approval.Choices)
}

func (p *selectorPlan) prepareCandidate(next *selectorGraph, config, raw []byte) ([]byte, []byte, error) {
	for tag, value := range p.Manual {
		if _, explicit := next.nodes[tag]["default"]; next.valid && !explicit && initialSelection(next, tag) != value {
			p.Defaults[tag] = value
		}
	}
	if len(p.Defaults) == 0 && len(p.Retired) == 0 {
		return config, raw, nil
	}
	// Preserve extensions and avoid expanding all member IDs into interface values.
	catalog, err := catalogFields(raw)
	if err != nil {
		return nil, nil, err
	}
	if len(p.Defaults) > 0 {
		catalog["selectionBaseDigest"], _ = json.Marshal(canonicalDigest(next.root))
		keys := map[string]string{}
		for tag, value := range p.Defaults {
			keys[tag] = next.identities[tag].Key
			if _, explicit := next.nodes[tag]["default"]; explicit {
				return nil, nil, errors.New("selector default already set")
			}
			next.nodes[tag]["default"] = value
		}
		config, err = json.MarshalIndent(next.root, "", "  ")
		if err != nil {
			return nil, nil, err
		}
		catalog["configDigest"], _ = json.Marshal(configMD5(config))
		catalog["runtimeDefaults"], _ = json.Marshal(p.Defaults)
		catalog["runtimeDefaultKeys"], _ = json.Marshal(keys)
	}
	if len(p.Retired) > 0 {
		catalog["retiredTags"], _ = json.Marshal(p.Retired)
	}
	raw, err = json.Marshal(catalog)
	return config, raw, err
}

func verifyPositions(pid int, config []byte, expected selectorPositions) bool {
	if expected == nil {
		return true
	}
	actual, err := readSelections(pid, config)
	if err != nil {
		return false
	}
	for group, member := range expected {
		if actual[group] != member {
			return false
		}
	}
	return true
}

func (a *App) prepareSelection(req coreApplyRequest, oldConfig, oldCatalog []byte, next *selectorGraph) (*selectorPlan, error) {
	var oldIDs struct {
		ProfileID            string
		SubscriptionVersions map[string]string
		RuntimeDefaults      map[string]string
		Retired              map[string][]string `json:"retiredTags"`
	}
	_ = json.Unmarshal(oldCatalog, &oldIDs)
	newIDs := &next.catalog
	// Re-generating the same profile removes the temporary defaults. Re-evaluate
	// them against the live selection. A patch of the installed document already
	// carries the overlay, and switching profiles has its own intent.
	same := oldIDs.ProfileID != "" && oldIDs.ProfileID == newIDs.ProfileID
	update := req.Subscription || same && !maps.Equal(oldIDs.SubscriptionVersions, newIDs.Versions)
	carry := same && (len(oldIDs.RuntimeDefaults) != 0 || len(oldIDs.Retired) != 0) &&
		len(newIDs.RuntimeDefaults) == 0 && len(newIDs.Retired) == 0
	if !update && !carry && req.Approval == nil {
		return nil, nil
	}
	old, err := selectorGraphFor(oldConfig, oldCatalog)
	if err != nil {
		return nil, err
	}
	if !old.valid && req.original != nil {
		old = legacySelectorGraph(old, oldConfig, oldCatalog, *req.original)
	}
	current, err := readSelections(req.Expected.PID, oldConfig)
	if err != nil {
		return nil, errors.New("selectionUnknown")
	}
	if req.StartSelection != nil && *req.StartSelection == "" {
		return nil, errors.New("selectionUnknown")
	}
	if req.StartSelection != nil && *req.StartSelection != positionStamp(req.Expected, current) {
		return nil, errSelectionChanged
	}
	if carry && !update {
		for group := range current {
			// Respect a newly configured, explicit default. Unrelated groups
			// do not have an overlay to carry forward.
			previousDefault, _ := old.nodes[group]["default"].(string)
			nextDefault, _ := next.nodes[group]["default"].(string)
			if oldIDs.RuntimeDefaults[group] == "" && len(oldIDs.Retired[group]) == 0 ||
				nextDefault != "" && (oldIDs.RuntimeDefaults[group] != "" || nextDefault != previousDefault) {
				delete(current, group)
			}
		}
	}
	if len(current) == 0 {
		if req.Approval != nil {
			return nil, errors.New("approvalExpired")
		}
		return nil, nil
	}
	p := planSelectorContinuity(old, next, current)
	if len(p.renamed) > 0 && !testedSelectionVersion(req.Expected.PID) {
		for _, issue := range p.renamed {
			delete(p.Defaults, issue.Group)
			delete(p.Expected, issue.Group)
			issue.Reason = "selectionUntested"
			if p.Review == nil {
				p.Review = &selectionReview{}
			}
			p.Review.Groups = append(p.Review.Groups, issue)
		}
	}
	return p, nil
}

var errSelectionChanged = errors.New("selectionChanged")

func testedSelectionVersion(pid int) bool {
	launch := launchSettings()
	path := resolvePath(launch.Path)
	loaded, e1 := os.Stat(fmt.Sprintf("/proc/%d/exe", pid))
	disk, e2 := os.Stat(path)
	if e1 != nil || e2 != nil || !os.SameFile(loaded, disk) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	version, err := verifyImage(ctx, path, launch, false)
	return err == nil && (version == "1.14.4" || version == "1.15.0-alpha.13")
}

func catalogFields(raw []byte) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, errors.New("invalid runtime configuration")
	}
	return fields, nil
}

func rebindCatalog(catalog, config []byte) ([]byte, error) {
	obj, err := catalogFields(catalog)
	if err != nil {
		return nil, err
	}
	obj["configDigest"], _ = json.Marshal(configMD5(config))
	return json.Marshal(obj)
}

func legacySelectorGraph(old *selectorGraph, config, raw []byte, original generatedDocument) *selectorGraph {
	// Never reconstruct a catalog that was explicitly invalidated by a
	// script or plugin. Only a snapshot taken before the download is trusted.
	var metadata map[string]json.RawMessage
	if json.Unmarshal(raw, &metadata) != nil || metadata["selectionVersion"] != nil || metadata["nodes"] == nil || metadata["configDigest"] == nil || old.catalog.ConfigDigest != configMD5(config) || !equivalentConfig(config, []byte(original.Text)) {
		return old
	}
	g, err := selectorGraphFor([]byte(original.Text), original.Catalog)
	if err != nil || !g.valid || g.catalog.ProfileID == "" || g.catalog.ProfileID != old.catalog.ProfileID || !slices.Equal(g.catalog.Nodes, old.catalog.Nodes) || !maps.Equal(g.catalog.Versions, old.catalog.Versions) || (old.catalog.ProfileDigest != "" && old.catalog.ProfileDigest != g.catalog.ProfileDigest) {
		return old
	}
	return g
}

func (g *selectorGraph) origin(m selectorMember) *selectorOrigin {
	var parts []string
	var o selectorOrigin
	if json.Unmarshal([]byte(m.Key), &parts) == nil && len(parts) == 3 && parts[0] == "subscription" {
		o.Subscription = parts[1]
	}
	// Get chain display names from the actual detour edges. Never parse tag
	// decorations or return endpoint parameters, URLs or credentials.
	next := m.Tag
	for range m.Chain {
		via, _ := g.nodes[next]["detour"].(string)
		if via == "" {
			break
		}
		o.Via = append(o.Via, via)
		next = via
	}
	if o.Subscription == "" && len(o.Via) == 0 {
		return nil
	}
	return &o
}
