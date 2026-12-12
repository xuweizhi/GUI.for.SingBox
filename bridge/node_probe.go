package bridge

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"time"
)

type probeTarget struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Connect  string `json:"connect,omitempty"`
	UDP      string `json:"udp,omitempty"`
	Download string `json:"download,omitempty"`
}
type probeStart struct {
	RequestID string   `json:"requestId"`
	Proxy     string   `json:"proxy"`
	Revision  string   `json:"runtimeRevision"`
	Tests     []string `json:"tests"`
	Target    string   `json:"targetSetId"`
	Bytes     int64    `json:"maxBytes"`
	Timeout   int      `json:"timeoutMs"`
}
type probeMetric struct {
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	Elapsed  int64  `json:"elapsedMs"`
	First    int64  `json:"firstByteMs,omitempty"`
	Bytes    int64  `json:"bytes,omitempty"`
	Speed    int64  `json:"bytesPerSecond,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	Replies  int    `json:"replies,omitempty"`
}
type probeReport struct {
	Proxy    string        `json:"proxy"`
	Revision string        `json:"runtimeRevision"`
	Chain    []string      `json:"chain"`
	Target   string        `json:"target"`
	Metrics  []probeMetric `json:"metrics"`
	Checked  int64         `json:"checkedAt"`
}

func probeTargets() []probeTarget {
	out := []probeTarget{}
	var targets []probeTarget
	if json.Unmarshal([]byte(os.Getenv("WEBUI_PROBE_TARGETS")), &targets) != nil {
		return out
	}
	validURL := func(s string) bool {
		if s == "" {
			return true
		}
		u, err := url.Parse(s)
		return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && u.Fragment == "" && u.RawQuery == ""
	}
	seen := map[string]bool{}
	for _, t := range targets {
		if t.ID == "" || seen[t.ID] || t.Label == "" || !validURL(t.Connect) || !validURL(t.Download) {
			continue
		}
		if t.UDP != "" {
			addr, err := netip.ParseAddrPort(t.UDP)
			if err != nil || !addr.Addr().Is4() || addr.Port() == 0 {
				continue
			}
		}
		if t.Connect == "" && t.Download == "" && t.UDP == "" {
			continue
		}
		seen[t.ID] = true
		out = append(out, t)
	}
	return out
}
func (p *probeStart) validate() (probeTarget, map[string]bool, error) {
	invalid := errors.New("invalid probe or disabled target")
	if p.Bytes == 0 {
		p.Bytes = defaultProbeBytes
	}
	if p.Timeout == 0 {
		p.Timeout = 30000
	}
	var target probeTarget
	for _, t := range probeTargets() {
		if t.ID == p.Target {
			target = t
		}
	}
	if target.ID == "" || p.Proxy == "" || p.Revision == "" || len(p.Tests) == 0 || p.Bytes < 1 || p.Bytes > maxProbeBytes || p.Timeout < 1000 || p.Timeout > 30000 {
		return target, nil, invalid
	}
	allowed := map[string]string{"connect": target.Connect, "udp": target.UDP, "download": target.Download}
	selected := map[string]bool{}
	for _, t := range p.Tests {
		if allowed[t] == "" || selected[t] {
			return target, nil, invalid
		}
		selected[t] = true
	}
	return target, selected, nil
}
func (a *App) probeSnapshot(ctx context.Context, proxy, password string) (string, dnsObject, []string, error) {
	snap, runtime, selected, err := a.probeRuntime(ctx, proxy)
	if err != nil {
		return "", nil, nil, err
	}
	conf, chain, err := exitProbeConfig(runtime, selected, proxy, password)
	if err != nil {
		return "", nil, nil, errors.New("unsupported")
	}
	return probeRevision(snap, chain, conf), conf, chain, nil
}
func probeRevision(snap coreApplySnapshot, chain []string, conf dnsObject) string {
	// Credentials are random per probe, so fingerprint only the resolved graph.
	raw, _ := json.Marshal([]any{snap, chain, conf["outbounds"], conf["dns"]})
	return digestBytes(raw)
}
func (a *App) probeRPC(req rpcRequest) (any, error) {
	if req.identity == nil {
		return nil, errors.New("session required")
	}
	ctx, cancel := context.WithTimeout(req.identity.ctx, 5*time.Second)
	defer cancel()
	switch req.Method {
	case "GetProbeOptions":
		var proxy string
		if err := decodeRPCArgs(req.Args, &proxy); err != nil {
			return nil, err
		}
		targets := probeTargets()
		options := map[string]any{"targets": targets, "maxBytes": maxProbeBytes, "defaultBytes": defaultProbeBytes}
		if len(targets) == 0 {
			return options, nil
		}
		revision, _, chain, err := a.probeSnapshot(ctx, proxy, "")
		if err != nil {
			options["reason"] = "unsupported"
		} else {
			options["runtimeRevision"] = revision
			options["chain"] = chain
		}
		return options, nil
	case "GetNodeProbeResult":
		val, err := a.operations().rpc(req)
		if err != nil || val == nil {
			return nil, err
		}
		report := val.(probeReport)
		rev, _, _, err := a.probeSnapshot(ctx, report.Proxy, "")
		if err != nil || rev != report.Revision {
			return nil, errors.New("stale")
		}
		return report, nil
	}
	var p probeStart
	if err := decodeRPCArgs(req.Args, &p); err != nil {
		return nil, err
	}
	target, tests, err := p.validate()
	if err != nil {
		return nil, err
	}
	r := a.operations()
	op, fresh, err := r.begin(req.identity, "nodeProbe", p.RequestID, p, true)
	if err != nil {
		return nil, err
	}
	if fresh {
		go a.runProbe(op, p, target, tests)
	}
	return op.ID, nil
}
func (a *App) runProbe(op *operationEntry, p probeStart, target probeTarget, tests map[string]bool) {
	r := a.operations()
	state, reason := "failed", "startup"
	failed := 0
	defer func() { r.finish(op, state, reason, failed) }()
	select {
	case probeSlots <- struct{}{}:
		defer func() { <-probeSlots }()
	default:
		reason = "busy"
		return
	}
	if tests["download"] {
		select {
		case downloadSlot <- struct{}{}:
			defer func() { <-downloadSlot }()
		default:
			reason = "busy"
			return
		}
	}
	ctx, cancel := context.WithTimeout(op.ctx, time.Duration(p.Timeout)*time.Millisecond)
	defer cancel()
	password := rand.Text()
	rev, conf, chain, err := a.probeSnapshot(ctx, p.Proxy, password)
	if err != nil || rev != p.Revision {
		reason = "stale"
		return
	}
	conf["inbounds"].([]dnsObject)[0]["type"] = "mixed"
	report := probeReport{Proxy: p.Proxy, Revision: rev, Target: target.Label, Chain: chain, Metrics: []probeMetric{}}
	progress := func(phase string) {
		report.Checked = time.Now().UnixMilli()
		snapshot := report
		snapshot.Metrics = append([]probeMetric{}, report.Metrics...)
		r.progress(op, phase, snapshot, len(tests), len(report.Metrics))
	}
	progress("preparing")
	matches := func() bool {
		current, _, _, e := a.probeSnapshot(ctx, p.Proxy, password)
		return e == nil && current == rev
	}
	_, err = runIsolatedProbe(ctx, resolvePath(launchSettings().Path), conf, exitListener, func(addr string) (bool, error) {
		client := exitClient(addr, password)
		client.Timeout = 0
		client.Transport.(*http.Transport).DisableCompression = true
		connected := true
		for _, kind := range []string{"connect", "udp", "download"} {
			if !tests[kind] {
				continue
			}
			if !matches() {
				reason = "stale"
				return false, nil
			}
			progress(kind)
			var metric probeMetric
			switch kind {
			case "connect":
				stage, stop := context.WithTimeout(ctx, 7*time.Second)
				metric = measureHTTP(stage, client, kind, target.Connect, 0)
				stop()
				connected = metric.State == "ok"
			case "udp":
				metric = measureUDP(ctx, addr, password, target.UDP)
			case "download":
				if !connected {
					metric = probeMetric{Kind: kind, State: "skipped", Reason: "connect"}
				} else {
					stage, stop := context.WithTimeout(ctx, 10*time.Second)
					metric = measureHTTP(stage, client, kind, target.Download, p.Bytes)
					stop()
				}
			}
			if metric.State != "ok" {
				failed++
			}
			report.Metrics = append(report.Metrics, metric)
			progress(kind)
		}
		if !matches() {
			reason = "stale"
			return false, nil
		}
		reason = ""
		state = "succeeded"
		if failed == len(tests) {
			state = "failed"
		} else if failed > 0 {
			state = "partial"
		}
		return true, nil
	})
	if ctx.Err() != nil {
		state = "failed"
		reason = "timeout"
	} else if err != nil {
		reason = "startup"
	}
}
