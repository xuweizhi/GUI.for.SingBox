package bridge

import (
	"runtime"
	"testing"
	"time"
)

// Simulate the collector flushing and mutating a live minute while two clients
// repeatedly read the same range. A report must be a consistent prefix.
func TestConsistentStatisticsDuringFlush(t *testing.T) {
	s := newStatisticsService(t.TempDir())
	now := time.Now().UTC().Truncate(time.Hour)
	start := now.Add(-2 * time.Hour).Unix()
	query := statisticsQuery{start, now.Unix(), 60}
	report := func() {
		r, err := s.query(query)
		if err != nil {
			t.Error(err)
			return
		}
		var total int64
		vacant := false
		for _, point := range r.Points {
			if point.Upload == 0 {
				vacant = true
				continue
			}
			if vacant || point.Upload > 2 || point.Samples != 1 {
				t.Errorf("inconsistent minute %+v", point)
				return
			}
			total += point.Upload
		}
		if r.Corrupt || r.Total.Upload != total || r.Exits["e"] != total || r.Rules["r"] != total {
			t.Errorf("inconsistent snapshot %+v, expected %d", r.Total, total)
		}
	}
	started := make(chan struct{})
	done := make(chan struct{}, 2)
	for range 2 {
		go func() {
			<-started
			for range 24 {
				report()
				runtime.Gosched()
			}
			done <- struct{}{}
		}()
	}
	close(started)
	for i := range int64(120) {
		s.mu.Lock()
		s.current = statisticsMinute{statisticsBucket: statisticsBucket{Version: 1, At: start + i*60, Upload: 1, Samples: 1}, Rules: map[string]int64{"r": 1}, Exits: map[string]int64{"e": 1}, Detailed: true}
		s.mu.Unlock()
		runtime.Gosched()
		s.mu.Lock()
		s.current.Upload++
		s.current.Rules["r"]++
		s.current.Exits["e"]++
		err := s.flush(now)
		s.mu.Unlock()
		if err != nil {
			t.Errorf("flush: %v", err)
			break
		}
		runtime.Gosched()
	}
	<-done
	<-done
	report()
	r, err := s.query(query)
	if err != nil || r.Total.Upload != 240 || r.Total.Samples != 120 {
		t.Fatal("incorrect final result", r.Total, err)
	}
}
