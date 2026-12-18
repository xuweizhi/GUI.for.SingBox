package bridge

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestFinalRulesetReferences(t *testing.T) {
	data, err := os.ReadFile("testdata/ruleset-references.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Error string
		Config      json.RawMessage
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			err := validateRulesetReferences(tc.Config)
			if (err == nil) != (tc.Error == "") || err != nil && !strings.Contains(err.Error(), tc.Error) {
				t.Fatalf("wanted %s, got %v", tc.Error, err)
			}
		})
	}
	backendFixtureBase(t)
	launch := launchSettings()
	raw := []byte(`{"route":{"rules":[{"rules":[{"rule_set":"lost"}]}]}}`)
	if err := validateCandidate(launch, raw); err == nil || !strings.Contains(err.Error(), "route.rules[0].rules[0].rule_set") {
		t.Fatalf("expected early rejection, got %v", err)
	}
	for _, extra := range [][]string{{"-C", "data/extra"}, {"-cother.json"}, {"--config-directory=/test"}} {
		if err := validateInstalledReferences(append(launch.Args, extra...)); !errors.Is(err, errExtraConfig) {
			t.Fatalf("extra source %v: %v", extra, err)
		}
	}
	deep := strings.Repeat(`{"rules":[`, 66) + "{}" + strings.Repeat("]}", 66)
	if err := validateRulesetReferences([]byte(`{"route":{"rules":[` + deep + `]}}`)); err == nil || !strings.Contains(err.Error(), "analysisLimit") {
		t.Fatal(err)
	}
}
