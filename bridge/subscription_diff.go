package bridge

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
)

type subscriptionDiff struct {
	// Repeated no-op refreshes reset the per-run counts, but must not erase
	// a pending first change on installations with no previous catalog version.
	VersionChanged bool     `json:"versionChanged,omitempty" yaml:"versionChanged,omitempty"`
	Version        string   `json:"version" yaml:"version"`
	Added          []string `json:"added" yaml:"added"`
	Removed        []string `json:"removed" yaml:"removed"`
	Renamed        []string `json:"renamed" yaml:"renamed"`
	Changed        []string `json:"changed" yaml:"changed"`
	AlsoRenamed    []string `json:"alsoRenamed" yaml:"alsoRenamed"`
	DNS            bool     `json:"dns" yaml:"dns"`
	Reordered      bool     `json:"reordered" yaml:"reordered"`
}
type subscriptionCounts struct {
	Added     int  `json:"added"`
	Removed   int  `json:"removed"`
	Renamed   int  `json:"renamed"`
	Changed   int  `json:"changed"`
	DNS       bool `json:"dns"`
	Reordered bool `json:"reordered"`
}

func (d *subscriptionDiff) counts() *subscriptionCounts {
	if d == nil {
		return nil
	}
	return &subscriptionCounts{len(d.Added), len(d.Removed), len(d.Renamed), len(d.Changed), d.DNS, d.Reordered}
}

func subscriptionParams(node map[string]any) []byte {
	clean := make(map[string]any, len(node))
	for k, v := range node {
		if k != "tag" && k != "__id__" && k != "__tmp__id__" {
			clean[k] = v
		}
	}
	data, _ := json.Marshal(clean)
	return data
}
func diffSubscription(before subscriptionConfig, oldCache []map[string]any, after subscriptionConfig, cache []map[string]any) *subscriptionDiff {
	a, _ := json.Marshal(before.ImportedDns)
	b, _ := json.Marshal(after.ImportedDns)
	d := &subscriptionDiff{Version: rand.Text(), Added: []string{}, Removed: []string{}, Renamed: []string{}, Changed: []string{}, AlsoRenamed: []string{}, DNS: !bytes.Equal(a, b)}
	old := map[string]int{}
	for i, item := range before.Proxies {
		old[item.ID] = i
	}
	last := -1
	for i, item := range after.Proxies {
		j, exists := old[item.ID]
		if !exists {
			d.Added = append(d.Added, item.ID)
			continue
		}
		delete(old, item.ID)
		if j < last {
			d.Reordered = true
		}
		last = j
		renamed := before.Proxies[j].Tag != item.Tag
		if j >= len(oldCache) || i >= len(cache) || !bytes.Equal(subscriptionParams(oldCache[j]), subscriptionParams(cache[i])) {
			d.Changed = append(d.Changed, item.ID)
			if renamed {
				d.AlsoRenamed = append(d.AlsoRenamed, item.ID)
			}
		} else if renamed {
			d.Renamed = append(d.Renamed, item.ID)
		}
	}
	for _, item := range before.Proxies {
		if _, exists := old[item.ID]; exists {
			d.Removed = append(d.Removed, item.ID)
		}
	}
	if before.LastDiff != nil && before.LastDiff.Version != "" && *d.counts() == (subscriptionCounts{}) {
		d.Version = before.LastDiff.Version
		d.VersionChanged = before.LastDiff.VersionChanged || *before.LastDiff.counts() != (subscriptionCounts{})
	}
	return d
}
