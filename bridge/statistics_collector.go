package bridge

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const statisticsPeriod = 10 * time.Second

type connectionSnapshot struct {
	ID       string   `json:"id"`
	Upload   int64    `json:"upload"`
	Download int64    `json:"download"`
	Start    string   `json:"start"`
	Chains   []string `json:"chains"`
	Rule     string   `json:"rule"`
}
type controllerSnapshot struct {
	Upload      *int64                `json:"uploadTotal"`
	Download    *int64                `json:"downloadTotal"`
	Memory      *int64                `json:"memory"`
	Connections *[]connectionSnapshot `json:"connections"`
}
type sampledConnection struct {
	upload, download int64
	rule, exit       string
	start            time.Time
}
type statisticsSample struct {
	at                              int64
	instance                        string
	upload, download, memory, count int64
	flows                           map[string]sampledConnection
}

func ruleCategory(value string) string {
	// sing-box uses "field=value => action"; older controllers use "field:payload".
	field := strings.TrimSpace(value)
	if i := strings.IndexAny(field, ":="); i >= 0 {
		field = strings.TrimSpace(field[:i])
	}
	field = strings.ToLower(field)
	switch field {
	case "domain", "domain_suffix", "domain_keyword", "domain_regex", "domainsuffix", "domainkeyword", "domainregex":
		return "domain"
	case "ipcidr", "ip_cidr", "geoip", "ip_is_private":
		return "ip"
	case "rule_set", "ruleset", "geosite":
		return "ruleset"
	case "process_name", "process_path", "processname", "processpath":
		return "process"
	case "port", "network", "protocol", "inbound":
		return "network"
	case "match", "final":
		return "final"
	}
	return "unknown"
}

// Only unambiguous, catalogued subscription identities are counted as exits.
// The digest is the same file identity used by the WebUI, not an auth check.
func statisticsIdentities(config, raw []byte) map[string]string {
	var catalog struct {
		ConfigDigest string
		Nodes        [][2]string
	}
	if json.Unmarshal(raw, &catalog) != nil || fmt.Sprintf("%x", md5.Sum(config)) != catalog.ConfigDigest {
		return nil
	}
	ids := map[string]string{}
	for _, pair := range catalog.Nodes {
		var parts []string
		if json.Unmarshal([]byte(pair[1]), &parts) == nil && len(parts) == 3 && parts[0] == "subscription" && parts[1] != "" && parts[2] != "" {
			digest := sha256.Sum256([]byte(pair[1]))
			ids[pair[0]] = fmt.Sprintf("node-%x", digest[:8])
		}
	}
	return ids
}

func sampleSnapshot(now time.Time, instance string, snap controllerSnapshot, details bool, ids map[string]string) *statisticsSample {
	if snap.Upload == nil || snap.Download == nil || *snap.Upload < 0 || *snap.Download < 0 {
		return nil
	}
	sample := &statisticsSample{at: now.Unix(), instance: instance, upload: *snap.Upload, download: *snap.Download, memory: -1, count: -1}
	if snap.Memory != nil {
		sample.memory = *snap.Memory
	}
	if snap.Connections == nil {
		return sample
	}
	sample.count = int64(len(*snap.Connections))
	if !details {
		return sample
	}
	sample.flows = make(map[string]sampledConnection, len(*snap.Connections))
	for _, entry := range *snap.Connections {
		if entry.ID == "" || entry.Upload < 0 || entry.Download < 0 {
			continue
		}
		name := "unknown"
		for _, tag := range entry.Chains {
			if id := ids[tag]; id != "" {
				if name != "unknown" && name != id {
					name = "unknown"
					break
				}
				name = id
			}
		}
		if len(entry.Chains) == 1 && strings.EqualFold(entry.Chains[0], "direct") && name == "unknown" {
			name = "direct"
		}
		start, _ := time.Parse(time.RFC3339Nano, entry.Start)
		sample.flows[entry.ID] = sampledConnection{entry.Upload, entry.Download, ruleCategory(entry.Rule), name, start}
	}
	return sample
}

func (s *statisticsService) record(sample *statisticsSample) error {
	minute := sample.at / 60 * 60
	if s.current.Samples != 0 && s.current.At != minute {
		if err := s.flush(time.Unix(sample.at, 0)); err != nil {
			return err
		}
	}
	m := &s.current
	m.Version = 1
	m.At = minute
	m.Samples++
	if sample.memory >= 0 {
		m.PeakMemory = max(m.PeakMemory, sample.memory)
		m.MemorySum += sample.memory
		m.MemorySamples++
	}
	if sample.count >= 0 {
		m.PeakConnections = max(m.PeakConnections, sample.count)
		m.ConnectionSum += sample.count
		m.ConnectionSamples++
	}
	prev := s.previous
	s.previous = sample
	s.status.Last = sample.at
	s.status.State = "collecting"
	if prev == nil || sample.instance != prev.instance || sample.at <= prev.at || sample.at-prev.at > 30 || sample.upload < prev.upload || sample.download < prev.download {
		return nil
	}
	m.Seconds += sample.at - prev.at
	m.Upload += sample.upload - prev.upload
	m.Download += sample.download - prev.download
	if sample.flows == nil || prev.flows == nil {
		return nil
	}
	if m.Rules == nil {
		m.Rules = map[string]int64{}
		m.Exits = map[string]int64{}
	}
	m.Detailed = true
	for id, flow := range sample.flows {
		old, ok := prev.flows[id]
		if !ok || !old.start.Equal(flow.start) {
			if flow.start.Unix() <= prev.at || flow.start.Unix() > sample.at {
				continue
			}
			old = sampledConnection{}
		}
		if flow.upload < old.upload || flow.download < old.download {
			continue
		}
		delta := flow.upload - old.upload + flow.download - old.download
		if delta <= 0 {
			continue
		}
		m.Rules[flow.rule] += delta
		m.Exits[flow.exit] += delta
	}
	m.Truncated = foldStatistics(m.Exits, 50) || m.Truncated
	return nil
}

func readStatisticsSnapshot(ctx context.Context, address, secret string) (controllerSnapshot, error) {
	var snap controllerSnapshot
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/connections", nil)
	if err != nil {
		return snap, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	client := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DisableCompression: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return snap, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return snap, fmt.Errorf("controller unavailable")
	}
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return snap, fmt.Errorf("invalid snapshot size")
	}
	err = json.Unmarshal(data, &snap)
	return snap, err
}

func isLocalBind(address string) bool {
	ip := net.ParseIP(address)
	return ip.IsLoopback() || ip.IsUnspecified()
}
func localController(address string) (string, int, error) {
	host, rawPort, err := net.SplitHostPort(address)
	port, e := strconv.Atoi(rawPort)
	if err != nil || e != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("invalid port")
	}
	if host == "localhost" || host == "0.0.0.0" || host == "" {
		host = "127.0.0.1"
	}
	if host == "::" {
		host = "::1"
	}
	if !net.ParseIP(host).IsLoopback() {
		return "", 0, fmt.Errorf("local controller required")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), port, nil
}

func (a *App) statisticsSnapshot(ctx context.Context, details bool) (*statisticsSample, string) {
	if !backupRPCMu.TryRLock() {
		return nil, "waiting"
	}
	defer backupRPCMu.RUnlock()
	args := processHeadlessCoreArgs(getHeadlessKernelRuntimeConfig().Args)
	pid := a.findOwnedCore(currentConfig().Kernel.Branch, args)
	if pid <= 0 {
		return nil, "offline"
	}
	coreStartMu.Lock()
	if !a.sameCoreProcess() || a.coreProcess.Pid != pid {
		coreStartMu.Unlock()
		return nil, "offline"
	}
	started := a.coreStartTime
	coreStartMu.Unlock()
	path := coreConfigPathFromArgs(args)
	if path == "" || path != canonicalProcessPath(resolvePath(headlessCoreConfigFilePath), "") {
		return nil, "unavailable"
	}
	config, err := os.ReadFile(path)
	var core headlessCoreConfig
	if err != nil || json.Unmarshal(config, &core) != nil {
		return nil, "unavailable"
	}
	api := core.Experimental.ClashAPI
	address, port, err := localController(api.ExternalController)
	if err != nil {
		return nil, "unavailable"
	}
	if !ownsLocalController(ctx, pid, port) {
		return nil, "offline"
	}
	snap, err := readStatisticsSnapshot(ctx, address, api.Secret)
	if err != nil {
		return nil, "unavailable"
	}
	coreStartMu.Lock()
	same := a.sameCoreProcess() && a.coreProcess.Pid == pid && a.coreStartTime == started
	coreStartMu.Unlock()
	if !same {
		return nil, "offline"
	}
	var ids map[string]string
	if details {
		raw, _ := os.ReadFile(resolvePath(headlessCoreWorkingDirectory + "/node-identities.json"))
		ids = statisticsIdentities(config, raw)
	}
	sample := sampleSnapshot(time.Now(), fmt.Sprintf("%d-%d-%x", pid, started, sha256.Sum256(config)), snap, details, ids)
	if sample == nil {
		return nil, "unsupported"
	}
	return sample, "collecting"
}

type statisticsSource func(context.Context, bool) (*statisticsSample, string)

func (s *statisticsService) start(parent context.Context, source statisticsSource) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(0)
		defer timer.Stop()
		delay := statisticsPeriod
		for {
			select {
			case <-ctx.Done():
				s.mu.Lock()
				if s.flush(time.Now()) != nil {
					s.status.State = "storage"
				}
				s.mu.Unlock()
				return
			case <-s.wake:
				delay = statisticsPeriod
			case <-timer.C:
			}
			s.mu.Lock()
			options, generation := s.status.Options, s.generation
			if !options.Enabled {
				if s.cleanup(time.Now()) != nil {
					s.status.State = "storage"
				}
				s.mu.Unlock()
				timer.Reset(time.Hour)
				continue
			}
			s.mu.Unlock()
			sampleCtx, stop := context.WithTimeout(ctx, 5*time.Second)
			sample, state := source(sampleCtx, options.Details)
			stop()
			s.mu.Lock()
			if generation == s.generation {
				if sample == nil {
					s.previous = nil
					s.status.State = state
					if s.flush(time.Now()) != nil || s.cleanup(time.Now()) != nil {
						s.status.State = "storage"
					}
					delay = min(delay*2, time.Minute)
				} else if s.record(sample) != nil {
					s.previous = nil
					s.status.State = "storage"
					delay = time.Minute
				} else {
					delay = statisticsPeriod
				}
			}
			s.mu.Unlock()
			timer.Reset(delay)
		}
	}()
	return func() { cancel(); <-done }
}
