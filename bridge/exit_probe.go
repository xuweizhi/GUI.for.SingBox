package bridge

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type exitProbeRequest struct {
	Proxy  string `json:"proxy"`
	Family int    `json:"family"`
}
type exitProbeResult struct {
	Revision  string   `json:"runtimeRevision,omitempty"`
	IP        string   `json:"ip,omitempty"`
	Country   string   `json:"country,omitempty"`
	Region    string   `json:"region,omitempty"`
	ISP       string   `json:"isp,omitempty"`
	ASN       int64    `json:"asn,omitempty"`
	Chain     []string `json:"chain,omitempty"`
	CheckedAt int64    `json:"checkedAt"`
	Error     string   `json:"error,omitempty"`
}

var exitListener = regexp.MustCompile(`tcp server started at (127\.0\.0\.1:[0-9]+)`)

func exitProbeConfig(runtime probeRuntime, selections map[string]string, tag, password string) (dnsObject, []string, error) {
	g := probeGraph{request: dnsProbeRequest{Selections: selections}, runtime: runtime, visiting: map[string]bool{}, done: map[string]bool{}, servers: []dnsObject{{"type": "local", "tag": "bootstrap"}}}
	if tag == "" || nonProbeNode.MatchString(tag) {
		return nil, nil, errors.New("not a node")
	}
	if err := g.addOutbound(tag); err != nil {
		return nil, nil, err
	}
	// The display follows the chosen proxy towards its upstreams. DNS-only
	// dependencies are deliberately excluded.
	var chain []string
	for next := tag; next != ""; {
		node, err := probeFind(g.outbounds, next)
		if err != nil {
			return nil, nil, err
		}
		chain = append(chain, next)
		if textField(node, "type") == "selector" {
			next = selections[next]
		} else {
			next = textField(node, "detour")
		}
	}
	route := dnsObject{"final": tag, "default_domain_resolver": "bootstrap"}
	for _, key := range []string{"default_mark", "auto_detect_interface", "default_interface"} {
		if value, ok := runtime.Route[key]; ok {
			route[key] = value
		}
	}
	return dnsObject{
		"log":       dnsObject{"level": "info", "disabled": false},
		"dns":       dnsObject{"servers": g.servers, "final": "bootstrap"},
		"inbounds":  []dnsObject{{"type": "http", "listen": "127.0.0.1", "listen_port": 0, "users": []dnsObject{{"username": "probe", "password": password}}}},
		"outbounds": g.outbounds, "route": route,
	}, chain, nil
}

func exitGet(ctx context.Context, client *http.Client, target string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "GUI.for.SingBox/ExitCheck")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("provider error")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 16385))
	if err != nil || len(b) > 16384 {
		return nil, errors.New("invalid response")
	}
	return b, nil
}

// Only fixed provider hosts can be queried. The first response determines
// the observed address, never the network family of the second request.
func queryExit(ctx context.Context, client *http.Client, family int) (exitProbeResult, error) {
	if family != 4 && family != 6 {
		return exitProbeResult{}, errors.New("invalid family")
	}
	body, err := exitGet(ctx, client, "https://api-ipv"+strconv.Itoa(family)+".ip.sb/ip")
	if err != nil {
		return exitProbeResult{}, err
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(string(body)))
	if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.Is4() != (family == 4) || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return exitProbeResult{}, errors.New("invalid public address")
	}
	result := exitProbeResult{IP: ip.String(), CheckedAt: time.Now().UnixMilli()}
	geo, err := exitGet(ctx, client, "https://api.ip.sb/geoip/"+result.IP)
	var info struct {
		IP, Country, Region, ISP, Organization string
		ASN                                    int64
	}
	if err == nil && json.Unmarshal(geo, &info) == nil {
		if reported, err := netip.ParseAddr(info.IP); err == nil && reported == ip {
			if info.ISP == "" {
				info.ISP = info.Organization
			}
			short := func(v string) string {
				r := []rune(strings.Join(strings.Fields(v), " "))
				return string(r[:min(100, len(r))])
			}
			result.Country = short(info.Country)
			result.Region = short(info.Region)
			result.ISP = short(info.ISP)
			if info.ASN > 0 && info.ASN <= 4294967295 {
				result.ASN = info.ASN
			}
		}
	}
	return result, nil
}

func noExitRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func exitClient(addr, password string) *http.Client {
	proxy := &url.URL{Scheme: "http", Host: addr, User: url.UserPassword("probe", password)}
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}, CheckRedirect: noExitRedirect, Timeout: 8 * time.Second}
}

func (a *App) probeExit(request exitProbeRequest) exitProbeResult {
	return a.probeExitContext(context.Background(), request)
}
func (a *App) probeExitContext(parent context.Context, request exitProbeRequest) (result exitProbeResult) {
	fail := func(reason string) exitProbeResult {
		return exitProbeResult{Error: reason, CheckedAt: time.Now().UnixMilli()}
	}
	if request.Proxy == "" || len(request.Proxy) > 2048 || (request.Family != 4 && request.Family != 6) {
		return fail("unsupported")
	}
	select {
	case probeSlots <- struct{}{}:
		defer func() { <-probeSlots }()
	default:
		return fail("busy")
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	snap, runtime, selections, err := a.probeRuntime(ctx, request.Proxy)
	if err != nil {
		return fail("offline")
	}
	password := rand.Text()
	conf, chain, err := exitProbeConfig(runtime, selections, request.Proxy, password)
	if err != nil {
		return fail("unsupported")
	}
	executable := resolvePath(launchSettings().Path)
	if check, err := a.applySnapshot(); err != nil || check != snap {
		return fail("offline")
	}
	result, err = runIsolatedProbe(ctx, executable, conf, exitListener, func(addr string) (exitProbeResult, error) {
		details, err := queryExit(ctx, exitClient(addr, password), request.Family)
		if err != nil {
			return fail("lookup"), nil
		}
		return details, nil
	})
	if err != nil {
		return fail("startup")
	}
	result.Revision = probeRevision(snap, chain, conf)
	result.Chain = chain
	return result
}

func (a *App) probeRuntime(ctx context.Context, proxy string) (coreApplySnapshot, probeRuntime, map[string]string, error) {
	snap, err := a.applySnapshot()
	if err != nil {
		return coreApplySnapshot{}, probeRuntime{}, nil, errors.New("offline")
	}
	raw, err := os.ReadFile(resolvePath(headlessCoreConfigFilePath))
	var core headlessCoreConfig
	var runtime probeRuntime
	if err != nil || digestBytes(raw) != snap.Active || json.Unmarshal(raw, &core) != nil || json.Unmarshal(raw, &runtime) != nil {
		return coreApplySnapshot{}, probeRuntime{}, nil, errors.New("offline")
	}
	api := core.Experimental.ClashAPI
	address, port, err := localController(api.ExternalController)
	if err != nil || !ownsLocalController(ctx, snap.PID, port) {
		return coreApplySnapshot{}, probeRuntime{}, nil, errors.New("offline")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/proxies", nil)
	if err != nil {
		return coreApplySnapshot{}, probeRuntime{}, nil, errors.New("offline")
	}
	if api.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+api.Secret)
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second, CheckRedirect: noExitRedirect}
	resp, err := client.Do(req)
	if err != nil {
		return coreApplySnapshot{}, probeRuntime{}, nil, errors.New("offline")
	}
	defer resp.Body.Close()
	var live struct {
		Proxies map[string]struct{ Now string }
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&live) != nil {
		return coreApplySnapshot{}, probeRuntime{}, nil, errors.New("offline")
	}
	if _, found := live.Proxies[proxy]; !found {
		return coreApplySnapshot{}, probeRuntime{}, nil, errors.New("offline")
	}
	selections := map[string]string{}
	for tag, p := range live.Proxies {
		if p.Now != "" {
			selections[tag] = p.Now
		}
	}
	return snap, runtime, selections, nil
}
