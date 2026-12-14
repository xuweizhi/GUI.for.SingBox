package bridge

import "testing"

func TestRulesetUpdateRequiresExistingBinary(t *testing.T) {
	backendFixtureBase(t)
	w := NewApp().taskWorker()
	const path = "data/rulesets/demo.srs"
	r := rulesetConfig{ID: "demo", Type: "File", Path: path, URL: path, Format: "binary"}
	if err := saveRulesets([]rulesetConfig{r}); err != nil {
		t.Fatal(err)
	}
	_, err := w.updateRulesetByID(r.ID)
	current, readErr := loadRulesets()
	if readErr != nil || len(current) != 1 {
		t.Fatalf("reload rulesets: %v %v", current, readErr)
	}
	r = current[0]
	if err == nil || r.UpdateTime != 0 {
		t.Errorf("missing local binary accepted: err=%v updateTime=%d", err, r.UpdateTime)
	}
}

func TestRulesetRejectsMissingVersionBeforeReplacingSource(t *testing.T) {
	backendFixtureBase(t)
	w := NewApp().taskWorker()
	const path = "data/rulesets/demo.json"
	const prev = `{"version":3,"rules":[{"domain":"example.invalid"}]}`
	r := rulesetConfig{ID: "demo", Type: "File", Path: path, URL: "data/local/input.json", Format: "source"}
	backendFixtureWrite(t, path, prev)
	backendFixtureWrite(t, r.URL, `{"rules":[{"domain":"another.invalid"}]}`)
	if err := saveRulesets([]rulesetConfig{r}); err != nil {
		t.Fatal(err)
	}
	_, err := w.updateRulesetByID(r.ID)
	current, readErr := loadRulesets()
	if readErr != nil || len(current) != 1 {
		t.Fatalf("reload rulesets: %v %v", current, readErr)
	}
	r = current[0]
	got := backendFixtureRead(t, path)
	if err == nil || r.UpdateTime != 0 || got != prev {
		t.Errorf("ruleset without version replaced previous valid rules: err=%v updateTime=%d file=%q", err, r.UpdateTime, got)
	}
}
