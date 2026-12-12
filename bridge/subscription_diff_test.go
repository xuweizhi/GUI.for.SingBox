package bridge

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSubscriptionDiff(t *testing.T) {
	before := subscriptionConfig{Proxies: []subscriptionProxyConfig{{ID: "a", Tag: "a"}, {ID: "b", Tag: "b"}, {ID: "c", Tag: "c"}}}
	after := subscriptionConfig{Proxies: []subscriptionProxyConfig{{ID: "b", Tag: "b2"}, {ID: "a", Tag: "a2"}, {ID: "d", Tag: "d"}}}
	old := []map[string]any{{"password": "hidden", "nested": map[string]any{"tag": "A"}}, {"a": 2, "b": 1}, {}}
	next := []map[string]any{{"tag": "b2", "b": 1, "a": 2}, {"password": "hidden", "nested": map[string]any{"tag": "B"}}, {}}
	d := diffSubscription(before, old, after, next)
	data, _ := json.Marshal(d)
	if *d.counts() != (subscriptionCounts{1, 1, 1, 1, false, true}) || d.AlsoRenamed[0] != "a" || d.Renamed[0] != "b" || strings.Contains(string(data), "hidden") {
		t.Fatal(string(data))
	}
	after.LastDiff = d
	if diffSubscription(after, next, after, next).Version != d.Version {
		t.Fatal("identical update created a new revision")
	}
}
