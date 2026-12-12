package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewControllerRule(t *testing.T) {
	// /connections responses from 1.14.4 and 1.15.0-alpha.13 on loopback.
	for input, want := range map[string]string{
		"ip_cidr=127.0.0.1/32 => route(DIRECT)": "ip",
		"port=32475 => route(DIRECT)":           "network",
		"network=tcp => route(DIRECT)":          "network",
	} {
		if got := ruleCategory(input); got != want {
			t.Errorf("rule %q: expected %s, got %s", input, want, got)
		}
	}
}

func TestReviewStaleRetentionUpdate(t *testing.T) {
	s := newStatisticsService(t.TempDir())
	enabled := statisticsOptions{Enabled: true, Details: true, Days: 7, LimitMiB: 128}
	page, err := s.configure(enabled, s.getStatus().Version)
	if err != nil {
		t.Fatal(err)
	}
	disabled := enabled
	disabled.Enabled = false
	if _, err := s.configure(disabled, page.Version); err != nil {
		t.Fatal(err)
	}
	page.Options.Days = 30
	got, err := s.configure(page.Options, page.Version)
	if err == nil || got.Options != disabled || s.getStatus().Options != disabled {
		t.Fatalf("statistics resumed after stale retention update: %+v", got.Options)
	}
}

func TestStatisticsSegmentsAndRecovery(t *testing.T) {
	root := t.TempDir()
	s := newStatisticsService(root)
	now := time.Now().UTC().Truncate(time.Hour)
	start := now.Unix()
	for i, v := range []int64{100, 160, 20, 35} {
		if err := s.record(&statisticsSample{at: start + int64(i*10), instance: "a", upload: v, memory: int64(i), count: 2}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.flush(now); err != nil {
		t.Fatal(err)
	}
	s = newStatisticsService(root)
	s.record(&statisticsSample{at: start + 40, instance: "a", upload: 300, memory: -1, count: -1})
	s.record(&statisticsSample{at: start + 50, instance: "b", upload: 400, memory: -1, count: -1})
	s.record(&statisticsSample{at: start + 90, instance: "b", upload: 500, memory: -1, count: -1})
	query := statisticsQuery{start, start + 180, 60}
	r, err := s.query(query)
	if err != nil || r.Total.Upload != 75 || r.Total.Seconds != 20 || r.Total.MemorySamples != 4 || r.Total.PeakMemory != 3 || r.Points[0].Samples != 6 || r.Points[2].Samples != 0 {
		t.Fatalf("%+v / %v", r, err)
	}
	path := filepath.Join(s.directory, now.Format(shardLayout))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("{broken")
	f.Close()
	r, err = s.query(query)
	if err != nil || !r.Corrupt || r.Total.Upload != 75 {
		t.Fatal(r, err)
	}
	v := s.getStatus().Version
	if _, err := s.clear(false, v); err == nil {
		t.Fatal("missing confirmation")
	}
	if _, err := s.clear(true, v); err != nil {
		t.Fatal(err)
	}
	if _, err := s.clear(true, v); err == nil {
		t.Fatal("stale version")
	}
	if s.previous != nil || s.current.Samples != 0 {
		t.Fatal("retained baseline")
	}
	for _, q := range []statisticsQuery{{0, 30, 60}, {60, 600, 30}, {60, 96000, 60}, {60, 32 * 86400, 3600}} {
		if _, err := s.query(q); err == nil {
			t.Fatal(q)
		}
	}
}

func TestStatisticsLocalController(t *testing.T) {
	for _, address := range []string{"site.example:2000", "192.0.2.1:8080", "localhost:0", "[::1]:65536"} {
		if _, _, err := localController(address); err == nil {
			t.Fatal(address)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/connections" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("unexpected request")
		}
		fmt.Fprint(w, `{"uploadTotal":123,"downloadTotal":987,"connections":[{"id":"one","chains":["A"],"upload":5,"rule":"Domain:private.example"}]}`)
	}))
	defer server.Close()
	snap, err := readStatisticsSnapshot(context.Background(), strings.TrimPrefix(server.URL, "http://"), "test-key")
	if err != nil || snap.Upload == nil || *snap.Upload != 123 {
		t.Fatal(err)
	}
	ids := map[string]string{"A": "node-test"}
	now := time.Now().Truncate(time.Minute)
	s := newStatisticsService(t.TempDir())
	s.record(sampleSnapshot(now, "one", snap, true, ids))
	(*snap.Connections)[0].Upload += 40
	*snap.Upload += 50
	s.record(sampleSnapshot(now.Add(10*time.Second), "one", snap, true, ids))
	if s.current.MemorySamples != 0 || s.current.Exits["node-test"] != 40 || s.current.Rules["domain"] != 40 {
		t.Fatal(s.current)
	}
	data, _ := json.Marshal(s.current)
	if strings.Contains(string(data), "private.example") || strings.Contains(string(data), "one") {
		t.Fatal(string(data))
	}
	if sampleSnapshot(now, "", controllerSnapshot{}, false, nil) != nil {
		t.Fatal("missing totals treated as zero")
	}
}

func TestStatisticsLifecycle(t *testing.T) {
	s := newStatisticsService(t.TempDir())
	entered := make(chan bool, 4)
	stop := s.start(context.Background(), func(ctx context.Context, details bool) (*statisticsSample, string) {
		entered <- details
		return nil, "offline"
	})
	defer stop()
	select {
	case <-entered:
		t.Fatal("disabled collector requested a sample")
	case <-time.After(time.Millisecond * 15):
	}
	_, err := s.configure(statisticsOptions{Enabled: true, Details: true, Days: 7, LimitMiB: 128}, s.getStatus().Version)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case details := <-entered:
		if !details {
			t.Fatal("details missing")
		}
	case <-time.After(time.Second):
		t.Fatal("not started")
	}
	for range 2 {
		if _, err = s.query(statisticsQuery{60, 120, 60}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-entered:
		t.Fatal("query caused a sample")
	default:
	}
	if _, err = s.configure(statisticsOptions{Days: 1, LimitMiB: 128}, s.getStatus().Version); err != nil {
		t.Fatal(err)
	}
	if _, err = s.configure(statisticsOptions{Days: 0}, s.getStatus().Version); err == nil {
		t.Fatal("invalid options")
	}
}

func TestStatisticsHighCardinalityAndFailure(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	s := newStatisticsService(t.TempDir())
	flows := make([]connectionSnapshot, 10000)
	zero := int64(0)
	snap := controllerSnapshot{Upload: &zero, Download: &zero, Connections: &flows}
	ids := map[string]string{}
	for i := range flows {
		tag := fmt.Sprint(i)
		flows[i] = connectionSnapshot{ID: tag, Chains: []string{tag}}
		ids[tag] = "node-" + tag
	}
	s.record(sampleSnapshot(now, "a", snap, true, ids))
	for i := range flows {
		flows[i].Download = 1
	}
	s.record(sampleSnapshot(now.Add(10*time.Second), "a", snap, true, ids))
	if len(s.current.Exits) != 50 || !s.current.Truncated || s.current.Exits["other"] != 9951 {
		t.Fatal(s.current)
	}
	if err := os.WriteFile(s.directory, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.flush(now); err == nil || s.current.Samples != 2 {
		t.Fatal("lost pending bucket")
	}
}

func TestStatisticsRPCAuthentication(t *testing.T) {
	app := NewApp()
	app.statistics = newStatisticsService(t.TempDir())
	auth := &headlessAuth{token: "test-only"}
	handler := sameOriginOnly(auth.wrap(http.HandlerFunc(app.handleRPCCall)))
	for _, method := range []string{"GetStatisticsStatus", "SetStatisticsOptions", "QueryStatistics", "ClearStatistics", "CoreApplySnapshot", "ApplyCoreCandidate", "ProbeExit"} {
		request := httptest.NewRequest(http.MethodPost, webUIRPCEndpoint, strings.NewReader(fmt.Sprintf(`{"method":%q,"args":[]}`, method)))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("method %s status %d", method, recorder.Code)
		}
	}
}

func TestStatisticsRetention(t *testing.T) {
	s := newStatisticsService(t.TempDir())
	now := time.Now().UTC()
	os.MkdirAll(s.directory, 0700)
	for _, offset := range []int{-200, -10, -8, 0} {
		if err := os.WriteFile(filepath.Join(s.directory, now.Add(time.Duration(offset)*time.Hour).Format(shardLayout)), make([]byte, 480000), 0600); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(s.directory, "unrelated"), nil, 0600)
	s.status.Options.LimitMiB = 1
	if err := s.cleanup(now); err != nil || s.status.Bytes != 960000 {
		t.Fatal(s.status, err)
	}
	if _, err := s.clear(true, s.status.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.directory, "unrelated")); err != nil {
		t.Fatal(err)
	}
}
