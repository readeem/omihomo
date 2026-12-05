package mixray

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/readeem/mixray/component/dialer"
	"github.com/readeem/mixray/component/resolver"
	"github.com/readeem/mixray/tunnel"
	"github.com/readeem/mixray/tunnel/statistic"

	"github.com/readeem/omixoro/internal/core"
	"github.com/readeem/omixoro/internal/fetch"
	"github.com/readeem/omixoro/internal/httpcause"
	"github.com/readeem/omixoro/internal/protocol"
	"github.com/readeem/omixoro/internal/testdns"
	"github.com/readeem/omixoro/internal/uplink"
)

// mihomo is process-global, so every test shares one core and leaves it
// stopped.
var shared *Core

func TestMain(m *testing.M) {
	home := os.Getenv("OMIXORO_TEST_CORE_HOME")
	var err error
	if home == "" {
		home, err = os.MkdirTemp("", "omixoro-core-")
	}
	if err != nil {
		panic(err)
	}
	// The real ports may belong to a mihomo already running here.
	mixedPort, tailscalePort = freePort(), freePort()
	shared, err = New(home, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		panic(err)
	}
	code := m.Run()
	shared.Stop(context.Background())
	os.RemoveAll(home)
	os.Exit(code)
}

func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func running(t *testing.T, cfg core.Config) *Core {
	t.Helper()
	if err := shared.Apply(t.Context(), cfg); err != nil {
		t.Fatalf("apply: %v", err)
	}
	t.Cleanup(func() { shared.Stop(context.Background()) })
	return shared
}

// A profile that runs without a network: Local reaches everything
// directly, Dead is a SOCKS proxy nothing listens on.
func profile() core.Profile {
	return core.Profile{
		Proxies: []core.Proxy{
			{Name: "Local", Type: "direct"},
			{Name: "Dead", Type: "socks5", Options: map[string]any{"server": "127.0.0.1", "port": 1}},
		},
		Groups: []core.Group{
			{Name: "Proxy", Type: "select", Members: []string{"Local", "Dead", "Auto"}},
			{Name: "Auto", Type: "url-test", Members: []string{"Local", "Dead"},
				Options: map[string]any{"url": "http://127.0.0.1:1/", "interval": 3600}},
			{Name: "GLOBAL", Type: "select", Members: []string{"Dead"}},
		},
		Rules: []core.Rule{
			{Type: "DOMAIN-SUFFIX", Value: "owner.example", Target: "DIRECT", Source: protocol.SourceUser},
			{Type: "RULE-SET", Value: "blocked", Target: "REJECT", Source: protocol.SourceSubscription},
			{Type: "MATCH", Target: "Proxy", Source: protocol.SourceSubscription},
		},
		RuleSets: []core.RuleSet{{Name: "blocked", Behavior: "domain", Payload: []string{"+.blocked.example"}}},
	}
}

func testConfig() core.Config {
	return core.Config{Mode: protocol.ModeRule, Profile: profile()}
}

func TestAStoppedCoreRefusesCalls(t *testing.T) {
	c := running(t, testConfig())
	if err := c.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := c.Stop(t.Context()); err != nil {
		t.Fatalf("a second stop: %v", err)
	}
	if _, err := c.Groups(t.Context(), core.Config{}); !errors.Is(err, core.ErrNotRunning) {
		t.Errorf("groups = %v, want ErrNotRunning", err)
	}
	if _, err := c.Rules(t.Context()); !errors.Is(err, core.ErrNotRunning) {
		t.Errorf("rules = %v, want ErrNotRunning", err)
	}
	if _, err := c.DialContext(t.Context(), "tcp", "127.0.0.1:1"); !errors.Is(err, core.ErrNotRunning) {
		t.Errorf("dial = %v, want ErrNotRunning", err)
	}
}

func TestGroupsFollowTheProfile(t *testing.T) {
	c := running(t, testConfig())
	groups, err := c.Groups(t.Context(), core.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, g := range groups {
		names = append(names, g.Name)
	}
	if !slices.Equal(names, []string{"Proxy", "Auto"}) {
		t.Fatalf("groups = %v, want the profile's order without GLOBAL", names)
	}
	proxy := groups[0]
	if proxy.Type != "select" || !proxy.Selectable {
		t.Errorf("Proxy = %+v, want a selectable select group", proxy)
	}
	var types []string
	for _, m := range proxy.Members {
		types = append(types, m.Name+":"+m.Type)
	}
	if !slices.Equal(types, []string{"Local:direct", "Dead:socks5", "Auto:url-test"}) {
		t.Errorf("members = %v", types)
	}
	if auto := groups[1]; auto.Selectable || auto.Type != "url-test" {
		t.Errorf("Auto = %+v, want an automatic group", auto)
	}
}

func TestConfigRevisionsFollowContentNotNames(t *testing.T) {
	revisions := func(cfg core.Config) map[string]string {
		t.Helper()
		groups, err := running(t, cfg).Groups(t.Context(), core.Config{})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, m := range groups[0].Members {
			out[m.Name] = m.Revision
		}
		return out
	}
	before := revisions(testConfig())
	changed := testConfig()
	changed.Profile.Proxies[1].Options = map[string]any{"server": "127.0.0.1", "port": 2}
	after := revisions(changed)
	if before["Dead"] == "" || before["Dead"] == after["Dead"] {
		t.Errorf("Dead's revision %q -> %q, want a new one for a new port", before["Dead"], after["Dead"])
	}
	if before["Local"] == "" || before["Local"] != after["Local"] {
		t.Errorf("Local's revision %q -> %q, want it unchanged", before["Local"], after["Local"])
	}
	renamed := testConfig()
	renamed.Profile.Proxies[1].Name = "Gone"
	for _, g := range renamed.Profile.Groups {
		g.Members[slices.Index(g.Members, "Dead")] = "Gone"
	}
	if got := revisions(renamed)["Gone"]; got != before["Dead"] {
		t.Errorf("a renamed config's revision %q, want %q", got, before["Dead"])
	}
}

func TestGroupsLabelVLESSConfigs(t *testing.T) {
	cfg := core.Config{Mode: protocol.ModeRule, Profile: core.Profile{
		Proxies: []core.Proxy{{Name: "Reality", Type: "vless", Options: map[string]any{
			"server": "127.0.0.1", "port": 1, "uuid": "92d696db-0166-464e-91bb-b65f72b3d665",
			"tls": true, "servername": "proxy.example", "flow": "xtls-rprx-vision",
			"reality-opts": map[string]any{"public-key": base64.RawURLEncoding.EncodeToString(append(make([]byte, 31), 9)), "short-id": "0123"},
		}}},
		Groups: []core.Group{{Name: "Proxy", Type: "select", Members: []string{"Reality"}}},
		Rules:  []core.Rule{{Type: "MATCH", Target: "Proxy", Source: protocol.SourceSubscription}},
	}}
	for _, sample := range []struct{ name, network string }{
		{"XHTTP", "xhttp"}, {"WebSocket", "ws"}, {"gRPC", "grpc"}, {"Raw", "tcp"},
	} {
		cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: sample.name, Type: "vless", Options: map[string]any{
			"server": "127.0.0.1", "port": 1, "uuid": "92d696db-0166-464e-91bb-b65f72b3d665",
			"tls": true, "servername": "proxy.example", "network": sample.network,
		}})
		cfg.Profile.Groups[0].Members = append(cfg.Profile.Groups[0].Members, sample.name)
	}
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "Combined", Type: "vless", Options: map[string]any{
		"server": "127.0.0.1", "port": 1, "uuid": "92d696db-0166-464e-91bb-b65f72b3d665",
		"tls": true, "servername": "proxy.example", "network": "xhttp",
		"reality-opts": cfg.Profile.Proxies[0].Options["reality-opts"],
	}})
	cfg.Profile.Groups[0].Members = append(cfg.Profile.Groups[0].Members, "Combined")
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "Incomplete Reality", Type: "vless", Options: map[string]any{
		"server": "127.0.0.1", "port": 1, "uuid": "92d696db-0166-464e-91bb-b65f72b3d665", "tls": true,
		"reality-opts": map[string]any{"public-key": "", "short-id": "0123"},
	}})
	cfg.Profile.Groups[0].Members = append(cfg.Profile.Groups[0].Members, "Incomplete Reality")
	want := []string{"REALITY", "XHTTP", "WebSocket", "gRPC", "", "XHTTP", ""}
	for _, engine := range []protocol.CoreName{protocol.CoreMihomo, protocol.CoreXray} {
		t.Run(string(engine), func(t *testing.T) {
			cfg.Core = engine
			c := running(t, cfg)
			groups, err := c.Groups(t.Context(), core.Config{})
			if err != nil {
				t.Fatal(err)
			}
			if len(groups) != 1 || len(groups[0].Members) != len(want) {
				t.Fatalf("groups = %+v", groups)
			}
			for i, member := range groups[0].Members {
				if member.Type != "vless" || member.Label != want[i] {
					t.Errorf("member %d = %+v, want VLESS labeled %q", i, member, want[i])
				}
			}
		})
	}
}

func TestSelect(t *testing.T) {
	c := running(t, testConfig())
	if err := c.Select(t.Context(), core.Config{}, "Proxy", "Dead"); err != nil {
		t.Fatal(err)
	}
	groups, _ := c.Groups(t.Context(), core.Config{})
	if groups[0].Now != "Dead" {
		t.Errorf("Proxy now = %q, want Dead", groups[0].Now)
	}
	c.Stop(t.Context())
	c = running(t, testConfig())
	if groups, _ := c.Groups(t.Context(), core.Config{}); groups[0].Now != "Dead" {
		t.Errorf("Proxy now after a restart = %q, want the selection kept", groups[0].Now)
	}
	for _, tc := range []struct{ group, proxy string }{
		{"Proxy", "Nowhere"}, {"Nowhere", "Local"}, {"Auto", "Local"}, {"GLOBAL", "Dead"},
	} {
		if err := c.Select(t.Context(), core.Config{}, tc.group, tc.proxy); !errors.Is(err, core.ErrNotFound) {
			t.Errorf("select %s in %s = %v, want ErrNotFound", tc.proxy, tc.group, err)
		}
	}
}

func TestConfigsCanBeSelectedWhileStopped(t *testing.T) {
	cfg := testConfig()
	cfg.Profile.Groups[0].Name = "Offline selection"
	cfg.Profile.Rules = []core.Rule{{Type: "MATCH", Target: "Offline selection"}}
	t.Cleanup(func() {
		if err := shared.Select(context.Background(), cfg, "Offline selection", "Local"); err != nil {
			t.Error(err)
		}
	})
	c := shared
	groups, err := c.Groups(t.Context(), cfg)
	if err != nil || len(groups) != 2 || groups[0].Members[1].Name != "Dead" {
		t.Fatalf("offline groups: %+v, %v", groups, err)
	}
	if groups[0].Now != "Local" {
		t.Fatalf("initial offline selection: %+v", groups[0])
	}
	if err := c.Select(t.Context(), cfg, "Offline selection", "Dead"); err != nil {
		t.Fatal(err)
	}
	groups, err = c.Groups(t.Context(), cfg)
	if err != nil || groups[0].Now != "Dead" {
		t.Fatalf("offline selection: %+v, %v", groups, err)
	}
	if _, err := c.TestDelay(t.Context(), "Proxy", nil, ""); !errors.Is(err, core.ErrNotRunning) {
		t.Fatalf("offline latency test: %v", err)
	}
	if _, err := c.DialContext(t.Context(), "tcp", "127.0.0.1:1"); !errors.Is(err, core.ErrNotRunning) {
		t.Fatalf("offline selection started the core: %v", err)
	}
	c = running(t, cfg)
	groups, err = c.Groups(t.Context(), cfg)
	if err != nil || groups[0].Now != "Dead" {
		t.Fatalf("selection after start: %+v, %v", groups, err)
	}
}

func TestOfflineConfigsDoNotRequireRoutingData(t *testing.T) {
	cfg := testConfig()
	cfg.Profile.Groups[0].Name = "Without routing data"
	cfg.Profile.Rules = []core.Rule{{Type: "GEOSITE", Value: "missing", Target: "DIRECT"}}
	cfg.DNSDestination = "Unavailable destination"
	t.Cleanup(func() {
		if err := shared.Select(context.Background(), cfg, "Without routing data", "Local"); err != nil {
			t.Error(err)
		}
	})
	groups, err := shared.Groups(t.Context(), cfg)
	if err != nil || len(groups) != 2 || groups[0].Now != "Local" {
		t.Fatalf("offline groups without routing data: %+v, %v", groups, err)
	}
	if err := shared.Select(t.Context(), cfg, "Without routing data", "Dead"); err != nil {
		t.Fatal(err)
	}
	groups, err = shared.Groups(t.Context(), cfg)
	if err != nil || groups[0].Now != "Dead" {
		t.Fatalf("offline selection without routing data: %+v, %v", groups, err)
	}
}

func TestRulesCarryTheirSources(t *testing.T) {
	cfg := testConfig()
	cfg.Tailscale = true
	c := running(t, cfg)
	rules, err := c.Rules(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rules {
		got = append(got, r.Source+" "+r.Type+","+r.Value+","+r.Target)
	}
	want := []string{
		"user DOMAIN-SUFFIX,owner.example,DIRECT",
		"omihomo IP-CIDR,100.64.0.0/10,DIRECT",
		"omihomo IP-CIDR,fd7a:115c:a1e0::/48,DIRECT",
		"omihomo DOMAIN-SUFFIX,tailscale.com,GLOBAL",
		"omihomo DOMAIN-SUFFIX,tailscale.io,GLOBAL",
		"subscription RULE-SET,blocked,REJECT",
		"subscription MATCH,,Proxy",
	}
	if !slices.Equal(got, want) {
		t.Errorf("rules =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestDelay(t *testing.T) {
	var rejectIPv4 atomic.Bool
	var rejectIPv6 atomic.Bool
	ipv4 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Redirect(w, r, "/trace", http.StatusFound)
			return
		}
		if rejectIPv4.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ipv4.Close()
	ipv6 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Redirect(w, r, "/trace", http.StatusFound)
			return
		}
		if rejectIPv6.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ipv6.Close()
	old4, old6 := delayURL, delayIPv6URL
	delayURL, delayIPv6URL = ipv4.URL, ipv6.URL
	defer func() { delayURL, delayIPv6URL = old4, old6 }()

	c := running(t, testConfig())
	before, err := c.Groups(t.Context(), core.Config{})
	if err != nil {
		t.Fatal(err)
	}
	delays, err := c.TestDelay(t.Context(), "Proxy", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if delays.Delays["Local"] <= 0 || delays.Delays["Dead"] != 0 || len(delays.Delays) != 3 {
		t.Errorf("delays = %v, want Local measured, Dead failed, every member tested", delays)
	}
	groups, err := c.Groups(t.Context(), core.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before[0].Members, groups[0].Members) {
		t.Errorf("manual tests changed the core's health history: %v -> %v", before[0].Members, groups[0].Members)
	}
	rejectIPv6.Store(true)
	if delays, err := c.TestDelay(t.Context(), "Proxy", []string{"Local"}, ""); err != nil || delays.Delays["Local"] <= 0 || len(delays.Delays) != 1 {
		t.Errorf("one proxy = %v, %v", delays, err)
	}
	rejectIPv4.Store(true)
	if result, err := c.TestDelay(t.Context(), "Proxy", []string{"Local"}, ""); err != nil || result.Failures["Local"] != "IPv4: HTTP 503\nIPv6: HTTP 502" {
		t.Fatalf("both families failed: %+v, %v", result, err)
	}
	rejectIPv6.Store(false)
	if delays, err := c.TestDelay(t.Context(), "Proxy", []string{"Local"}, ""); err != nil || delays.Delays["Local"] <= 0 {
		t.Errorf("IPv6 fallback = %v, %v", delays, err)
	}
	eof := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	defer eof.Close()
	tls := httptest.NewTLSServer(http.NotFoundHandler())
	defer tls.Close()
	delayURL, delayIPv6URL = eof.URL, tls.URL
	if result, err := c.TestDelay(t.Context(), "Proxy", []string{"Local"}, ""); err != nil ||
		result.Failures["Local"] != "IPv4: EOF\nIPv6: TLS handshake failed: certificate verification failed" {
		t.Fatalf("HTTP transport failures: %+v, %v", result, err)
	}

	if _, err := c.TestDelay(t.Context(), "Proxy", []string{"Nowhere"}, ""); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("unknown proxy = %v, want ErrNotFound", err)
	}
	if _, err := c.TestDelay(t.Context(), "Nowhere", nil, ""); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("unknown group = %v, want ErrNotFound", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.TestDelay(ctx, "Proxy", nil, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled group test returned %v", err)
	}
}

func TestQueuedConfigsProbeBothFamiliesConcurrently(t *testing.T) {
	ipv6Started := make(chan struct{})
	var once sync.Once
	ipv4 := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-ipv6Started:
		case <-r.Context().Done():
		}
	}))
	defer ipv4.Close()
	ipv6 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() { close(ipv6Started) })
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ipv6.Close()
	old4, old6 := delayURL, delayIPv6URL
	delayURL, delayIPv6URL = ipv4.URL, ipv6.URL
	defer func() { delayURL, delayIPv6URL = old4, old6 }()

	cfg := testConfig()
	group := &cfg.Profile.Groups[0]
	group.Members = nil
	for i := range 17 {
		name := fmt.Sprintf("IPv6 config %d", i+1)
		cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: name, Type: "direct"})
		group.Members = append(group.Members, name)
	}
	c := running(t, cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	delays, err := c.TestDelay(ctx, group.Name, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range group.Members {
		if delays.Delays[name] <= 0 {
			t.Errorf("%s never got a successful IPv6 probe", name)
		}
	}
}

func TestBothUnresponsiveFamiliesGetFiveSeconds(t *testing.T) {
	started := make(chan struct{}, 2)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer slow.Close()
	old4, old6 := delayURL, delayIPv6URL
	delayURL, delayIPv6URL = slow.URL, slow.URL
	defer func() { delayURL, delayIPv6URL = old4, old6 }()
	c := running(t, testConfig())
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	start := time.Now()
	result, err := c.TestDelay(ctx, "Proxy", []string{"Local"}, "")
	if err != nil || result.Failures["Local"] != "IPv4: deadline exceeded\nIPv6: deadline exceeded" {
		t.Fatalf("timed probe = %+v, %v", result, err)
	}
	if elapsed := time.Since(start); elapsed < core.ProbeTimeout || len(started) != 2 {
		t.Fatalf("probe ran for %s and started %d requests", elapsed, len(started))
	}
}

func TestProbesResolveHostnameWhenProxiedDNSStalls(t *testing.T) {
	var providerCalls, proxiedCalls atomic.Int32
	uplinkDNS := testdns.Serve(t, "127.0.0.1:0", "127.0.0.1")
	previousNetwork, previousNameservers := shared.uplink, defaultNameservers
	shared.uplink = uplink.Network{Discover: func(context.Context) ([]uplink.Link, error) {
		providerCalls.Add(1)
		return []uplink.Link{{Name: "lo", Addresses: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")}, DNS: []netip.AddrPort{uplinkDNS}}}, nil
	}}
	t.Cleanup(func() { shared.uplink, defaultNameservers = previousNetwork, previousNameservers })

	stalled := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		proxiedCalls.Add(1)
		<-r.Context().Done()
	}))
	defer stalled.Close()
	defaultNameservers = []string{stalled.URL}
	forward := connectProxy(t, nil)
	port := forward.Listener.Addr().(*net.TCPAddr).Port
	trace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if providerCalls.Load() == 0 {
			t.Error("the probe reached its endpoint before uplink DNS")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer trace.Close()
	old4, old6 := delayURL, delayIPv6URL
	delayURL, delayIPv6URL = trace.URL, trace.URL
	defer func() { delayURL, delayIPv6URL = old4, old6 }()

	cfg := testConfig()
	cfg.DNSDestination = "Local"
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "Hostname", Type: "http", Options: map[string]any{"server": "proxy.example", "port": port}})
	cfg.Profile.Groups[0].Members = []string{"Hostname"}
	cfg.OmixoroRulesDisabled = true
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "Routed", Type: "http", Options: map[string]any{"server": "routed.example", "port": port}})
	cfg.Profile.Rules = []core.Rule{{Type: "MATCH", Target: "Routed"}}
	c := running(t, cfg)
	result, err := c.TestDelay(t.Context(), "Proxy", nil, "")
	if err != nil || result.Delays["Hostname"] <= 0 {
		t.Fatalf("delay after DNS fallback = %+v, %v", result, err)
	}

	before := proxiedCalls.Load()
	_, failure := core.ProbeHTTP(t.Context(), trace.URL, func(ctx context.Context, address string) (func(context.Context) (net.Conn, error), error) {
		return c.PrepareProbe(ctx, "", address)
	}, func(response *http.Response) error {
		if response.StatusCode != http.StatusNoContent {
			return httpcause.StatusError{Code: response.StatusCode}
		}
		return nil
	})
	if failure != "" || proxiedCalls.Load() <= before {
		t.Fatalf("rule-selected probe did not use DNS fallback: %q", failure)
	}
}

func TestPreparedProbeUsesHostnameAnswersInColdGRPCDial(t *testing.T) {
	for _, engine := range []protocol.CoreName{protocol.CoreMihomo, protocol.CoreXray} {
		t.Run(string(engine), func(t *testing.T) { checkPreparedGRPCDial(t, engine) })
	}
}

func serveDoH(t *testing.T, address func(context.Context, dns.Question) net.IP) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if r.Method == http.MethodGet {
			body, err = base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
		}
		query := new(dns.Msg)
		if err = errors.Join(err, query.Unpack(body)); err != nil {
			t.Error(err)
			return
		}
		answer := new(dns.Msg).SetReply(query)
		q := query.Question[0]
		if ip := address(r.Context(), q); q.Qtype == dns.TypeA && ip != nil {
			answer.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Name, Rrtype: q.Qtype, Class: q.Qclass, Ttl: 60}, A: ip}}
		}
		wire, _ := answer.Pack()
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(wire)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/dns-query"
}

func checkPreparedGRPCDial(t *testing.T, engine protocol.CoreName) {
	t.Helper()
	var queries atomic.Int32
	var ordinary atomic.Bool
	started := make(chan struct{})
	var first sync.Once
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ordinary.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		io.Copy(io.Discard, r.Body)
		first.Do(func() { close(started) })
		<-r.Context().Done()
	}))
	defer stalled.Close()
	doh := serveDoH(t, func(ctx context.Context, _ dns.Question) net.IP {
		select {
		case <-started:
		case <-ctx.Done():
			return nil
		}
		queries.Add(1)
		if ordinary.Load() {
			return net.IPv4(192, 0, 2, 1)
		}
		return net.IPv4(127, 0, 0, 1)
	})
	previous := defaultNameservers
	defaultNameservers = []string{stalled.URL, doh}
	t.Cleanup(func() { defaultNameservers = previous })

	arrived := make(chan struct{}, 1)
	grpc := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor == 2 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
			select {
			case arrived <- struct{}{}:
			default:
			}
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	grpc.EnableHTTP2 = true
	grpc.StartTLS()
	defer grpc.Close()

	cfg := testConfig()
	cfg.Core = engine
	cfg.DNSDestination = "Local"
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "gRPC", Type: "vless", Options: map[string]any{
		"server": "grpc.example", "port": grpc.Listener.Addr().(*net.TCPAddr).Port, "network": "grpc",
		"uuid": "00000000-0000-4000-8000-000000000001", "tls": true, "skip-cert-verify": true,
	}})
	c := running(t, cfg)
	prepare, cancel := context.WithCancel(t.Context())
	defer cancel()
	dial, err := c.PrepareProbe(prepare, "gRPC", "192.0.2.1:443")
	if err != nil {
		t.Fatal(err)
	}
	before := queries.Load()
	if before != 2 {
		t.Fatalf("preparation sent %d DNS queries, want A and AAAA", before)
	}
	ordinary.Store(true)
	ips, err := resolver.LookupIPv4WithResolver(t.Context(), "grpc.example", resolver.ProxyServerHostResolver)
	if err != nil || len(ips) != 1 || ips[0] != netip.MustParseAddr("192.0.2.1") {
		t.Fatalf("ordinary DNS used the prepared probe answer: %v, %v", ips, err)
	}
	before = queries.Load()
	ping, stop := context.WithTimeout(t.Context(), core.ProbeTimeout)
	defer stop()
	conn, err := dial(ping)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	_, _ = conn.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
	select {
	case <-arrived:
	case <-ping.Done():
		t.Fatal("the cold gRPC transport never reached the proxy")
	}
	if after := queries.Load(); after != before {
		t.Fatalf("the timed request repeated DNS: %d queries before, %d after", before, after)
	}
}

func TestPreparedProbeCannotDialAfterStop(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	cfg := testConfig()
	c := running(t, cfg)
	var probes []func(context.Context) (net.Conn, error)
	for range 2 {
		dial, err := c.PrepareProbe(t.Context(), "Local", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		probes = append(probes, dial)
	}
	if err := c.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	check := func(dial func(context.Context) (net.Conn, error)) {
		t.Helper()
		conn, err := dial(t.Context())
		if conn != nil {
			conn.Close()
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("dial from the stopped core returned %v, want cancellation", err)
		}
	}
	check(probes[0])
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	check(probes[1])
}

func TestStopCancelsAnInFlightDelayBatch(t *testing.T) {
	started := make(chan struct{})
	var first sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		first.Do(func() { close(started) })
		<-r.Context().Done()
	}))
	defer server.Close()
	old4, old6 := delayURL, delayIPv6URL
	delayURL, delayIPv6URL = server.URL, server.URL
	t.Cleanup(func() { delayURL, delayIPv6URL = old4, old6 })
	c := running(t, testConfig())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := c.TestDelay(ctx, "Proxy", []string{"Local"}, "")
		finished <- err
	}()
	deadline, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	select {
	case <-started:
	case <-deadline.Done():
		t.Fatal("delay probe did not reach the endpoint")
	}
	if err := c.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("delay test returned %v, want cancellation", err)
		}
	case <-deadline.Done():
		t.Fatal("delay batch survived stop")
	}
}

func TestPreparedProbeDialsItsSelectedRoundRobinMember(t *testing.T) {
	cfg := testConfig()
	const probeAddress = "192.0.2.1:443"
	const healthAddress = "127.0.0.1:80"
	for i, status := range []int{http.StatusProxyAuthRequired, http.StatusBadGateway} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != healthAddress {
				w.WriteHeader(status)
				return
			}
			conn, tunnel, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			tunnel.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
			tunnel.Flush()
			if _, err := http.ReadRequest(tunnel.Reader); err != nil {
				return
			}
			tunnel.WriteString("HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
			tunnel.Flush()
		}))
		t.Cleanup(srv.Close)
		cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: fmt.Sprintf("Node %d", i), Type: "http", Options: map[string]any{
			"server": "127.0.0.1", "port": srv.Listener.Addr().(*net.TCPAddr).Port,
		}})
	}
	cfg.Profile.Groups = append(cfg.Profile.Groups, core.Group{Name: "Rotate", Type: "load-balance", Members: []string{"Node 0", "Node 1"}, Options: map[string]any{"strategy": "round-robin", "url": "http://" + healthAddress + "/"}})
	c := running(t, cfg)
	first, err := c.PrepareProbe(t.Context(), "Rotate", probeAddress)
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.PrepareProbe(t.Context(), "Rotate", probeAddress)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dial func(context.Context) (net.Conn, error)
		want string
	}{{second, "HTTP 502"}, {first, "HTTP 407: proxy authentication required"}} {
		ctx, cancel := context.WithTimeout(t.Context(), core.ProbeTimeout)
		conn, err := tc.dial(ctx)
		cancel()
		if conn != nil {
			conn.Close()
		}
		if err == nil || httpcause.ProbeFailure(err, "unknown failure") != tc.want {
			t.Fatalf("selected member's dial got %v, want %s", err, tc.want)
		}
	}
}

func TestDialGoesThroughTheRules(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ip=192.0.2.7\n")
	}))
	defer srv.Close()
	c := running(t, testConfig())
	// Selections outlive a config, so an earlier test may have left Dead.
	if err := c.Select(t.Context(), core.Config{}, "Proxy", "Local"); err != nil {
		t.Fatal(err)
	}

	conn, err := c.DialContext(t.Context(), "tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 512)
	n, err := conn.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "ip=192.0.2.7") {
		t.Fatalf("read %q, %v; want the server's answer", buf[:n], err)
	}

	conns, err := c.Connections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if conns.Open != 1 || len(conns.Connections) != 1 {
		t.Fatalf("connections = %+v, want the one dial", conns)
	}
	got := conns.Connections[0]
	if got.Chain != "Local" || got.Inbound != "inner" || got.Network != "tcp" || got.Rule != "Match" {
		t.Errorf("connection = %+v, want inner tcp matched to Local", got)
	}
	if err := c.CloseConnections(t.Context(), []string{"gone", got.ID}); err != nil {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		conns, _ := c.Connections(deadline)
		if conns.Open == 0 && conns.Summary.Closed == 1 {
			break
		}
		select {
		case <-deadline.Done():
			t.Fatalf("connection did not finish after closing: %+v", conns)
		case <-time.After(time.Millisecond):
		}
	}
	if _, err := c.DialContext(t.Context(), "udp", srv.Listener.Addr().String()); err == nil {
		t.Error("a UDP dial succeeded")
	}
}

func TestAConfigThatDoesNotParseChangesNothing(t *testing.T) {
	c := running(t, testConfig())
	bad := testConfig()
	bad.Profile.Rules = append(bad.Profile.Rules[:1:1], core.Rule{Type: "MATCH", Target: "Nowhere", Source: protocol.SourceSubscription})
	if err := c.Apply(t.Context(), bad); err == nil {
		t.Fatal("a rule naming an unknown group applied")
	}
	rules, err := c.Rules(t.Context())
	if err != nil || len(rules) != 3 {
		t.Errorf("rules after the failure = %v, %v; want the previous three", rules, err)
	}
	if groups, err := c.Groups(t.Context(), core.Config{}); err != nil || len(groups) != 2 {
		t.Errorf("groups after the failure = %v, %v", groups, err)
	}
}

func TestAFailedTUNKeepsThePreviousConfig(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root TUN would start")
	}
	c := running(t, testConfig())
	withTUN := testConfig()
	withTUN.TUN = true
	err := c.Apply(t.Context(), withTUN)
	if err == nil || !strings.Contains(err.Error(), "TUN did not start") {
		t.Fatalf("apply with TUN unprivileged = %v, want a TUN failure", err)
	}
	if strings.Contains(err.Error(), "no reason was logged") {
		t.Errorf("the failure does not say why: %v", err)
	}
	if _, err := c.Groups(t.Context(), core.Config{}); err != nil {
		t.Errorf("the previous config is gone: %v", err)
	}

	c.Stop(t.Context())
	if err := c.Apply(t.Context(), withTUN); err == nil {
		t.Fatal("TUN started unprivileged")
	}
	if _, err := c.Groups(t.Context(), core.Config{}); !errors.Is(err, core.ErrNotRunning) {
		t.Errorf("a failed start left the core running: %v", err)
	}
}

func TestOneCorePerProcess(t *testing.T) {
	if _, err := New(t.TempDir(), nil); err == nil {
		t.Fatal("a second core was created")
	}
}

func TestTraffic(t *testing.T) {
	c := running(t, testConfig())
	if _, err := c.Traffic(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestAnEmptyProfileRunsDirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	c := running(t, core.Config{Mode: protocol.ModeRule})
	if groups, err := c.Groups(t.Context(), core.Config{}); err != nil || len(groups) != 0 {
		t.Fatalf("groups = %v, %v", groups, err)
	}
	conn, err := c.DialContext(t.Context(), "tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	if n, err := conn.Read(buf); err != nil || !strings.HasPrefix(string(buf[:n]), "HTTP/1.1 200") {
		t.Fatalf("read %q, %v", buf[:n], err)
	}
}

// mihomo applies a config's general settings to the live engine while it
// parses; a config that never applies must not route anything meanwhile.
func TestARejectedConfigNeverRoutes(t *testing.T) {
	c := running(t, testConfig())
	bad := testConfig()
	bad.Mode = protocol.ModeDirect
	for i := range 5000 {
		bad.Profile.Rules = append(bad.Profile.Rules, core.Rule{Type: "DOMAIN", Value: fmt.Sprintf("d%d.example", i), Target: "Proxy"})
	}
	bad.Profile.Rules = append(bad.Profile.Rules, core.Rule{Type: "MATCH", Target: "Nowhere"})

	done := make(chan struct{})
	leaked := make(chan string, 1)
	go func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			if m := tunnel.Mode(); m != tunnel.Rule {
				leaked <- m.String()
				return
			}
		}
	}()
	err := c.Apply(t.Context(), bad)
	close(done)
	if err == nil {
		t.Fatal("the bad config applied")
	}
	select {
	case m := <-leaked:
		t.Fatalf("the engine ran in %s mode while a rejected config parsed", m)
	default:
	}
	if m := tunnel.Mode(); m != tunnel.Rule {
		t.Errorf("mode after the failure = %s", m)
	}
}

func TestAMalformedRegexFailsTheApply(t *testing.T) {
	c := running(t, testConfig())
	bad := testConfig()
	bad.Profile.Groups[1].Options["filter"] = "["
	if err := c.Apply(t.Context(), bad); err == nil {
		t.Fatal("a group with a broken filter applied")
	}
	if _, err := c.Groups(t.Context(), core.Config{}); err != nil {
		t.Errorf("the previous config is gone: %v", err)
	}
}

func TestATakenPortFailsTheApply(t *testing.T) {
	for _, network := range []string{"tcp", "udp"} {
		t.Run(network, func(t *testing.T) {
			c := running(t, testConfig())
			c.Stop(t.Context())
			addr := fmt.Sprintf("127.0.0.1:%d", mixedPort)
			var (
				taken io.Closer
				err   error
			)
			if network == "tcp" {
				taken, err = net.Listen("tcp", addr)
			} else {
				taken, err = net.ListenPacket("udp", addr)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer taken.Close()
			err = c.Apply(t.Context(), testConfig())
			if err == nil || !strings.Contains(err.Error(), "did not open") {
				t.Fatalf("apply with %s taken = %v", network, err)
			}
			if _, err := c.Groups(t.Context(), core.Config{}); !errors.Is(err, core.ErrNotRunning) {
				t.Errorf("the core runs with no way in: %v", err)
			}
		})
	}
}

// A reload whose listener fails puts the previous config back, local
// proxy port included.
func TestAFailedListenerKeepsThePreviousConfig(t *testing.T) {
	c := running(t, testConfig())
	taken, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", tailscalePort))
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	withTailscale := testConfig()
	withTailscale.Tailscale = true
	if err := c.Apply(t.Context(), withTailscale); err == nil || !strings.Contains(err.Error(), "Tailscale") {
		t.Fatalf("apply with the Tailscale port taken = %v", err)
	}
	rules, err := c.Rules(t.Context())
	if err != nil || len(rules) != 3 {
		t.Fatalf("rules after the failure = %v, %v; want the previous config's", rules, err)
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", mixedPort), time.Second)
	if err != nil {
		t.Fatalf("the local proxy port is closed after the restore: %v", err)
	}
	conn.Close()
}

func TestARuleSetWithUnreadableLinesFailsTheApply(t *testing.T) {
	for _, rs := range []core.RuleSet{
		{Name: "blocked", Behavior: "classical", Payload: []string{"DOMAIN,a.example", "GEOIP,CN"}},
		{Name: "blocked", Behavior: "ipcidr", Payload: []string{"10.0.0.0/8", "not an address"}},
		{Name: "blocked", Behavior: "domain", Payload: []string{"a.example", "a/b"}},
	} {
		cfg := testConfig()
		cfg.Profile.RuleSets = []core.RuleSet{rs}
		if err := shared.Apply(t.Context(), cfg); !errors.Is(err, core.ErrInvalid) || !strings.Contains(err.Error(), "do not parse") {
			t.Errorf("%s set with a bad line = %v", rs.Behavior, err)
		}
	}
	if _, err := shared.Groups(t.Context(), core.Config{}); !errors.Is(err, core.ErrNotRunning) {
		t.Errorf("a refused config started the core: %v", err)
	}
}

func TestABadIntervalFailsTheApply(t *testing.T) {
	cfg := testConfig()
	cfg.Profile.Groups[1].Options["interval"] = -1
	if err := shared.Apply(t.Context(), cfg); err == nil {
		t.Fatal("a negative health check interval applied")
	}
}

func TestACancelledDialNeverConnects(t *testing.T) {
	c := running(t, testConfig())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if conn, err := c.DialContext(ctx, "tcp", "127.0.0.1:1"); err == nil {
		conn.Close()
		t.Fatal("a cancelled dial connected")
	}
}

func TestARestoreThatFailsStops(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root TUN would start")
	}
	withTailscale := testConfig()
	withTailscale.Tailscale = true
	c := running(t, withTailscale)
	var taken net.Listener
	afterRestoreStop = func() {
		taken, _ = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", tailscalePort))
	}
	defer func() {
		afterRestoreStop = func() {}
		if taken != nil {
			taken.Close()
		}
	}()
	bad := withTailscale
	bad.Profile.RuleSets = nil
	bad.Profile.Rules = []core.Rule{{Type: "MATCH", Target: "Proxy"}}
	bad.TUN = true
	err := c.Apply(t.Context(), bad)
	if !errors.Is(err, core.ErrStopped) {
		t.Fatalf("apply = %v, want ErrStopped", err)
	}
	if taken == nil {
		t.Fatal("the test could not take the port")
	}
	if _, err := c.Groups(t.Context(), core.Config{}); !errors.Is(err, core.ErrNotRunning) {
		t.Errorf("the core claims to run: %v", err)
	}
}

// socks5 answers a CONNECT only once released, then echoes.
func socks5(t *testing.T, requested chan<- struct{}, release <-chan struct{}) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 512)
				if _, err := io.ReadAtLeast(conn, buf, 3); err != nil {
					return
				}
				conn.Write([]byte{5, 0})
				if _, err := conn.Read(buf); err != nil {
					return
				}
				select {
				case requested <- struct{}{}:
				default:
				}
				<-release
				conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
				io.Copy(conn, conn)
			}()
		}
	}()
	t.Cleanup(func() { l.Close() })
	return l
}

func TestADialInFlightAtStopIsClosed(t *testing.T) {
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	requested := make(chan struct{}, 1)
	upstream := socks5(t, requested, release)
	cfg := testConfig()
	port := upstream.Addr().(*net.TCPAddr).Port
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "Slow", Type: "socks5",
		Options: map[string]any{"server": "127.0.0.1", "port": port}})
	cfg.Profile.Groups[0].Members = append(cfg.Profile.Groups[0].Members, "Slow")
	c := running(t, cfg)
	if err := c.Select(t.Context(), core.Config{}, "Proxy", "Slow"); err != nil {
		t.Fatal(err)
	}
	conn, err := c.DialContext(t.Context(), "tcp", "192.0.2.1:80")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	select {
	case <-requested:
	case <-time.After(5 * time.Second):
		t.Fatal("dial did not reach the upstream")
	}
	if err := c.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	unblock()
	go io.WriteString(conn, "after-stop")
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadAll(conn); err != nil {
		t.Fatalf("the late connection stayed open: %v", err)
	}
	if conns := statistic.DefaultManager.Snapshot().Connections; len(conns) != 0 {
		t.Errorf("%d connections outlived the stop", len(conns))
	}
}

// A drain belongs to its stop: a start right after must keep its
// connections.
func TestADrainSparesTheNextStart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	c := running(t, testConfig())
	c.Stop(t.Context())
	c = running(t, testConfig())
	if err := c.Select(t.Context(), core.Config{}, "Proxy", "Local"); err != nil {
		t.Fatal(err)
	}
	conn, err := c.DialContext(t.Context(), "tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	time.Sleep(10 * drainTick)
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	if n, err := conn.Read(buf); err != nil || !strings.HasPrefix(string(buf[:n]), "HTTP/1.1 200") {
		t.Fatalf("read %q, %v: the old stop's drain closed the new connection", buf[:n], err)
	}
}

func TestImportedSelectionsSurviveOfflineStart(t *testing.T) {
	p := profile()
	if os.Getenv("OMIXORO_TEST_CORE_HOME") != "" {
		c := running(t, core.Config{Mode: "rule", Profile: p})
		groups, err := c.Groups(t.Context(), core.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if groups[0].Now != "Dead" {
			t.Fatalf("imported selection = %q", groups[0].Now)
		}
		return
	}
	home := filepath.Join(t.TempDir(), "core")
	if err := shared.ImportSelections(home, p, map[string]string{"Proxy": "Dead"}); err != nil {
		t.Fatal(err)
	}
	if err := shared.ImportSelections(home, p, map[string]string{"Proxy": "Local"}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing cache overwritten: %v", err)
	}
	info, err := os.Stat(filepath.Join(home, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("cache permissions = %o", info.Mode().Perm())
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestImportedSelectionsSurviveOfflineStart$")
	cmd.Env = append(os.Environ(), "OMIXORO_TEST_CORE_HOME="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("offline startup: %v\n%s", err, out)
	}
}

func TestImportSelectionsRejectsInvalidPairs(t *testing.T) {
	for _, selections := range []map[string]string{
		{"Missing": "Local"}, {"Proxy": "Missing"}, {"Auto": "Dead"},
	} {
		home := filepath.Join(t.TempDir(), "core")
		if err := shared.ImportSelections(home, profile(), selections); err == nil {
			t.Fatal("invalid selections accepted")
		}
		if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("invalid import created core home")
		}
	}
}

func TestHiddenPrimaryAgreesWithListedGroups(t *testing.T) {
	for _, tc := range []struct {
		configured, want string
		hiddenOnly       bool
	}{{"", "Visible", false}, {"Hidden", "Hidden", false}, {"Missing", "Visible", false}, {"", "Hidden", true}} {
		t.Run(tc.configured, func(t *testing.T) {
			cfg := core.Config{Mode: protocol.ModeGlobal, PrimaryGroup: tc.configured, Profile: core.Profile{
				Groups: []core.Group{
					{Name: "Hidden", Type: "select", Members: []string{"REJECT"}, Options: map[string]any{"hidden": true}},
					{Name: "Visible", Type: "select", Members: []string{"DIRECT"}},
				},
			}}
			if tc.hiddenOnly {
				cfg.Profile.Groups = cfg.Profile.Groups[:1]
			}
			c := running(t, cfg)
			global := tunnel.Proxies()[globalGroup].Adapter().(interface{ Now() string }).Now()
			groups, err := c.Groups(t.Context(), core.Config{})
			if err != nil {
				t.Fatal(err)
			}
			if global != tc.want || !slices.ContainsFunc(groups, func(g protocol.Group) bool { return g.Name == global }) {
				t.Fatalf("GLOBAL=%s, want %s; listed groups=%+v", global, tc.want, groups)
			}
		})
	}
}

func TestDNSDestination(t *testing.T) {
	var requests atomic.Int32
	provider := testdns.Serve(t, "127.0.0.1:0", "127.0.0.1")
	previousNetwork := shared.uplink
	shared.uplink = uplink.Network{Discover: func(context.Context) ([]uplink.Link, error) {
		return []uplink.Link{{Name: "lo", Addresses: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")}, DNS: []netip.AddrPort{provider}}}, nil
	}}
	t.Cleanup(func() { shared.uplink = previousNetwork })
	previous := defaultNameservers
	defaultNameservers = []string{serveDoH(t, func(context.Context, dns.Question) net.IP {
		requests.Add(1)
		return net.IPv4(192, 0, 2, 1)
	})}
	t.Cleanup(func() { defaultNameservers = previous })

	cfg := testConfig()
	// Delimiters in an owner's choice must remain part of the proxy name.
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "DNS & choice=1", Type: "direct"})
	cfg.DNSDestination = "DNS & choice=1"
	cfg.Profile.Groups[0].Members = []string{"Dead"}
	c := running(t, cfg)
	lookup := func(host string, wantSuccess bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		ips, err := resolver.LookupIPv4(ctx, host)
		if wantSuccess && (err != nil || !slices.Contains(ips, netip.MustParseAddr("192.0.2.1"))) {
			t.Fatalf("lookup %s = %v, %v", host, ips, err)
		}
		if !wantSuccess && err == nil {
			t.Fatalf("lookup %s unexpectedly succeeded: %v", host, ips)
		}
	}
	lookup("independent.example", true)
	cfg.DNSDestination = "Proxy"
	cfg.Profile.Groups[0].Members = []string{"Local"}
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	lookup("group.example", true)
	cfg.DNSDestination = ""
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	lookup("compatible.example", true)

	beforeExit := requests.Load()
	var exitCalls atomic.Int32
	exit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			exitCalls.Add(1)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer exit.Close()
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "Exit", Type: "http",
		Options: map[string]any{"server": "127.0.0.1", "port": exit.Listener.Addr().(*net.TCPAddr).Port, "dialer-proxy": "Proxy"}})
	cfg.ActiveExit = "Exit"
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	lookup("through-exit.example", false)
	if exitCalls.Load() == 0 || requests.Load() != beforeExit {
		t.Fatal("following the global route bypassed the configured exit")
	}
	cfg.DNSDestination = "Proxy"
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	lookup("explicit-primary.example", true)
	cfg.ActiveExit = ""

	cfg.DNSDestination = "Dead"
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if ips, err := resolver.LookupIPv4WithResolver(ctx, "bootstrap.example", resolver.ProxyServerHostResolver); err != nil || !slices.Contains(ips, netip.MustParseAddr("127.0.0.1")) {
		t.Fatalf("proxy bootstrap depended on application DNS destination: %v", err)
	}
	before := requests.Load()
	lookup("unreachable.example", false)
	if requests.Load() != before {
		t.Fatal("unreachable DNS destination fell back to the reachable primary")
	}
	for _, name := range []string{"Missing", "GLOBAL", "DIRECT"} {
		cfg.DNSDestination = name
		if err := c.Check(t.Context(), cfg); err == nil {
			t.Fatalf("check accepted unavailable DNS destination %q", name)
		}
		if err := c.Apply(t.Context(), cfg); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("apply %q = %v", name, err)
		}
	}
	lookup("still-unreachable.example", false)
	cfg.DNSDestination = "REJECT"
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	lookup("rejected-dns.example", false)
	if requests.Load() != before {
		t.Fatal("rejected DNS reached the configured resolver")
	}
	directErr := errors.New("direct dial attempted")
	transport := fetch.RoutedTransport(c.DialDownload, func(context.Context, string, string) (net.Conn, error) {
		return nil, directErr
	})
	t.Cleanup(transport.CloseIdleConnections)
	downloader := fetch.New(transport)
	for _, route := range []struct{ activeExit, dnsDestination string }{{"", "REJECT"}, {"REJECT", ""}} {
		cfg.Mode = protocol.ModeRule
		cfg.ActiveExit, cfg.DNSDestination = route.activeExit, route.dnsDestination
		if err := c.Apply(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		lookup("blocked-app.example", false)
		_, err := downloader.Get(t.Context(), fetch.Request{URL: "https://example.com/sub", AllowDirect: true})
		if !errors.Is(err, uplink.ErrDownloadRoute) {
			t.Fatalf("fallback without a rule evaluation for %+v: %v", route, err)
		}
		cfg.Mode = protocol.ModeGlobal
		if err := c.Apply(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		for _, attempt := range []struct {
			allowDirect bool
			want        error
		}{{false, fetch.ErrDirectRequired}, {true, directErr}} {
			_, err := downloader.Get(t.Context(), fetch.Request{URL: "https://example.com/sub", AllowDirect: attempt.allowDirect})
			if !errors.Is(err, attempt.want) {
				t.Fatalf("rejected route %+v, direct allowed %v: got %v, want %v", route, attempt.allowDirect, err, attempt.want)
			}
		}
		if _, err := c.DialDownload(t.Context(), "tcp", "127.0.0.1:443"); !errors.Is(err, uplink.ErrDownloadAddress) {
			t.Fatalf("rejected route %+v accepted a loopback download: %v", route, err)
		}
	}
	if requests.Load() != before {
		t.Fatal("blocked application DNS reached the configured resolver")
	}
	cfg.Mode = protocol.ModeRule
	cfg.ActiveExit = ""
	cfg.DNSDestination = ""
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	lookup("restored.example", true)
}

func TestColdProxyHostnameWithChainedExitDNS(t *testing.T) {
	provider := testdns.Serve(t, "127.0.0.1:0", "127.0.0.1")
	unreachable := testdns.Serve(t, "127.0.0.1:0", "192.0.2.1")
	var useUnreachable atomic.Bool
	previousNetwork, previousServers := shared.uplink, defaultNameservers
	shared.uplink = uplink.Network{Discover: func(context.Context) ([]uplink.Link, error) {
		server := provider
		if useUnreachable.Load() {
			server = unreachable
		}
		return []uplink.Link{{Name: "lo", Addresses: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")}, DNS: []netip.AddrPort{server}}}, nil
	}}
	defaultNameservers = []string{serveDoH(t, func(context.Context, dns.Question) net.IP {
		return net.IPv4(127, 0, 0, 1)
	})}
	t.Cleanup(func() { shared.uplink, defaultNameservers = previousNetwork, previousServers })

	entry := connectProxy(t, nil)
	exit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	defer exit.Close()
	destination := httptest.NewServer(http.NotFoundHandler())
	defer destination.Close()
	cfg := core.Config{Mode: protocol.ModeRule, ActiveExit: "Exit", Profile: core.Profile{
		Proxies: []core.Proxy{
			{Name: "Entry", Type: "http", Options: map[string]any{"server": "127.0.0.1", "port": entry.Listener.Addr().(*net.TCPAddr).Port}},
			{Name: "Exit", Type: "http", Options: map[string]any{"server": "127.0.0.1", "port": exit.Listener.Addr().(*net.TCPAddr).Port, "dialer-proxy": "Proxy"}},
		},
		Groups: []core.Group{{Name: "Proxy", Type: "select", Members: []string{"Entry"}}},
	}}
	c := running(t, cfg)
	probe := func(name string) error {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		dial, err := c.PrepareProbe(ctx, name, destination.Listener.Addr().String())
		if err != nil {
			return err
		}
		conn, err := dial(ctx)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	if err := probe("Entry"); err != nil {
		t.Fatalf("IP entry with active exit: %v", err)
	}
	for _, selection := range []struct{ activeExit, dnsDestination, hostname string }{
		{"Exit", "", "automatic-entry.example"},
		{"", "Exit", "explicit-entry.example"},
	} {
		cfg.ActiveExit, cfg.DNSDestination = selection.activeExit, selection.dnsDestination
		cfg.Profile.Proxies[0].Options = map[string]any{"server": selection.hostname, "port": entry.Listener.Addr().(*net.TCPAddr).Port}
		if err := c.Apply(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		if err := probe("Entry"); err != nil {
			t.Errorf("%s: %s", selection.hostname, httpcause.ProbeFailure(err, "unknown"))
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		_, err := resolver.LookupIPv4(ctx, "application.example")
		cancel()
		if err == nil {
			t.Fatal("application DNS bypassed the exit")
		}
	}

	workingExit := connectProxy(t, nil)
	cfg.Profile.Proxies[0].Options = map[string]any{"server": "127.0.0.1", "port": entry.Listener.Addr().(*net.TCPAddr).Port}
	cfg.Profile.Proxies[1].Options = map[string]any{"server": "127.0.0.1", "port": workingExit.Listener.Addr().(*net.TCPAddr).Port, "dialer-proxy": "Proxy"}
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "Alternate", Type: "http",
		Options: map[string]any{"server": "alternate-entry.example", "port": entry.Listener.Addr().(*net.TCPAddr).Port}})
	cfg.Profile.Groups[0].Members = []string{"Entry", "Alternate"}
	useUnreachable.Store(true)
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if err := probe("Alternate"); err != nil {
		t.Fatalf("alternate entry needs the working DNS exit: %v", err)
	}
}

func TestMagicDNSStaysSeparateFromApplicationAndProviderDNS(t *testing.T) {
	magic := testdns.Serve(t, "127.0.0.1:0", "192.0.2.53")
	previousDNS, previousNetwork := tailscaleDNS, shared.uplink
	tailscaleDNS = magic.String()
	var providerCalls atomic.Int32
	shared.uplink = uplink.Network{Discover: func(context.Context) ([]uplink.Link, error) {
		providerCalls.Add(1)
		return nil, uplink.ErrUnavailable
	}}
	t.Cleanup(func() { tailscaleDNS, shared.uplink = previousDNS, previousNetwork })
	cfg := testConfig()
	cfg.DNSDestination = "Dead"
	running(t, cfg)
	for _, r := range []resolver.Resolver{resolver.DefaultResolver, resolver.ProxyServerHostResolver} {
		ips, err := r.LookupIPv4(t.Context(), "host.ts.net")
		if err != nil || !slices.Contains(ips, netip.MustParseAddr("192.0.2.53")) {
			t.Fatalf("MagicDNS lookup = %v, %v", ips, err)
		}
	}
	if providerCalls.Load() != 0 {
		t.Fatal("MagicDNS used provider DNS")
	}
}

func TestDownloadsBootstrapAHostnameProxyWithoutResolverRecursion(t *testing.T) {
	var providerCalls atomic.Int32
	provider := testdns.Serve(t, "127.0.0.1:0", "127.0.0.1")
	previousNetwork, previousNameservers := shared.uplink, defaultNameservers
	shared.uplink = uplink.Network{Discover: func(context.Context) ([]uplink.Link, error) {
		providerCalls.Add(1)
		return []uplink.Link{{Name: "lo", Addresses: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")}, DNS: []netip.AddrPort{provider}}}, nil
	}}
	t.Cleanup(func() { shared.uplink, defaultNameservers = previousNetwork, previousNameservers })
	var configuredQueries atomic.Int32
	var privateAnswer atomic.Bool
	defaultNameservers = []string{serveDoH(t, func(_ context.Context, query dns.Question) net.IP {
		configuredQueries.Add(1)
		if privateAnswer.Load() || query.Name == "proxy.example." {
			return net.IPv4(127, 0, 0, 1)
		}
		return net.IPv4(1, 1, 1, 1)
	})}
	proxy := connectProxy(t, map[string]string{"1.1.1.1": "127.0.0.1"})
	_, port, _ := net.SplitHostPort(proxy.Listener.Addr().String())
	portNumber, _ := strconv.Atoi(port)
	cfg := testConfig()
	cfg.DNSDestination = "Proxy"
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "Forward", Type: "http", Options: map[string]any{"server": "proxy.example", "port": portNumber}})
	cfg.Profile.Groups[0].Members = []string{"Forward"}
	cfg.Profile.Rules = []core.Rule{{Type: "MATCH", Target: "Proxy"}}
	c := running(t, cfg)
	var originCalls atomic.Int32
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		if r.TLS.ServerName != "example.com" {
			t.Error("download lost its TLS hostname")
		}
		io.WriteString(w, "subscription")
	}))
	defer origin.Close()
	_, targetPort, _ := net.SplitHostPort(origin.Listener.Addr().String())
	var directCalls atomic.Int32
	transport := fetch.RoutedTransport(c.DialDownload, func(ctx context.Context, network, address string) (net.Conn, error) {
		directCalls.Add(1)
		if want := net.JoinHostPort("1.1.1.1", targetPort); address != want {
			return nil, fmt.Errorf("fallback destination was %s, want %s", address, want)
		}
		return (&net.Dialer{}).DialContext(ctx, network, origin.Listener.Addr().String())
	})
	transport.TLSClientConfig.RootCAs = origin.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	downloader := fetch.New(transport)
	download := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		result, err := downloader.Get(ctx, fetch.Request{AllowDirect: true, URL: "https://example.com:" + targetPort + "/sub?token=private"})
		if err != nil {
			t.Fatal(err)
		}
		if string(result.Body) != "subscription" {
			t.Fatal("wrong download")
		}
	}
	download()
	if providerCalls.Load() == 0 || configuredQueries.Load() == 0 || directCalls.Load() != 0 {
		t.Fatalf("bootstrap/configured/direct calls = %d/%d/%d", providerCalls.Load(), configuredQueries.Load(), directCalls.Load())
	}
	for _, rule := range []core.Rule{
		{Type: "DOMAIN", Value: "example.com", Target: "REJECT"},
		{Type: "IP-CIDR", Value: "1.1.1.1/32", Target: "REJECT-DROP"},
	} {
		cfg.Profile.Rules = []core.Rule{rule, {Type: "MATCH", Target: "Proxy"}}
		if err := c.Apply(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		for _, allow := range []bool{false, true} {
			_, err := downloader.Get(t.Context(), fetch.Request{URL: "https://example.com:" + targetPort + "/sub", AllowDirect: allow})
			if err == nil || errors.Is(err, fetch.ErrDirectRequired) || originCalls.Load() != 1 || directCalls.Load() != 0 {
				t.Fatalf("%s with fallback permission %t: err=%v, origin=%d, fallback=%d", rule.Type, allow, err, originCalls.Load(), directCalls.Load())
			}
		}
	}
	cfg.Profile.Rules = []core.Rule{{Type: "MATCH", Target: "Proxy"}}
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	privateAnswer.Store(true)
	for _, address := range []string{"example.com:" + targetPort, "127.0.0.1:" + targetPort, "[::ffff:127.0.0.1]:" + targetPort, "10.0.0.1:443", "[::1]:443"} {
		if conn, err := c.DialDownload(t.Context(), "tcp", address); !errors.Is(err, uplink.ErrDownloadAddress) {
			if conn != nil {
				conn.Close()
			}
			t.Fatalf("private proxy target allowed: %s: %v", address, err)
		}
	}
	privateAnswer.Store(false)
	// A new config with a dead primary must recover only the daemon's download.
	cfg.DNSDestination = "Forward"
	cfg.Profile.Groups[0].Members = []string{"Dead"}
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	download()
	if directCalls.Load() != 1 {
		t.Fatalf("download did not recover: %d", directCalls.Load())
	}
	cfg.Profile.Groups[0].Members = []string{"Forward"}
	if err := c.Apply(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	download()
	if directCalls.Load() != 1 {
		t.Fatal("direct recovery remained sticky after the proxy recovered")
	}
}

func TestDownloadDirectRuleDialsTheResolvedDestination(t *testing.T) {
	previousHook, previousNameservers := dialer.DefaultSocketHook, defaultNameservers
	t.Cleanup(func() { dialer.DefaultSocketHook, defaultNameservers = previousHook, previousNameservers })
	defaultNameservers = []string{serveDoH(t, func(context.Context, dns.Question) net.IP {
		return net.IPv4(1, 1, 1, 1)
	})}
	directDial := errors.New("observed direct dial to the origin")
	dialer.DefaultSocketHook = func(_, address string, _ syscall.RawConn) error {
		if address == "1.1.1.1:443" {
			return directDial
		}
		return nil
	}
	cfg := testConfig()
	cfg.DNSDestination = "Local"
	cfg.Profile.Groups[0].Members = []string{"Dead"}
	cfg.Profile.Rules = []core.Rule{
		{Type: "DOMAIN", Value: "example.com", Target: "DIRECT"},
		{Type: "MATCH", Target: "REJECT"},
	}
	c := running(t, cfg)
	fallback := errors.New("unexpected direct fallback")
	transport := fetch.RoutedTransport(c.DialDownload, func(context.Context, string, string) (net.Conn, error) {
		return nil, fallback
	})
	for _, allow := range []bool{false, true} {
		_, err := fetch.New(transport).Get(t.Context(), fetch.Request{URL: "https://example.com/sub", AllowDirect: allow})
		if !errors.Is(err, directDial) {
			t.Fatalf("DIRECT with fallback permission %t: %v", allow, err)
		}
	}
}

func connectProxy(t *testing.T, hosts map[string]string) *httptest.Server {
	t.Helper()
	var (
		mu     sync.Mutex
		active sync.WaitGroup
	)
	connections := map[net.Conn]struct{}{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		address := r.Host
		host, port, _ := net.SplitHostPort(address)
		if ip := hosts[host]; ip != "" {
			address = net.JoinHostPort(ip, port)
		}
		upstream, err := (&net.Dialer{Timeout: time.Second}).DialContext(r.Context(), "tcp", address)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		client, buffer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			upstream.Close()
			return
		}
		mu.Lock()
		connections[client], connections[upstream] = struct{}{}, struct{}{}
		active.Add(1)
		mu.Unlock()
		defer func() {
			client.Close()
			upstream.Close()
			mu.Lock()
			delete(connections, client)
			delete(connections, upstream)
			mu.Unlock()
			active.Done()
		}()
		client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		done := make(chan struct{})
		go func() { io.Copy(upstream, buffer); upstream.Close(); close(done) }()
		io.Copy(client, upstream)
		client.Close()
		<-done
	}))
	t.Cleanup(func() {
		server.Close()
		mu.Lock()
		for conn := range connections {
			conn.Close()
		}
		mu.Unlock()
		active.Wait()
	})
	return server
}

func TestDNSAuthenticationAndHTTPFailuresDoNotEnableProviderRecovery(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(fmt.Sprintf("TLS=%v", secure), func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
			server.Config.ErrorLog = slog.NewLogLogger(slog.NewTextHandler(io.Discard, nil), slog.LevelError)
			if secure {
				server.StartTLS()
			} else {
				server.Start()
			}
			defer server.Close()
			previousNetwork, previousServers := shared.uplink, defaultNameservers
			var providerCalls atomic.Int32
			shared.uplink = uplink.Network{Discover: func(context.Context) ([]uplink.Link, error) {
				providerCalls.Add(1)
				return nil, errors.New("provider must not be used")
			}}
			defaultNameservers = []string{"http://127.0.0.1:1/dns-query", server.URL + "/dns-query"}
			t.Cleanup(func() { shared.uplink, defaultNameservers = previousNetwork, previousServers })
			cfg := testConfig()
			cfg.DNSDestination = "Local"
			c := running(t, cfg)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if _, err := resolver.ProxyServerHostResolver.LookupIPv4(ctx, "proxy.example"); err == nil {
				t.Fatal("bootstrap accepted a DNS authentication failure")
			}
			var directCalls atomic.Int32
			transport := fetch.RoutedTransport(c.DialDownload, func(context.Context, string, string) (net.Conn, error) {
				directCalls.Add(1)
				return nil, errors.New("direct must not be used")
			})
			_, err := fetch.New(transport).Get(ctx, fetch.Request{URL: "https://example.com/sub?token=private"})
			if err == nil || providerCalls.Load() != 0 || directCalls.Load() != 0 {
				t.Fatalf("DNS auth/HTTP failure enabled recovery: %v %d/%d", err, providerCalls.Load(), directCalls.Load())
			}
		})
	}
}

func TestConcurrentBootstrapLookupsUseConfiguredDNS(t *testing.T) {
	previousNetwork, previousServers := shared.uplink, defaultNameservers
	var providers atomic.Int32
	shared.uplink = uplink.Network{Discover: func(context.Context) ([]uplink.Link, error) {
		providers.Add(1)
		return nil, uplink.ErrUnavailable
	}}
	t.Cleanup(func() { shared.uplink, defaultNameservers = previousNetwork, previousServers })
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	defaultNameservers = []string{serveDoH(t, func(ctx context.Context, _ dns.Question) net.IP {
		arrived <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return nil
		}
		return net.IPv4(192, 0, 2, 1)
	})}
	cfg := testConfig()
	cfg.DNSDestination = "Local"
	running(t, cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := resolver.ProxyServerHostResolver.LookupIPv4(ctx, "same.example"); results <- err }()
	}
	for range 2 {
		select {
		case <-arrived:
		case <-ctx.Done():
			once.Do(func() { close(release) })
			t.Fatal("concurrent request did not reach configured DNS")
		}
	}
	once.Do(func() { close(release) })
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if providers.Load() != 0 {
		t.Fatal("independent concurrent lookups used provider DNS")
	}
}

func TestDNSDeadlinePreservesEarlierAuthenticationFailure(t *testing.T) {
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer denied.Close()
	stalled := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body); <-r.Context().Done() }))
	defer stalled.Close()
	previousNetwork, previousServers := shared.uplink, defaultNameservers
	var providers atomic.Int32
	shared.uplink = uplink.Network{Discover: func(context.Context) ([]uplink.Link, error) { providers.Add(1); return nil, uplink.ErrUnavailable }}
	defaultNameservers = []string{denied.URL, stalled.URL}
	t.Cleanup(func() { shared.uplink, defaultNameservers = previousNetwork, previousServers })
	cfg := testConfig()
	cfg.DNSDestination = "Local"
	cfg.Profile.Proxies = append(cfg.Profile.Proxies, core.Proxy{Name: "Needs DNS", Type: "http", Options: map[string]any{
		"server": "proxy.example", "port": 443,
	}})
	c := running(t, cfg)
	var direct atomic.Int32
	transport := fetch.RoutedTransport(c.DialDownload, func(context.Context, string, string) (net.Conn, error) {
		direct.Add(1)
		return nil, errors.New("unexpected recovery")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, err := fetch.New(transport).Get(ctx, fetch.Request{URL: "https://example.com/sub"})
	if err == nil || direct.Load() != 0 || providers.Load() != 0 {
		t.Fatalf("DNS deadline allowed recovery after HTTP rejection: %v, %d/%d", err, direct.Load(), providers.Load())
	}
	_, err = c.PrepareProbe(ctx, "Needs DNS", "192.0.2.1:443")
	if err == nil || httpcause.ProbeFailure(err, "unknown failure") != "proxy DNS: HTTP 401, deadline exceeded" || providers.Load() != 0 {
		t.Fatalf("probe DNS lost an endpoint's authentication failure: %v, uplink calls %d", err, providers.Load())
	}
}

func TestSubRulesRouteThroughTheCore(t *testing.T) {
	cfg := testConfig()
	cfg.Profile.SubRules = map[string][]core.Rule{"blocked": {{Type: "DOMAIN", Value: "blocked.example", Target: "REJECT"}}}
	cfg.Profile.Rules = []core.Rule{
		{Type: "SUB-RULE", Value: "(NETWORK,tcp)", Target: "blocked"},
		{Type: "MATCH", Target: "REJECT"},
	}
	c := running(t, cfg)
	conn, err := c.DialContext(t.Context(), "tcp", "blocked.example:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("sub-rule rejection: %v", err)
	}
	cfg.Profile.SubRules["blocked"] = []core.Rule{{Type: "SUB-RULE", Value: "(NETWORK,tcp)", Target: "blocked"}}
	if err := c.Check(t.Context(), cfg); err == nil {
		t.Fatal("circular sub-rule accepted")
	}
}

func TestCatastrophicRuleRegexIsBounded(t *testing.T) {
	cfg := testConfig()
	cfg.Profile.Rules = []core.Rule{
		{Type: "DOMAIN-REGEX", Value: "^(a+)+$", Target: "DIRECT"},
		{Type: "MATCH", Target: "REJECT"},
	}
	c := running(t, cfg)
	start := time.Now()
	conn, err := c.DialContext(t.Context(), "tcp", strings.Repeat("a", 50)+"!:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("fallback rejection: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("regex exceeded its matching budget")
	}
}

func TestBacktrackingOnlyRegexSyntaxIsRefused(t *testing.T) {
	for _, rule := range []core.Rule{
		{Type: "DOMAIN-REGEX", Value: "(?=example)", Target: "DIRECT"},
		{Type: "AND", Value: "((DOMAIN-REGEX,(?=example)),(NETWORK,tcp))", Target: "DIRECT"},
	} {
		cfg := testConfig()
		cfg.Profile.Rules = []core.Rule{rule}
		if err := shared.Check(t.Context(), cfg); err == nil {
			t.Fatalf("accepted backtracking-only syntax: %+v", rule)
		}
	}
}
