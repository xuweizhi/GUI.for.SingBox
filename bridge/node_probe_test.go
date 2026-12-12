package bridge

import (
	"context"
	"golang.org/x/net/dns/dnsmessage"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeValidationAndSamples(t *testing.T) {
	t.Setenv("WEBUI_PROBE_TARGETS", `[{"id":"bad","label":"X","connect":"https://a:b@example.org/"},{"id":"dev","label":"Y","download":"http://127.0.0.1/file"}]`)
	p := probeStart{Proxy: "node", Revision: "1", Tests: []string{"download"}, Target: "dev"}
	if _, _, e := p.validate(); e != nil || p.Bytes != 5<<20 || len(probeTargets()) != 1 {
		t.Fatal(e)
	}
	p.Bytes = maxProbeBytes + 1
	if _, _, e := p.validate(); e == nil {
		t.Fatal("accepted oversize")
	}
	p.Bytes = 1
	p.Tests = []string{"udp"}
	if _, _, e := p.validate(); e == nil {
		t.Fatal("unregistered service")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/short" {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write([]byte("x"))
			return
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/ok", 302)
			return
		}
		if r.URL.Path == "/ok" {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("error"))
	}))
	defer srv.Close()
	c := srv.Client()
	c.CheckRedirect = noExitRedirect
	for path, want := range map[string]string{"/short": "tooShort", "/redirect": "response", "/html": "response"} {
		if m := measureHTTP(t.Context(), c, "download", srv.URL+path, 65536); m.Reason != want || m.Speed != 0 {
			t.Fatal(m)
		}
	}
	q := dnsmessage.Question{Name: dnsmessage.MustNewName("example.com."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}
	reply := dnsmessage.Message{Header: dnsmessage.Header{ID: 9, Response: true}, Questions: []dnsmessage.Question{q}}
	bytes, _ := reply.Pack()
	if !validDNSReply(bytes, 9, q) || validDNSReply(bytes, 8, q) || validDNSReply(bytes[:3], 9, q) {
		t.Fatal("invalid reply handling")
	}
	q.Type = dnsmessage.TypeAAAA
	if validDNSReply(bytes, 9, q) {
		t.Fatal("wrong question")
	}
}

func TestLocalMixedProbe(t *testing.T) {
	bins := filepath.SplitList(os.Getenv("SING_BOX_TEST_BINARIES"))
	if len(bins) == 0 {
		t.Skip("set SING_BOX_TEST_BINARIES")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/204" {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(make([]byte, 4096))
		w.(http.Flusher).Flush()
		time.Sleep(40 * time.Millisecond)
		w.Write(make([]byte, 128<<10))
	}))
	defer srv.Close()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(buf[:n]) != nil {
				continue
			}
			m.Response = true
			raw, _ := m.Pack()
			conn.WriteTo(raw, addr)
		}
	}()
	for _, bin := range bins {
		t.Run(filepath.Base(bin), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			conf := dnsObject{"inbounds": []dnsObject{{"type": "mixed", "listen": "127.0.0.1", "listen_port": 0, "users": []dnsObject{{"username": "probe", "password": "testing"}}}}, "outbounds": []dnsObject{{"type": "direct"}}}
			_, e := runIsolatedProbe(ctx, bin, conf, exitListener, func(addr string) (bool, error) {
				client := exitClient(addr, "testing")
				if m := measureHTTP(ctx, client, "connect", srv.URL+"/204", 0); m.State != "ok" {
					t.Error(m)
				}
				if m := measureHTTP(ctx, client, "download", srv.URL, 65536); m.State != "ok" || m.Bytes != 65536 || m.Speed <= 0 || m.Reason != "limit" {
					t.Error(m)
				}
				if m := measureUDP(ctx, addr, "testing", conn.LocalAddr().String()); m.State != "ok" || m.Replies != 3 {
					t.Error(m)
				}
				return true, nil
			})
			if e != nil {
				t.Fatal(e)
			}
		})
	}
}

// Both SOCKS hops and the destination are loopback fixtures. If the first hop
// rejects authentication, the reachable destination must see no extra requests.
func TestProbeTwoHopNoFallback(t *testing.T) {
	bins := filepath.SplitList(os.Getenv("SING_BOX_TEST_BINARIES"))
	if len(bins) == 0 {
		t.Skip("set SING_BOX_TEST_BINARIES")
	}
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(204) }))
	defer server.Close()
	for _, bin := range bins {
		t.Run(filepath.Base(bin), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			hop := func(next func(string)) {
				fixture := dnsObject{"inbounds": []dnsObject{{"type": "mixed", "listen": "127.0.0.1", "listen_port": 0, "users": []dnsObject{{"username": "probe", "password": "ok"}}}}, "outbounds": []dnsObject{{"type": "direct"}}}
				_, err := runIsolatedProbe(ctx, bin, fixture, exitListener, func(addr string) (bool, error) { next(addr); return true, nil })
				if err != nil {
					t.Fatal(err)
				}
			}
			outbound := func(tag, addr, pw string) dnsObject {
				host, port, _ := net.SplitHostPort(addr)
				p, _ := strconv.Atoi(port)
				return dnsObject{"tag": tag, "type": "socks", "server": host, "server_port": p, "username": "probe", "password": pw}
			}
			hop(func(first string) {
				hop(func(second string) {
					before := hits.Load()
					for _, pw := range []string{"ok", "denied"} {
						node := outbound("Exit", second, "ok")
						node["detour"] = "Upstream"
						conf, chain, err := exitProbeConfig(probeRuntime{Outbounds: []dnsObject{node, outbound("Upstream", first, pw), {"type": "direct", "tag": "Unused"}}}, nil, "Exit", "local")
						if err != nil || len(chain) != 2 || len(conf["outbounds"].([]dnsObject)) != 2 {
							t.Fatal(err, chain)
						}
						conf["inbounds"].([]dnsObject)[0]["type"] = "mixed"
						metric, e := runIsolatedProbe(ctx, bin, conf, exitListener, func(addr string) (probeMetric, error) {
							return measureHTTP(ctx, exitClient(addr, "local"), "connect", server.URL, 0), nil
						})
						if e != nil || (pw == "ok") != (metric.State == "ok") || hits.Load() != before+1 {
							t.Fatal(metric, e, hits.Load())
						}
					}
				})
			})
		})
	}
}
