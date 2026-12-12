package bridge

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Run with -benchtime=20x. The data set is fixed so query timing excludes ingestion.
func BenchmarkStatisticsMonth(b *testing.B) {
	s := newStatisticsService(b.TempDir())
	end := time.Now().UTC().Truncate(time.Hour)
	start := end.Add(-30 * 24 * time.Hour)
	query := statisticsQuery{start.Unix(), end.Unix(), 3600}
	if err := os.MkdirAll(s.directory, 0700); err != nil {
		b.Fatal(err)
	}
	for hour := start; hour.Before(end); hour = hour.Add(time.Hour) {
		buf := new(bytes.Buffer)
		encoder := json.NewEncoder(buf)
		for minute := range 60 {
			data := statisticsMinute{
				statisticsBucket: statisticsBucket{Version: 1, At: hour.Unix() + int64(minute*60), Seconds: 60, Samples: 6, Upload: 1024, Download: 4096, PeakMemory: 3000000, MemorySamples: 6, MemorySum: 15000000, PeakConnections: 40, ConnectionSamples: 6, ConnectionSum: 120},
				Detailed:         true, Rules: map[string]int64{"domain": 3000, "ip": 1000}, Exits: map[string]int64{"direct": 1000, "node-0123456789abcdef": 3000},
			}
			if err := encoder.Encode(data); err != nil {
				b.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(s.directory, hour.Format(shardLayout)), buf.Bytes(), 0600); err != nil {
			b.Fatal(err)
		}
	}
	durations := make([]time.Duration, 0, b.N)
	b.ResetTimer()
	for range b.N {
		t := time.Now()
		r, err := s.query(query)
		durations = append(durations, time.Since(t))
		if err != nil || len(r.Points) != 720 || r.Total.Seconds != 30*86400 || r.Total.Upload != 43200*1024 {
			b.Fatal("invalid month", err)
		}
	}
	b.StopTimer()
	slices.Sort(durations)
	b.ReportMetric(float64(durations[(len(durations)*95-1)/100])/1e6, "ms/p95")
}
