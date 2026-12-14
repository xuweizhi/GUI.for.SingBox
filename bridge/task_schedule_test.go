package bridge

import (
	"testing"
	"time"
)

func TestCronPreviewMatchesRegisteredBackend(t *testing.T) {
	backendFixtureBase(t)
	w := NewApp().taskWorker()
	defer w.stop()
	cases := []struct {
		cron string
		day  time.Weekday
	}{
		{"@daily", -1},
		{"0 0 * * 7", time.Sunday},
		{"0 0 0 * * 1,7 *", -1},
	}
	for _, tc := range cases {
		task := scheduledTaskConfig{ID: "t", Type: "update::all::ruleset", Cron: tc.cron}
		if err := w.reloadTasks([]scheduledTaskConfig{task}); err != nil {
			t.Fatal(err)
		}
		preview, err := w.previewScheduledTask(task, false)
		if err != nil || !preview.Backend || len(preview.Times) != 20 || preview.Zone == "" {
			t.Fatalf("invalid preview for %s: %v %v", tc.cron, preview, err)
		}
		entries := w.scheduler.Entries()
		if len(entries) != 1 || entries[0].Next.UnixMilli() != preview.Times[0] {
			t.Fatalf("wrong first run on %s: %v %v", tc.cron, entries, preview)
		}
		for _, ms := range preview.Times {
			date := time.UnixMilli(ms)
			if date.Hour() != 0 || date.Minute() != 0 || date.Second() != 0 || (tc.day >= 0 && date.Weekday() != tc.day) {
				t.Fatalf("wrong server-local time %v for %q", date, tc.cron)
			}
		}
	}
	for _, spec := range []string{"0 0 0 * * * 2038", "invalid", "0 0 0 31 2 *"} {
		if _, err := w.previewScheduledTask(scheduledTaskConfig{Type: "update::all::ruleset", Cron: spec}, false); err == nil {
			t.Fatalf("accepted invalid or empty schedule %q", spec)
		}
	}
}

func TestClaimReadsCurrentSavedDefinitionExactlyOnce(t *testing.T) {
	backendFixtureBase(t)
	w := NewApp().taskWorker()
	const spec = "0 6 * * *"
	save := func(script string) {
		backendFixtureWrite(t, scheduledTasksFilePath, "- id: task\n  type: script\n  cron: '0 6 * * *'\n  script: "+script+"\n")
	}
	save("initial")
	task, err := w.claimLocalTaskSnapshot("task", spec, 1)
	if err != nil || task == nil || task.Script != "initial" {
		t.Fatal(task, err)
	}
	save("new")
	if claimed, err := w.claimLocalTask("task", spec, 1); err != nil || claimed {
		t.Fatalf("duplicate claim %t %v", claimed, err)
	}
	task, err = w.claimLocalTaskSnapshot("task", spec, 2)
	if err != nil || task == nil || task.Script != "new" {
		t.Fatal(task, err)
	}
	if claimed, err := w.claimLocalTask("task", "changed", 3); err != nil || claimed {
		t.Fatal("claim with stale spec", err)
	}
	backendFixtureWrite(t, scheduledTasksFilePath, "[]")
	if claimed, err := w.claimLocalTask("task", spec, 3); err != nil || claimed {
		t.Fatal("claim for a removed task", err)
	}
}
