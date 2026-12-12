package bridge

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type exitTestTransport func(*http.Request) (*http.Response, error)

func (f exitTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestExitProbeFamilyAndLookup(t *testing.T) {
	for _, test := range []struct {
		address, geo string
		fail         bool
		country      string
	}{
		{"2001:db8::7", `{"ip":"2001:db8::7","country":"Example","asn":123}`, false, "Example"},
		{"2001:db8::7", `{"ip":"2001:db8::8","country":"Wrong"}`, false, ""},
		{"2001:db8::7", "invalid", false, ""},
		{"1.2.3.4", "", true, ""},
		{"::1", "", true, ""},
		{"<html>error", "", true, ""},
	} {
		client := &http.Client{Transport: exitTestTransport(func(req *http.Request) (*http.Response, error) {
			var body string
			switch req.URL.String() {
			case "https://api-ipv6.ip.sb/ip":
				body = test.address
			case "https://api.ip.sb/geoip/2001:db8::7":
				body = test.geo
			default:
				t.Fatal(req.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		r, err := queryExit(t.Context(), client, 6)
		if (err != nil) != test.fail || r.Country != test.country || !test.fail && r.IP != test.address {
			t.Fatal(r, err)
		}
	}
}
func TestExitProbeRestrictions(t *testing.T) {
	run := probeRuntime{Outbounds: []dnsObject{{"type": "selector", "tag": "s"}, {"type": "http", "tag": "leaf", "detour": "s"}, {"type": "direct", "tag": "direct"}, {"type": "shadowsocks", "plugin": "plugin", "tag": "plugin"}}}
	for _, tag := range []string{"", "leaf", "s", "ts", "direct", "plugin"} {
		if _, _, err := exitProbeConfig(run, map[string]string{"s": "leaf"}, tag, "test"); err == nil {
			t.Fatalf("accepted %q", tag)
		}
	}
}

// Exercise the whole RPC on Linux without an external service. Both exits
// terminate on a local CONNECT fixture that deliberately refuses the request.
func TestExitProbePreservesRunningSelection(t *testing.T) {
	binaries := filepath.SplitList(os.Getenv("SING_BOX_TEST_BINARIES"))
	if len(binaries) == 0 || runtime.GOOS != "linux" {
		t.Skip("requires installed core and Linux ownership checks")
	}
	for _, binary := range binaries {
		t.Run(filepath.Base(binary), func(t *testing.T) {
			prevBase, prevConfig := Env.BasePath, Config
			Env.BasePath = t.TempDir()
			Config = &AppConfig{Kernel: KernelSettings{Branch: "main"}}
			defer func() { Env.BasePath = prevBase; Config = prevConfig }()
			a := NewApp()
			launch := launchSettings()
			exe := resolvePath(launch.Path)
			if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(binary, exe); err != nil {
				src, err := os.Open(binary)
				if err != nil {
					t.Fatal(err)
				}
				defer src.Close()
				dst, err := os.OpenFile(exe, os.O_CREATE|os.O_WRONLY, 0700)
				if err != nil {
					t.Fatal(err)
				}
				_, err = io.Copy(dst, src)
				closeErr := dst.Close()
				if err != nil || closeErr != nil {
					t.Fatal(err, closeErr)
				}
			}
			var hits atomic.Int32
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "CONNECT" && r.Host == "api-ipv4.ip.sb:443" {
					hits.Add(1)
				}
				http.Error(w, "fixture", http.StatusForbidden)
			}))
			defer proxy.Close()
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			controller := listener.Addr().String()
			listener.Close()
			cfg := []byte(fmt.Sprintf(`{"outbounds":[{"type":"selector","tag":"Group","outbounds":["Original","Other"]},{"type":"http","tag":"Original","server":"127.0.0.1","server_port":1},{"type":"http","tag":"Other","server":"127.0.0.1","server_port":%d}],"experimental":{"clash_api":{"external_controller":%q,"secret":"local-fixture"}}}`, proxy.Listener.Addr().(*net.TCPAddr).Port, controller))
			if err := installRuntime(cfg, nil); err != nil {
				t.Fatal(err)
			}
			pid, err := a.launchReady(launch, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer a.stopOwnedCore(pid, 2)
			readSelection := func() string {
				req, _ := http.NewRequest(http.MethodGet, "http://"+controller+"/proxies/Group", nil)
				req.Header.Set("Authorization", "Bearer local-fixture")
				c := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second}
				resp, err := c.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				var item struct{ Now string }
				if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
					t.Fatal(err)
				}
				return item.Now
			}
			if readSelection() != "Original" {
				t.Fatal("unexpected initial selection")
			}
			report := a.probeExit(exitProbeRequest{Proxy: "Other", Family: 4})
			if report.Error != "lookup" || hits.Load() == 0 || readSelection() != "Original" || !slices.Equal(report.Chain, []string{"Other"}) {
				t.Fatalf("result %+v, hits %d", report, hits.Load())
			}
			if sample, state := a.statisticsSnapshot(t.Context(), true); sample == nil || state != "collecting" {
				t.Fatal("missing statistics", state)
			}
		})
	}
}

func TestExitProbeWithInstalledCore(t *testing.T) {
	binaries := filepath.SplitList(os.Getenv("SING_BOX_TEST_BINARIES"))
	if len(binaries) == 0 {
		t.Skip("set SING_BOX_TEST_BINARIES for isolated loopback test")
	}
	// A local proxy terminates every CONNECT at the test HTTPS fixture. No traffic leaves loopback.
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Host + r.URL.Path {
		case "api-ipv4.ip.sb/ip":
			fmt.Fprint(w, "203.0.113.7\n")
		case "api.ip.sb/geoip/203.0.113.7":
			fmt.Fprint(w, `{"ip":"203.0.113.7","country":"Test","region":"Fixture","isp":"Example","asn":65500}`)
		default:
			http.Error(w, "unexpected URL", 404)
		}
	}))
	defer target.Close()
	var connections atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || (r.Host != "api-ipv4.ip.sb:443" && r.Host != "api.ip.sb:443") {
			http.Error(w, "no", 403)
			return
		}
		upstream, err := net.Dial("tcp", target.Listener.Addr().String())
		if err != nil {
			return
		}
		defer upstream.Close()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		connections.Add(1)
		fmt.Fprint(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() { io.Copy(upstream, conn); upstream.Close() }()
		io.Copy(conn, upstream)
	}))
	defer proxy.Close()
	run := probeRuntime{Outbounds: []dnsObject{
		{"tag": "group", "type": "selector", "outbounds": []string{"rejected", "leaf"}},
		{"tag": "leaf", "type": "http", "server": "127.0.0.1", "server_port": proxy.Listener.Addr().(*net.TCPAddr).Port},
		{"tag": "rejected", "type": "direct"},
	}}
	cfg, chain, err := exitProbeConfig(run, map[string]string{"group": "leaf"}, "group", "test")
	if err != nil || !slices.Equal(chain, []string{"group", "leaf"}) {
		t.Fatal(chain, err)
	}
	for _, binary := range binaries {
		t.Run(filepath.Base(binary), func(t *testing.T) {
			before := connections.Load()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			result, err := runIsolatedProbe(ctx, binary, cfg, exitListener, func(addr string) (exitProbeResult, error) {
				client := exitClient(addr, "test")
				pool := x509.NewCertPool()
				pool.AddCert(target.Certificate())
				client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: pool, ServerName: "example.com"}
				return queryExit(ctx, client, 4)
			})
			if err != nil || result.ASN != 65500 || result.IP != "203.0.113.7" || connections.Load()-before != 2 {
				t.Fatalf("query %+v, %v, connections=%d", result, err, connections.Load()-before)
			}
		})
	}
}
