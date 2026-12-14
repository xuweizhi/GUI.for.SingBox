package bridge

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

type statisticsOptions struct {
	Enabled  bool `json:"enabled"`
	Details  bool `json:"details"`
	Days     int  `json:"days"`
	LimitMiB int  `json:"limitMiB"`
}

func (o statisticsOptions) valid() bool {
	return (o.Days == 1 || o.Days == 7 || o.Days == 30) && o.LimitMiB >= 1 && o.LimitMiB <= 128
}

type statisticsStatus struct {
	Options statisticsOptions `json:"options"`
	State   string            `json:"state"`
	Version string            `json:"version"`
	Last    int64             `json:"last"`
	Oldest  int64             `json:"oldest"`
	Bytes   int64             `json:"bytes"`
}

type statisticsBucket struct {
	Version           int   `json:"v"`
	At                int64 `json:"at"`
	Seconds           int64 `json:"seconds"`
	Samples           int64 `json:"samples"`
	Upload            int64 `json:"upload"`
	Download          int64 `json:"download"`
	PeakMemory        int64 `json:"peakMemory"`
	MemorySamples     int64 `json:"memorySamples"`
	MemorySum         int64 `json:"memorySum"`
	PeakConnections   int64 `json:"peakConnections"`
	ConnectionSamples int64 `json:"connectionSamples"`
	ConnectionSum     int64 `json:"connectionSum"`
}

type statisticsMinute struct {
	statisticsBucket
	Rules     map[string]int64 `json:"rules,omitempty"`
	Exits     map[string]int64 `json:"exits,omitempty"`
	Detailed  bool             `json:"detailed,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
}

type statisticsQuery struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
	Step  int64 `json:"step"`
}
type statisticsReport struct {
	Points    []statisticsBucket `json:"points"`
	Total     statisticsBucket   `json:"total"`
	Rules     map[string]int64   `json:"rules"`
	Exits     map[string]int64   `json:"exits"`
	Truncated bool               `json:"truncated"`
	Detailed  bool               `json:"detailed"`
	Corrupt   bool               `json:"corrupt"`
}

type statisticsService struct {
	mu         sync.Mutex
	querySlots chan struct{}
	directory  string
	settings   string
	status     statisticsStatus
	previous   *statisticsSample
	current    statisticsMinute
	generation uint64
	wake       chan struct{}
}

func newStatisticsService(root string) *statisticsService {
	s := &statisticsService{directory: filepath.Join(root, "statistics"), settings: filepath.Join(root, "statistics-settings.json"), wake: make(chan struct{}, 1), querySlots: make(chan struct{}, 2)}
	s.status = statisticsStatus{State: "off", Version: rand.Text(), Options: statisticsOptions{Days: 7, LimitMiB: 128}}
	var o statisticsOptions
	if data, err := os.ReadFile(s.settings); err == nil && json.Unmarshal(data, &o) == nil && o.valid() {
		s.status.Options = o
	}
	if s.status.Options.Enabled {
		s.status.State = "waiting"
	}
	if err := s.cleanup(time.Now()); err != nil {
		s.status.State = "storage"
	}
	return s
}

const shardLayout = "2006010215.jsonl"

type statisticsShard struct {
	path string
	hour time.Time
	size int64
	info os.FileInfo
}

func (s *statisticsService) shards() ([]statisticsShard, error) {
	entries, err := os.ReadDir(s.directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []statisticsShard
	for _, e := range entries {
		hour, err := time.Parse(shardLayout, e.Name())
		if err != nil || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		files = append(files, statisticsShard{filepath.Join(s.directory, e.Name()), hour, info.Size(), info})
	}
	return files, nil
}

func (s *statisticsService) cleanup(now time.Time) error {
	files, err := s.shards()
	if err != nil {
		return err
	}
	var size int64
	for _, file := range files {
		size += file.size
	}
	cutoff := now.Add(-time.Duration(s.status.Options.Days) * 24 * time.Hour)
	s.status.Oldest = 0
	for _, file := range files {
		end := file.hour.Add(time.Hour)
		if !end.After(cutoff) || (size > int64(s.status.Options.LimitMiB)<<20 && !end.After(now)) {
			if err := os.Remove(file.path); err != nil {
				return err
			}
			size -= file.size
		} else if s.status.Oldest == 0 {
			s.status.Oldest = file.hour.Unix()
		}
	}
	s.status.Bytes = size
	return nil
}

func (s *statisticsService) flush(now time.Time) error {
	if s.current.Samples == 0 {
		return nil
	}
	if err := os.MkdirAll(s.directory, 0700); err != nil {
		return err
	}
	path := filepath.Join(s.directory, time.Unix(s.current.At, 0).UTC().Format(shardLayout))
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return errors.New("invalid statistics file")
	}
	line, err := json.Marshal(s.current)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	// A damaged final line must not swallow the next bucket.
	if info, e := f.Stat(); e == nil && info.Size() > 0 {
		var last [1]byte
		if _, e := f.ReadAt(last[:], info.Size()-1); e != nil || last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	_, err = f.Write(append(line, '\n'))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	s.current = statisticsMinute{}
	if closeErr != nil {
		return closeErr
	}
	return s.cleanup(now)
}

func (s *statisticsService) getStatus() statisticsStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.status
	if out.Oldest == 0 {
		out.Oldest = s.current.At
	}
	return out
}
func (s *statisticsService) resetBaseline() {
	s.previous = nil
	s.generation++
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *statisticsService) configure(o statisticsOptions, version string) (statisticsStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if version == "" || version != s.status.Version {
		return s.status, errors.New("statistics settings changed; reload before saving")
	}
	if !o.valid() {
		return s.status, errors.New("invalid statistics options")
	}
	data, err := json.Marshal(o)
	if err != nil || atomicWriteFile(s.settings, data, 0600) != nil {
		return s.status, errors.New("statistics settings unavailable")
	}
	if s.status.Options.Enabled != o.Enabled || s.status.Options.Details != o.Details {
		s.resetBaseline()
		s.status.State = "off"
		if o.Enabled {
			s.status.State = "waiting"
		}
	}
	s.status.Options = o
	s.status.Version = rand.Text()
	if s.flush(time.Now()) != nil || s.cleanup(time.Now()) != nil {
		s.status.State = "storage"
	}
	return s.status, nil
}

func (s *statisticsService) clear(confirmed bool, version string) (statisticsStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !confirmed || version != s.status.Version {
		return s.status, errors.New("refresh statistics before clearing")
	}
	files, err := s.shards()
	if err != nil {
		return s.status, errors.New("statistics unavailable")
	}
	s.status.Version = rand.Text()
	s.current = statisticsMinute{}
	s.status.Last = 0
	s.resetBaseline()
	s.status.State = "off"
	if s.status.Options.Enabled {
		s.status.State = "waiting"
	}
	for _, file := range files {
		if os.Remove(file.path) != nil {
			s.status.State = "storage"
			_ = s.cleanup(time.Now())
			return s.status, errors.New("statistics cleanup failed")
		}
	}
	s.status.Bytes = 0
	s.status.Oldest = 0
	return s.status, nil
}

func (b *statisticsBucket) merge(m statisticsBucket) {
	b.Samples += m.Samples
	b.Seconds += m.Seconds
	b.Upload += m.Upload
	b.Download += m.Download
	b.MemorySamples += m.MemorySamples
	b.MemorySum += m.MemorySum
	b.ConnectionSamples += m.ConnectionSamples
	b.ConnectionSum += m.ConnectionSum
	b.PeakMemory = max(b.PeakMemory, m.PeakMemory)
	b.PeakConnections = max(b.PeakConnections, m.PeakConnections)
}
func foldStatistics(values map[string]int64, limit int) bool {
	if len(values) <= limit {
		return false
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		if key != "other" {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	slices.SortStableFunc(keys, func(a, b string) int {
		if values[a] > values[b] {
			return -1
		}
		if values[a] < values[b] {
			return 1
		}
		return 0
	})
	for _, key := range keys[limit-1:] {
		values["other"] += values[key]
		delete(values, key)
	}
	return true
}

func (s *statisticsService) query(q statisticsQuery) (statisticsReport, error) {
	var r statisticsReport
	if q.Start <= 0 || q.End <= q.Start || q.End-q.Start > 30*86400 || q.Start%60 != 0 || q.End%60 != 0 ||
		(q.Step != 60 && q.Step != 900 && q.Step != 3600) || q.End-q.Start > q.Step*1500 {
		return r, errors.New("invalid statistics range or interval")
	}
	select {
	case s.querySlots <- struct{}{}:
		defer func() { <-s.querySlots }()
	default:
		return r, errors.New("statistics query busy")
	}
	// The writer appends completed minutes. Capture the boundary between disk
	// and memory once, then allow collection to continue during JSON decoding.
	s.mu.Lock()
	files, err := s.shards()
	version := s.status.Version
	current := s.current
	current.Rules = maps.Clone(current.Rules)
	current.Exits = maps.Clone(current.Exits)
	s.mu.Unlock()
	if err != nil {
		return r, errors.New("statistics unavailable")
	}
	r.Points = make([]statisticsBucket, (q.End-q.Start+q.Step-1)/q.Step)
	r.Rules = map[string]int64{}
	r.Exits = map[string]int64{}
	for i := range r.Points {
		r.Points[i].At = q.Start + int64(i)*q.Step
	}
	add := func(m statisticsMinute) {
		if m.At < q.Start || m.At >= q.End {
			return
		}
		r.Points[(m.At-q.Start)/q.Step].merge(m.statisticsBucket)
		r.Total.merge(m.statisticsBucket)
		r.Detailed = r.Detailed || m.Detailed
		r.Truncated = r.Truncated || m.Truncated
		for key, v := range m.Rules {
			r.Rules[key] += v
		}
		for key, v := range m.Exits {
			r.Exits[key] += v
		}
		if len(r.Exits) > 4096 {
			r.Truncated = foldStatistics(r.Exits, 2048) || r.Truncated
		}
	}
	for _, file := range files {
		if file.hour.Unix() >= q.End || file.hour.Unix()+3600 <= q.Start {
			continue
		}
		f, err := os.Open(file.path)
		if err != nil {
			return r, errors.New("statistics file unavailable")
		}
		// Opening a different or truncated file would mix two snapshots.
		// A concurrent append is safe if we only read the recorded prefix.
		info, err := f.Stat()
		if err != nil || !os.SameFile(info, file.info) || info.Size() < file.size {
			f.Close()
			return statisticsReport{}, errors.New("statistics changed; refresh the report")
		}
		scanner := bufio.NewScanner(io.LimitReader(f, file.size))
		for scanner.Scan() {
			if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
				continue
			}
			var m statisticsMinute
			if json.Unmarshal(scanner.Bytes(), &m) != nil || m.Version != 1 || m.At%60 != 0 || m.At < file.hour.Unix() || m.At >= file.hour.Unix()+3600 {
				r.Corrupt = true
				continue
			}
			add(m)
		}
		if scanner.Err() != nil {
			r.Corrupt = true
		}
		f.Close()
	}
	add(current)
	r.Truncated = foldStatistics(r.Exits, 50) || r.Truncated
	r.Truncated = foldStatistics(r.Rules, 50) || r.Truncated
	s.mu.Lock()
	changed := version != s.status.Version
	s.mu.Unlock()
	if changed {
		return statisticsReport{}, errors.New("statistics settings changed; refresh the report")
	}
	return r, nil
}
