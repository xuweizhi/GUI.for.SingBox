package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var nonProbeNode = regexp.MustCompile("剩余流量|下次重置|重置剩余|套餐到期|套餐过期时间|线路持续更新|企业套餐")

func changedRuntimeNames(doc generatedDocument, targets map[[2]string]bool) ([]string, int) {
	var catalog struct{ Nodes [][2]string }
	var config struct{ Outbounds, Endpoints []struct{ Type, Tag string } }
	if json.Unmarshal(doc.Catalog, &catalog) != nil || json.Unmarshal([]byte(doc.Text), &config) != nil {
		return nil, len(targets)
	}
	allowed := map[string]bool{}
	for _, node := range append(config.Outbounds, config.Endpoints...) {
		allowed[node.Tag] = node.Type != "block" && node.Type != "reject" && node.Type != "selector" && node.Type != "urltest" && node.Type != "direct"
	}
	var names []string
	seen := map[string]bool{}
	matched := map[[2]string]bool{}
	for _, entry := range catalog.Nodes {
		tag := entry[0]
		var identity []string
		if !allowed[tag] || seen[tag] || nonProbeNode.MatchString(tag) || json.Unmarshal([]byte(entry[1]), &identity) != nil || len(identity) != 3 || identity[0] != "subscription" {
			continue
		}
		key := [2]string{identity[1], identity[2]}
		if targets[key] {
			matched[key] = true
			seen[tag] = true
			names = append(names, tag)
		}
	}
	return names, len(targets) - len(matched)
}

func probeRuntimeNode(ctx context.Context, client *http.Client, endpoint, secret string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "invalid"
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "timeout"
		}
		return "unavailable"
	}
	defer resp.Body.Close()
	var data struct {
		Delay   int
		Message string
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&data) != nil {
		return "invalid"
	}
	if resp.StatusCode == 200 && data.Delay > 0 {
		return ""
	}
	message := strings.ToLower(data.Message)
	switch {
	case strings.Contains(message, "timeout"), strings.Contains(message, "deadline exceeded"):
		return "timeout"
	case strings.Contains(message, "connection reset"):
		return "connection-reset"
	case strings.Contains(message, "network is unreachable"):
		return "network-unreachable"
	case strings.Contains(message, "lookup"), strings.Contains(message, "no such host"):
		return "dns"
	}
	return "unavailable"
}

func (a *App) checkUpdatedNodes(pid int, doc generatedDocument, targets map[[2]string]bool, status *subscriptionApplication) {
	names, skipped := changedRuntimeNames(doc, targets)
	status.Skipped = skipped + len(names)
	if len(names) == 0 {
		return
	}
	var core headlessCoreConfig
	if json.Unmarshal([]byte(doc.Text), &core) != nil {
		return
	}
	api := core.Experimental.ClashAPI
	address, port, err := localController(api.ExternalController)
	if err != nil {
		return
	}
	kernel := currentConfig().Kernel
	target := kernel.TestURL
	if target == "" {
		target = "https://www.gstatic.com/generate_204"
	}
	parsed, err := url.Parse(target)
	if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return
	}
	timeout := kernel.TestTimeout
	if timeout < 1000 || timeout > 60000 {
		timeout = 5000
	}
	limit := kernel.ConcurrencyLimit
	if limit == 0 {
		limit = 6
	}
	limit = max(1, min(8, limit))
	query := url.Values{"url": {target}, "timeout": {strconv.Itoa(timeout)}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: limit}, Timeout: time.Duration(timeout+1000) * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	status.Errors = map[string]int{}
	var mu sync.Mutex
	for start := 0; start < len(names); start += limit {
		if ctx.Err() != nil {
			return
		}
		coreStartMu.Lock()
		owned := a.sameCoreProcess() && a.coreProcess.Pid == pid
		coreStartMu.Unlock()
		if !owned || !ownsLocalController(ctx, pid, port) {
			return
		}
		var wg sync.WaitGroup
		for _, name := range names[start:min(len(names), start+limit)] {
			wg.Go(func() {
				endpoint := "http://" + address + "/proxies/" + url.PathEscape(name) + "/delay?" + query.Encode()
				category := probeRuntimeNode(ctx, client, endpoint, api.Secret)
				if category == "timeout" || category == "connection-reset" || category == "network-unreachable" {
					category = probeRuntimeNode(ctx, client, endpoint, api.Secret)
				}
				mu.Lock()
				defer mu.Unlock()
				status.Tested++
				status.Skipped--
				if category != "" {
					status.Failed++
					status.Errors[category]++
				}
			})
		}
		wg.Wait()
	}
}
