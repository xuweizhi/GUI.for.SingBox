package bridge

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	cron "github.com/robfig/cron/v3"
)

// Accept Croner's equivalent forms without silently discarding a year constraint.
func normalizeScheduledTaskSpec(spec string) (string, error) {
	spec = strings.TrimSpace(spec)
	switch strings.ToLower(spec) {
	case "@yearly", "@annually":
		return "0 0 0 1 1 *", nil
	case "@monthly":
		return "0 0 0 1 * *", nil
	case "@weekly":
		return "0 0 0 * * 0", nil
	case "@daily", "@midnight":
		return "0 0 0 * * *", nil
	case "@hourly":
		return "0 0 * * * *", nil
	}
	fields := strings.Fields(spec)
	if len(fields) == 7 && fields[6] == "*" {
		fields = fields[:6]
	}
	if len(fields) == 5 {
		fields = append([]string{"0"}, fields...)
	}
	if len(fields) != 6 {
		return "", fmt.Errorf("unsupported cron field count: %d", len(fields))
	}
	days := strings.Split(fields[5], ",")
	for i, day := range days {
		if day == "7" {
			days[i] = "0"
		}
	}
	fields[5] = strings.Join(days, ",")
	return strings.Join(fields, " "), nil
}

type scheduledTaskPreview struct {
	Backend bool    `json:"backend"`
	Zone    string  `json:"zone"`
	Times   []int64 `json:"times"`
	Reason  string  `json:"reason,omitempty"`
}

// Use the same parser and time zone as the running scheduler. Return instants,
// not server-local date strings, to browsers in a different time zone.
func (w *scheduledTaskWorkerSupervisor) previewScheduledTask(task scheduledTaskConfig, saved bool) (scheduledTaskPreview, error) {
	var preview scheduledTaskPreview
	if saved {
		tasks, err := loadScheduledTasks()
		if err != nil {
			return preview, err
		}
		index := slices.IndexFunc(tasks, func(item scheduledTaskConfig) bool { return item.ID == task.ID })
		if index < 0 || tasks[index].Cron != task.Cron {
			return preview, errors.New("task changed, refresh and retry")
		}
		task = tasks[index]
	}
	if !w.supportsType(task.Type) || !w.info().Available {
		preview.Reason = "unsupported"
		return preview, nil
	}
	if err := w.validateBackendTaskSupport(task); err != nil {
		preview.Reason = err.Error()
		return preview, nil
	}
	spec, err := normalizeScheduledTaskSpec(task.Cron)
	if err != nil {
		return preview, err
	}
	parser := cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	schedule, err := parser.Parse(spec)
	if err != nil {
		return preview, err
	}
	if saved && !task.Disabled && !slices.Contains(w.info().ManagedTaskIDs, task.ID) {
		preview.Reason = "unregistered"
		return preview, nil
	}
	preview.Backend = true
	now := time.Now()
	preview.Zone = now.Location().String()
	if preview.Zone == "Local" {
		preview.Zone = now.Format("MST -07:00")
	}
	for range 20 {
		now = schedule.Next(now)
		if now.IsZero() {
			break
		}
		preview.Times = append(preview.Times, now.UnixMilli())
	}
	if len(preview.Times) == 0 {
		return preview, errors.New("no upcoming schedule")
	}
	return preview, nil
}

func (w *scheduledTaskWorkerSupervisor) executeScheduledTask(scheduler *cron.Cron, id, spec string) error {
	w.mu.Lock()
	current := w.scheduler == scheduler
	w.mu.Unlock()
	if !current {
		return nil
	}
	_, err := w.executeTask(scheduledTaskConfig{ID: id, Cron: spec})
	return err
}
