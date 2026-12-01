package daemon_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/readeem/omihomo/internal/client"
	"github.com/readeem/omihomo/internal/core"
	"github.com/readeem/omihomo/internal/core/fakecore"
	"github.com/readeem/omihomo/internal/daemon"
	"github.com/readeem/omihomo/internal/protocol"
)

type harness struct {
	socket   string
	stateDir string
	core     *fakecore.Core
	coreIf   core.Core
	clock    *clock
	opts     []daemon.ConfigOpt
	done     chan error
	cancel   context.CancelFunc
}

// serve runs a daemon on a fresh socket with the given owner uid, or no
// owner file at all when ownerUID is negative.
func serve(t *testing.T, ownerUID int, opts ...daemon.ConfigOpt) *harness {
	t.Helper()
	return serveCore(t, ownerUID, fakecore.New(), opts...)
}

// serveCore is serve with a core of the caller's choosing.
func serveCore(t *testing.T, ownerUID int, c core.Core, opts ...daemon.ConfigOpt) *harness {
	t.Helper()
	dir, err := os.MkdirTemp("", "omihomo-test-") // short: socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ownerFile := filepath.Join(dir, "owner")
	if ownerUID >= 0 {
		if err := os.WriteFile(ownerFile, []byte(fmt.Sprintf("%d\n", ownerUID)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := &harness{socket: filepath.Join(dir, "s"), stateDir: filepath.Join(dir, "state"), coreIf: c, clock: newClock()}
	h.core, _ = c.(*fakecore.Core)
	h.opts = append([]daemon.ConfigOpt{
		daemon.WithOwnerFile(ownerFile),
		daemon.WithStateDir(h.stateDir),
		daemon.WithVersion("test"),
		daemon.WithTick(10 * time.Millisecond),
		daemon.WithTailscaleProbe(func() bool { return true }),
		daemon.WithLogger(discardLogger()),
		daemon.WithClock(h.clock.Now),
	}, opts...)
	h.start(t)
	t.Cleanup(func() { h.shutdown(t) })
	return h
}

func (h *harness) start(t *testing.T) {
	t.Helper()
	l, err := net.Listen("unix", h.socket)
	if err != nil {
		t.Fatal(err)
	}
	d, err := daemon.New(h.coreIf, h.opts...)
	if err != nil {
		l.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel, h.done = cancel, make(chan error, 1)
	go func() { h.done <- d.Run(ctx, l) }()
}

func (h *harness) shutdown(t *testing.T) {
	t.Helper()
	if h.cancel == nil {
		return
	}
	h.cancel()
	h.cancel = nil
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Error("daemon did not shut down")
	}
}

// restart stops the daemon and starts another on the same state and core,
// as a reboot would.
func (h *harness) restart(t *testing.T) {
	t.Helper()
	h.shutdown(t)
	os.Remove(h.socket)
	h.start(t)
}

func (h *harness) dial(t *testing.T) *client.Client {
	t.Helper()
	c, err := client.Dial(context.Background(), h.socket)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func call[T any](t *testing.T, c *client.Client, op string, args any) T {
	t.Helper()
	var out T
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Call(ctx, op, args, &out); err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return out
}

func callErr(t *testing.T, c *client.Client, op string, args any) *protocol.Error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := c.Call(ctx, op, args, nil)
	var perr *protocol.Error
	if !errors.As(err, &perr) {
		t.Fatalf("%s: want a protocol error, got %v", op, err)
	}
	return perr
}

// owned is settings.apply's args for s, in rule mode unless s names one, and
// rules.
func owned(s protocol.Settings, rules ...protocol.RuleEntry) protocol.ApplyArgs {
	if s.Mode == "" {
		s.Mode = protocol.ModeRule
	}
	return protocol.ApplyArgs{Settings: s, Rules: rules}
}

func next(t *testing.T, c *client.Client, stream string) json.RawMessage {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				t.Fatalf("connection closed waiting for %s", stream)
			}
			if ev.Stream == stream {
				return ev.Data
			}
		case <-deadline:
			t.Fatalf("no %s event", stream)
		}
	}
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestOwnerIsGreeted(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	if c.Hello.Protocol != protocol.Version || c.Hello.Version != "test" {
		t.Fatalf("hello = %+v", c.Hello)
	}
	if st := call[protocol.Status](t, c, protocol.OpStatus, nil); st.State != protocol.StateStopped {
		t.Fatalf("state = %q", st.State)
	}
}

func TestAnyoneElseIsRefused(t *testing.T) {
	cases := map[string]func(t *testing.T) *harness{
		"another uid owns it": func(t *testing.T) *harness { return serve(t, os.Getuid()+1) },
		"nobody claimed it":   func(t *testing.T) *harness { return serve(t, -1) },
		"the owner file is writable by others": func(t *testing.T) *harness {
			h := serve(t, os.Getuid())
			os.Chmod(filepath.Join(filepath.Dir(h.socket), "owner"), 0o666)
			return h
		},
		"the owner file is a symlink": func(t *testing.T) *harness {
			h := serve(t, -1)
			dir := filepath.Dir(h.socket)
			os.WriteFile(filepath.Join(dir, "real"), []byte(fmt.Sprint(os.Getuid())), 0o600)
			os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "owner"))
			return h
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			h := setup(t)
			_, err := client.Dial(context.Background(), h.socket)
			var perr *protocol.Error
			if !errors.As(err, &perr) || perr.Code != protocol.CodeForbidden {
				t.Fatalf("dial = %v, want forbidden", err)
			}

			// The refusal is the only line, and nothing a refused peer sends
			// gets an answer.
			conn, err := net.Dial("unix", h.socket)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			fmt.Fprintln(conn, `{"id":1,"op":"start"}`)
			conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			all, _ := io.ReadAll(conn)
			lines := strings.Split(strings.TrimSpace(string(all)), "\n")
			if len(lines) != 1 || !strings.Contains(lines[0], `"type":"refused"`) {
				t.Fatalf("refused peer read %q", all)
			}
			if _, running := h.core.Config(); running {
				t.Fatal("a refused peer started the core")
			}
		})
	}
}

func TestStartStop(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	if err := callErr(t, c, protocol.OpGroups, nil); err.Code != protocol.CodeNotRunning {
		t.Fatalf("groups while stopped = %v", err)
	}
	st := call[protocol.Status](t, c, protocol.OpStart, nil)
	if st.State != protocol.StateOn || st.StartedAt == 0 {
		t.Fatalf("after start: %+v", st)
	}
	if again := call[protocol.Status](t, c, protocol.OpStart, nil); again.StartedAt != st.StartedAt {
		t.Fatal("a second start restarted the core")
	}
	st = call[protocol.Status](t, c, protocol.OpStop, nil)
	if st.State != protocol.StateStopped || st.StartedAt != 0 {
		t.Fatalf("after stop: %+v", st)
	}
	if _, running := h.core.Config(); running {
		t.Fatal("core still running")
	}
}

func TestFailedStartReportsWhy(t *testing.T) {
	h := serve(t, os.Getuid())
	h.core.FailApply(errors.New("tun device busy"))
	c := h.dial(t)
	if err := callErr(t, c, protocol.OpStart, nil); err.Code != protocol.CodeCore {
		t.Fatalf("start = %v", err)
	}
	st := call[protocol.Status](t, c, protocol.OpStatus, nil)
	if st.State != protocol.StateStopped || st.Detail != "tun device busy" {
		t.Fatalf("status = %+v", st)
	}
}

func TestSettings(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)

	st := call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{Mode: "global", TUN: true}))
	if st.Mode != "global" || !st.TUN {
		t.Fatalf("stopped settings: %+v", st)
	}
	call[protocol.Status](t, c, protocol.OpStart, nil)
	if cfg, _ := h.core.Config(); cfg.Mode != "global" || !cfg.TUN {
		t.Fatalf("core started on %+v", cfg)
	}

	live := owned(protocol.Settings{Mode: "global", TUN: true, TUNRedirect: true, PrimaryGroup: "Proxy"})
	call[protocol.Status](t, c, protocol.OpApply, live)
	if cfg, _ := h.core.Config(); !cfg.TUNRedirect || cfg.Mode != "global" || cfg.PrimaryGroup != "Proxy" {
		t.Fatalf("live change applied %+v", cfg)
	}

	for name, args := range map[string]protocol.ApplyArgs{
		"no mode": {},
		"mode":    owned(protocol.Settings{Mode: "tunnel"}),
		"group":   owned(protocol.Settings{PrimaryGroup: "bad\nname"}),
	} {
		if err := callErr(t, c, protocol.OpApply, args); err.Code != protocol.CodeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := callErr(t, c, protocol.OpApply, json.RawMessage(`{"settings":{"mode":"rule","autostart":true}}`)); err.Code != protocol.CodeBadRequest {
		t.Errorf("an unknown setting = %v", err)
	}

	// A change the core refuses changes nothing.
	h.core.FailApply(errors.New("bad config"))
	if err := callErr(t, c, protocol.OpApply, owned(protocol.Settings{Mode: "direct"})); err.Code != protocol.CodeCore {
		t.Fatalf("refused apply = %v", err)
	}
	if st := call[protocol.Status](t, c, protocol.OpStatus, nil); st.Mode != "global" {
		t.Fatalf("mode after a refused change = %q", st.Mode)
	}

	// Applying what already runs leaves the core alone, refusing or not.
	call[protocol.Status](t, c, protocol.OpApply, live)
}

func TestAChangeThatCannotBeSavedDoesNotRun(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only directory")
	}
	h := serve(t, os.Getuid())
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)

	if err := os.Chmod(h.stateDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(h.stateDir, 0o700) })
	if err := callErr(t, c, protocol.OpApply, owned(protocol.Settings{TUN: true})); err.Code != protocol.CodeInternal {
		t.Fatalf("unsaved change = %v", err)
	}
	if cfg, running := h.core.Config(); !running || cfg.TUN {
		t.Fatalf("core runs %+v (running %v) after a change that was not saved", cfg, running)
	}
}

func TestTailscaleNeedsTailscaledToTurnOn(t *testing.T) {
	var present atomic.Bool
	h := serve(t, os.Getuid(), daemon.WithTailscaleProbe(present.Load))
	c := h.dial(t)
	if err := callErr(t, c, protocol.OpApply, owned(protocol.Settings{Tailscale: true})); err.Code != protocol.CodeConflict {
		t.Fatalf("tailscale on = %v", err)
	}
	present.Store(true)
	call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{Tailscale: true}))

	// Settings that keep it on still apply once tailscaled is gone.
	present.Store(false)
	rule := protocol.RuleEntry{Type: "DOMAIN", Value: "a.example", Target: "DIRECT"}
	call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{Tailscale: true}, rule))
}

func TestGroups(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)

	groups := call[protocol.GroupList](t, c, protocol.OpGroups, nil)
	if len(groups.Groups) != 2 || groups.Groups[0].Now != "Tokyo" {
		t.Fatalf("groups = %+v", groups)
	}
	g := call[protocol.Group](t, c, protocol.OpSelect, protocol.SelectArgs{Group: "Proxy", Proxy: "Amsterdam"})
	if g.Now != "Amsterdam" {
		t.Fatalf("selected %q", g.Now)
	}
	for _, args := range []protocol.SelectArgs{{Group: "Proxy", Proxy: "Mars"}, {Group: "Auto", Proxy: "Tokyo"}} {
		if err := callErr(t, c, protocol.OpSelect, args); err.Code != protocol.CodeNotFound {
			t.Errorf("select %+v = %v", args, err)
		}
	}

	delays := call[protocol.DelayResult](t, c, protocol.OpDelayTest, protocol.DelayArgs{Group: "Auto"})
	if len(delays.Delays) != 3 || delays.Delays["Tokyo"] != 120 || delays.Delays["Frankfurt"] != 0 || delays.Failures["Frankfurt"] != "IPv4: EOF\nIPv6: HTTP 502" {
		t.Fatalf("delays = %+v", delays)
	}
	one := call[protocol.DelayResult](t, c, protocol.OpDelayTest, protocol.DelayArgs{Group: "Proxy", Proxies: []string{"DIRECT"}})
	if len(one.Delays) != 1 || one.Delays["DIRECT"] != 3 {
		t.Fatalf("single delay = %+v", one)
	}
	remaining := call[protocol.DelayResult](t, c, protocol.OpDelayTest, protocol.DelayArgs{Group: "Auto", Except: "Tokyo"})
	if _, included := remaining.Delays["Tokyo"]; included || len(remaining.Delays) != 2 {
		t.Fatalf("delay excluding Tokyo = %+v", remaining)
	}
}

type stalledDelayCore struct {
	*fakecore.Core
	started  chan struct{}
	finished chan struct{}
}

func (c stalledDelayCore) TestDelay(ctx context.Context, group string, proxies []string, except string) (protocol.DelayResult, error) {
	close(c.started)
	<-ctx.Done()
	if c.finished != nil {
		close(c.finished)
	}
	return protocol.DelayResult{}, ctx.Err()
}

func TestDisconnectCancelsAnActiveDelayBatch(t *testing.T) {
	engine := stalledDelayCore{Core: fakecore.New(), started: make(chan struct{}), finished: make(chan struct{})}
	h := serveCore(t, os.Getuid(), engine)
	conn, _ := raw(t, h)
	fmt.Fprintln(conn, `{"id":1,"op":"delay.test","args":{"group":"Proxy"}}`)
	select {
	case <-engine.started:
	case <-time.After(time.Second):
		t.Fatal("delay batch did not start")
	}
	conn.Close()
	select {
	case <-engine.finished:
	case <-time.After(time.Second):
		t.Fatal("delay batch survived its client")
	}
}

func TestCancelDelayLeavesControlAvailable(t *testing.T) {
	engine := stalledDelayCore{Core: fakecore.New(), started: make(chan struct{})}
	h := serveCore(t, os.Getuid(), engine)
	checkCanceledProbe(t, h, `{"id":1,"op":"delay.test","args":{"group":"Proxy"}}`, engine.started)
}

func TestCancelEgressLeavesControlAvailable(t *testing.T) {
	started := make(chan struct{})
	trace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	t.Cleanup(trace.Close)
	h := serve(t, os.Getuid(), daemon.WithEgressURLs(trace.URL, ""))
	checkCanceledProbe(t, h, `{"id":1,"op":"egress.check","args":{"group":"Proxy","proxy":"Tokyo"}}`, started)
}

func checkCanceledProbe(t *testing.T, h *harness, request string, started <-chan struct{}) {
	t.Helper()
	call[protocol.Status](t, h.dial(t), protocol.OpStart, nil)
	conn, replies := raw(t, h)
	fmt.Fprintln(conn, request)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}
	fmt.Fprintln(conn, `{"id":2,"op":"stop"}`)
	if !replies.Scan() || !strings.Contains(replies.Text(), `"state":"stopped"`) {
		t.Fatalf("stop while the probe was running: %s", replies.Text())
	}

	fmt.Fprintln(conn, `{"id":3,"op":"probe.cancel","args":{"id":1}}`)
	for range 2 {
		if !replies.Scan() {
			t.Fatal("no reply to the canceled test")
		}
		var reply protocol.Envelope
		if err := protocol.Decode(replies.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		switch reply.ID {
		case 1:
			if reply.Error == nil || !strings.Contains(reply.Error.Message, "context canceled") {
				t.Fatalf("probe reply: %s", replies.Text())
			}
		case 3:
			if reply.Error != nil {
				t.Fatalf("probe cancellation reply: %s", replies.Text())
			}
		default:
			t.Fatalf("unexpected reply: %s", replies.Text())
		}
	}
}

func TestRulesAndConnections(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	if rules := call[protocol.RuleList](t, c, protocol.OpRules, nil); len(rules.Rules) != 0 {
		t.Fatalf("rules while stopped = %+v", rules)
	}
	call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{}, protocol.RuleEntry{Type: "MATCH", Target: "DIRECT"}))
	call[protocol.Status](t, c, protocol.OpStart, nil)
	if rules := call[protocol.RuleList](t, c, protocol.OpRules, nil); len(rules.Rules) != 1 {
		t.Fatalf("rules = %+v", rules)
	}

	conns := call[protocol.Connections](t, c, protocol.OpConnections, nil)
	if len(conns.Connections) != 2 || conns.DownloadTotal != 48900 {
		t.Fatalf("connections = %+v", conns)
	}
	for _, bad := range []protocol.CloseArgs{{}, {IDs: []string{"c1"}, All: true}, {IDs: []string{""}}} {
		if err := callErr(t, c, protocol.OpCloseConnections, bad); err.Code != protocol.CodeInvalid {
			t.Errorf("close %+v = %v", bad, err)
		}
	}
	call[protocol.Empty](t, c, protocol.OpCloseConnections, protocol.CloseArgs{IDs: []string{"c1", "gone"}})
	if conns := call[protocol.Connections](t, c, protocol.OpConnections, nil); len(conns.Connections) != 1 {
		t.Fatalf("after closing c1: %+v", conns)
	}
	before := call[protocol.ConnectionHistory](t, c, protocol.OpConnectionHistory, nil)
	call[protocol.Empty](t, c, protocol.OpClearConnectionLog, nil)
	conns = call[protocol.Connections](t, c, protocol.OpConnections, nil)
	if conns.Open != 1 || conns.Summary.Closed != 0 || conns.Summary.Blocked != 0 || conns.Summary.ClearedAt <= before.Revision {
		t.Fatalf("after clearing the log: %+v", conns)
	}
	if page := call[protocol.ConnectionHistory](t, c, protocol.OpConnectionHistory, protocol.ConnectionHistoryArgs{Since: &before.Revision}); !page.Reset {
		t.Fatalf("history since before clearing = %+v", page)
	}
	if page := call[protocol.ConnectionHistory](t, c, protocol.OpConnectionHistory, protocol.ConnectionHistoryArgs{Session: before.Session, Before: 2, ClearedAt: before.ClearedAt}); !page.Reset || len(page.Rows) != 0 {
		t.Fatalf("history cursor from before clearing = %+v", page)
	}
	if page := call[protocol.ConnectionHistory](t, c, protocol.OpConnectionHistory, nil); len(page.Rows) != 0 {
		t.Fatalf("cleared history = %+v", page)
	}
	call[protocol.Empty](t, c, protocol.OpCloseConnections, protocol.CloseArgs{All: true})
	if conns := call[protocol.Connections](t, c, protocol.OpConnections, nil); len(conns.Connections) != 0 {
		t.Fatalf("after closing all: %+v", conns)
	}
	if page := call[protocol.ConnectionHistory](t, c, protocol.OpConnectionHistory, protocol.ConnectionHistoryArgs{Session: before.Session, Before: 2, ClearedAt: conns.Summary.ClearedAt}); page.Reset || len(page.Rows) != 1 || page.Rows[0].Process != "unknown" {
		t.Fatalf("history cursor after clearing = %+v", page)
	}
}

func TestEgress(t *testing.T) {
	trace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "fl=1\nip=203.0.113.7\nloc=NL\n")
	}))
	defer trace.Close()
	h := serve(t, os.Getuid(), daemon.WithEgressURLs(trace.URL, ""))
	c := h.dial(t)
	if err := callErr(t, c, protocol.OpEgress, nil); err.Code != protocol.CodeNotRunning {
		t.Fatalf("egress while stopped = %v", err)
	}
	call[protocol.Status](t, c, protocol.OpStart, nil)
	eg := call[protocol.Egress](t, c, protocol.OpEgress, nil)
	if eg.IP != "203.0.113.7" || eg.Latency <= 0 {
		t.Fatalf("egress = %+v", eg)
	}
}

func TestEgressReportsBothFamiliesAndPrefersIPv4(t *testing.T) {
	ipv4 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ip=203.0.113.7")
	}))
	defer ipv4.Close()
	ipv6 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ip=2001:db8:1234:abcd:5678:ef01:2345:6789")
	}))
	defer ipv6.Close()
	h := serve(t, os.Getuid(), daemon.WithEgressURLs(ipv4.URL, ipv6.URL))
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)
	args := protocol.EgressArgs{Group: "Proxy", Proxy: "Tokyo"}
	eg := call[protocol.Egress](t, c, protocol.OpEgress, args)
	if eg.IP != "203.0.113.7" || eg.IPv6 != "2001:db8:1234:abcd:5678:ef01:2345:6789" || eg.Latency <= 0 {
		t.Fatalf("dual-stack egress = %+v", eg)
	}
	ipv4.Close()
	eg = call[protocol.Egress](t, c, protocol.OpEgress, args)
	if eg.IP != "2001:db8:1234:abcd:5678:ef01:2345:6789" || eg.Latency <= 0 {
		t.Fatalf("IPv6-only egress = %+v", eg)
	}
}

type egressCore struct {
	*fakecore.Core
	routes map[string]string
}

func (c *egressCore) PrepareProbe(_ context.Context, proxy, _ string) (func(context.Context) (net.Conn, error), error) {
	return func(ctx context.Context) (net.Conn, error) {
		if address, ok := c.routes[proxy]; ok {
			return (&net.Dialer{}).DialContext(ctx, "tcp", address)
		}
		return nil, core.ErrNotFound
	}, nil
}

func TestGlobalEgressKeepsTheHopMeasurementIndependent(t *testing.T) {
	trace := func(ip string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintln(w, "ip="+ip)
		}))
	}
	hop, exit := trace("203.0.113.7"), trace("203.0.113.8")
	defer hop.Close()
	defer exit.Close()
	engine := &egressCore{Core: fakecore.New(), routes: map[string]string{
		"Tokyo": hop.Listener.Addr().String(), "GLOBAL": exit.Listener.Addr().String(),
	}}
	h := serveCore(t, os.Getuid(), engine, daemon.WithEgressURLs(hop.URL, ""))
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)
	args := protocol.EgressArgs{Global: true, Group: "Proxy", Proxy: "Tokyo"}
	got := call[protocol.Egress](t, c, protocol.OpEgress, args)
	if got.IP != "203.0.113.8" || got.Hop == nil || got.Hop.IP != "203.0.113.7" {
		t.Fatalf("egress = %+v, hop = %+v", got, got.Hop)
	}
	exit.Close()
	got = call[protocol.Egress](t, c, protocol.OpEgress, args)
	if got.IP != "" || got.Failure != "IPv4: connection refused" || got.Hop == nil || got.Hop.IP != "203.0.113.7" {
		t.Fatalf("egress with failed exit = %+v, hop = %+v", got, got.Hop)
	}
}

func TestUnknownOpsAreNamed(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	if err := callErr(t, c, "reboot", nil); err.Code != protocol.CodeUnknownOp {
		t.Errorf("unknown op = %v", err)
	}
}

func TestStateStreams(t *testing.T) {
	h := serve(t, os.Getuid())
	watcher := h.dial(t)
	call[protocol.Empty](t, watcher, protocol.OpSubscribe, protocol.StreamsArgs{Streams: []string{"status", "groups"}})

	// The current value arrives with the subscription.
	var st protocol.Status
	json.Unmarshal(next(t, watcher, "status"), &st)
	if st.State != protocol.StateStopped {
		t.Fatalf("initial status = %+v", st)
	}
	next(t, watcher, "groups")

	// Changes another client makes reach the watcher.
	actor := h.dial(t)
	call[protocol.Status](t, actor, protocol.OpStart, nil)
	for st.State != protocol.StateOn {
		json.Unmarshal(next(t, watcher, "status"), &st)
	}
	call[protocol.Group](t, actor, protocol.OpSelect, protocol.SelectArgs{Group: "Proxy", Proxy: "DIRECT"})
	for {
		var groups protocol.GroupList
		json.Unmarshal(next(t, watcher, "groups"), &groups)
		if len(groups.Groups) > 0 && groups.Groups[0].Now == "DIRECT" {
			break
		}
	}

	call[protocol.Empty](t, watcher, protocol.OpUnsubscribe, protocol.StreamsArgs{Streams: []string{"status"}})
	if err := callErr(t, watcher, protocol.OpSubscribe, protocol.StreamsArgs{Streams: []string{"weather"}}); err.Code != protocol.CodeInvalid {
		t.Fatalf("unknown stream = %v", err)
	}
}

func TestPeriodicStreams(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)
	call[protocol.Empty](t, c, protocol.OpSubscribe, protocol.StreamsArgs{Streams: []string{"traffic", "connections"}})
	var tr protocol.Traffic
	json.Unmarshal(next(t, c, "traffic"), &tr)
	if tr.Down != 65536 {
		t.Fatalf("traffic = %+v", tr)
	}
	var conns protocol.Connections
	json.Unmarshal(next(t, c, "connections"), &conns)
	if len(conns.Connections) != 2 {
		t.Fatalf("connections = %+v", conns)
	}
}

// raw talks to the daemon line by line, for what a well-behaved client
// never sends.
func raw(t *testing.T, h *harness) (net.Conn, *bufio.Scanner) {
	t.Helper()
	conn, err := net.Dial("unix", h.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	s := protocol.NewScanner(conn)
	if !s.Scan() || !strings.Contains(s.Text(), `"type":"hello"`) {
		t.Fatalf("no hello: %q", s.Text())
	}
	return conn, s
}

func TestMalformedRequests(t *testing.T) {
	h := serve(t, os.Getuid())
	conn, s := raw(t, h)
	for _, tc := range []struct {
		line string
		id   uint64
	}{
		{`not json`, 0},
		{`{"op":"status"}`, 0},
		{`{"id":"5","op":"status"}`, 0},
		{`{"id":1,"op":"start"}}`, 0},
		{`{"id":1,"op":"start"}]`, 0},
		{`{"id":1,"op":"start"} {"id":2,"op":"start"}`, 0},
		{`{"id":1,"op":"start"} 7`, 0},
		{`{"id":73,"op":"status","extra":true}`, 73},
		{`{"extra":true,"id":74,"op":"status"}`, 74},
		{`{"id":75,"op":5}`, 75},
		{`{"id":2,"op":"settings.apply","args":{"x":1}}`, 2},
		{`{"id":3,"op":"settings.apply","args":[]}`, 3},
		{`{"id":4,"op":"status","args":{"verbose":1}}`, 4},
	} {
		fmt.Fprintln(conn, tc.line)
		if !s.Scan() {
			t.Fatalf("%s: no reply", tc.line)
		}
		var env protocol.Envelope
		json.Unmarshal(s.Bytes(), &env)
		if env.Type != protocol.TypeReply || env.ID != tc.id || env.Error == nil || env.Error.Code != protocol.CodeBadRequest {
			t.Errorf("%s: reply %s, want bad_request for id %d", tc.line, s.Text(), tc.id)
		}
	}
	if _, running := h.core.Config(); running {
		t.Fatal("a malformed start ran")
	}

	// A line past the limit ends the session.
	conn.Write([]byte(strings.Repeat("x", protocol.MaxLine+10) + "\n"))
	if s.Scan() {
		t.Fatalf("oversized line got %q", s.Text())
	}
}

// hugeGroups is the fake core with a group list too large for one message.
type hugeGroups struct{ *fakecore.Core }

func (c hugeGroups) Groups(ctx context.Context, cfg core.Config) ([]protocol.Group, error) {
	if _, err := c.Core.Groups(ctx, core.Config{}); err != nil {
		return nil, err
	}
	g := protocol.Group{Name: "Huge", Type: "select", Selectable: true}
	for i := range 5000 {
		g.Members = append(g.Members, protocol.Proxy{Name: fmt.Sprintf("%04d-%s", i, strings.Repeat("x", 230))})
	}
	g.Now = g.Members[0].Name
	return []protocol.Group{g}, nil
}

func TestOversizedResultsFailOnlyTheirCall(t *testing.T) {
	h := serveCore(t, os.Getuid(), hugeGroups{fakecore.New()})
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)

	if err := callErr(t, c, protocol.OpGroups, nil); err.Code != protocol.CodeTooLarge {
		t.Fatalf("groups.list = %v, want too_large", err)
	}
	if st := call[protocol.Status](t, c, protocol.OpStatus, nil); st.State != protocol.StateOn {
		t.Fatalf("status after an oversized reply: %+v", st)
	}

	call[protocol.Empty](t, c, protocol.OpSubscribe, protocol.StreamsArgs{Streams: []string{protocol.StreamGroups}})
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				t.Fatal("connection closed by an oversized event")
			}
			if ev.Stream != protocol.StreamGroups {
				continue
			}
			if ev.Error == nil || ev.Error.Code != protocol.CodeTooLarge || len(ev.Data) != 0 {
				t.Fatalf("groups event = %+v, want a too_large error", ev)
			}
			return
		case <-deadline:
			t.Fatal("no groups event")
		}
	}
}

func TestAClientThatStopsSendingStillGetsItsReplies(t *testing.T) {
	h := serve(t, os.Getuid())
	conn, s := raw(t, h)
	fmt.Fprintln(conn, `{"id":1,"op":"start"}`)
	fmt.Fprintln(conn, `{"id":2,"op":"rules.list"}`)
	conn.(*net.UnixConn).CloseWrite()
	got := map[uint64]bool{}
	for s.Scan() {
		var env protocol.Envelope
		json.Unmarshal(s.Bytes(), &env)
		if env.Error != nil {
			t.Fatalf("reply %s", s.Text())
		}
		got[env.ID] = true
	}
	if !got[1] || !got[2] {
		t.Fatalf("replies %v", got)
	}
}

func TestACancelledCallIsNeverSent(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Call(ctx, protocol.OpStart, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled start = %v", err)
	}
	call[protocol.Status](t, c, protocol.OpStatus, nil) // the daemon has seen everything sent before
	if _, running := h.core.Config(); running {
		t.Fatal("a cancelled start ran")
	}
}

func TestClientsAreBounded(t *testing.T) {
	h := serve(t, os.Getuid(), daemon.WithMaxClients(1))
	h.dial(t)
	_, err := client.Dial(context.Background(), h.socket)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeBusy {
		t.Fatalf("second client = %v", err)
	}
}

func TestShutdownStopsTheCore(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)
	h.cancel()
	select {
	case err := <-h.done:
		if err != nil {
			t.Fatal(err)
		}
		h.done <- nil // for the cleanup
	case <-time.After(5 * time.Second):
		t.Fatal("no shutdown")
	}
	if _, running := h.core.Config(); running {
		t.Fatal("core left running")
	}
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case _, ok := <-c.Events():
			if !ok {
				return
			}
		case <-timeout.C:
			t.Fatal("client not disconnected")
		}
	}
}

func TestTheCoreRunsTheProfileAndSettings(t *testing.T) {
	o := newOrigin(t)
	o.set("/work", page{body: workYAML})
	h := serve(t, os.Getuid(), o.opts()...)
	c := h.dial(t)
	call[protocol.Subscription](t, c, protocol.OpSubscriptionAdd, protocol.SubscriptionURLArgs{URL: o.url("/work")})
	call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{PrimaryGroup: "Proxy"}))
	call[protocol.Status](t, c, protocol.OpStart, nil)
	cfg, _ := h.core.Config()
	if len(cfg.Profile.Proxies) != 2 || cfg.Profile.Proxies[0].Name != "Tokyo" || cfg.PrimaryGroup != "Proxy" {
		t.Fatalf("core runs %+v", cfg)
	}
	if !slices.Contains(cfg.TUNBypass, netip.MustParsePrefix("192.168.0.0/16")) {
		t.Errorf("TUN would route the LAN: %v", cfg.TUNBypass)
	}
}

func TestStatusShowsWhatTUNBypasses(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)
	st := call[protocol.Status](t, c, protocol.OpStatus, nil)
	if !slices.Contains(st.TUNBypass, "100.64.0.0/10") || slices.Contains(st.TUNBypass, "100.100.100.100/32") {
		t.Fatalf("bypass = %v, want the tailnet bypassed", st.TUNBypass)
	}
	cfg, _ := h.core.Config()
	if len(cfg.TUNBypass) != len(st.TUNBypass) {
		t.Errorf("status shows %v, the core bypasses %v", st.TUNBypass, cfg.TUNBypass)
	}

	// Proxying the tailnet sends it into TUN, all but MagicDNS.
	st = call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{TailnetProxy: true}))
	if slices.Contains(st.TUNBypass, "100.64.0.0/10") || !slices.Contains(st.TUNBypass, "100.100.100.100/32") {
		t.Fatalf("bypass with the tailnet proxied = %v", st.TUNBypass)
	}
	cfg, _ = h.core.Config()
	if !slices.Contains(cfg.TUNBypass, netip.MustParsePrefix("100.100.100.100/32")) {
		t.Errorf("the core bypasses %v", cfg.TUNBypass)
	}
}

func TestGroupChangesTheCoreMakesArePushed(t *testing.T) {
	h := serve(t, os.Getuid(), daemon.WithGroupsRefresh(20*time.Millisecond))
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)
	call[protocol.Empty](t, c, protocol.OpSubscribe, protocol.StreamsArgs{Streams: []string{"groups"}})
	next(t, c, "groups")

	// As an automatic group would after a health check, without a call.
	if err := h.core.Select(context.Background(), core.Config{}, "Proxy", "Frankfurt"); err != nil {
		t.Fatal(err)
	}
	for {
		var groups protocol.GroupList
		json.Unmarshal(next(t, c, "groups"), &groups)
		if groups.Groups[0].Now == "Frankfurt" {
			break
		}
	}
}

func TestACoreThatStopsOnAFailedChangeIsShownStopped(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)
	h.core.FailApply(fmt.Errorf("TUN did not start; the previous config did not come back either: %w", core.ErrStopped))
	if err := callErr(t, c, protocol.OpApply, owned(protocol.Settings{TUN: true})); err.Code != protocol.CodeCore {
		t.Fatalf("failed change = %v", err)
	}
	st := call[protocol.Status](t, c, protocol.OpStatus, nil)
	if st.State != protocol.StateStopped || !strings.Contains(st.Detail, "did not come back") || st.TUN {
		t.Fatalf("status = %+v, want stopped with the reason and the old settings", st)
	}
}

func TestTailscaleSettingAppliesHostIntegrationAndRejectsFailure(t *testing.T) {
	var (
		enabled []bool
		reject  atomic.Bool
		mu      sync.Mutex
	)
	h := serve(t, os.Getuid(), daemon.WithTailscaleSync(func(_ context.Context, on bool) error {
		mu.Lock()
		enabled = append(enabled, on)
		mu.Unlock()
		if reject.Load() && on {
			return errors.New("host integration failed")
		}
		return nil
	}))
	c := h.dial(t)
	defer c.Close()
	reject.Store(true)
	err := callErr(t, c, protocol.OpApply, owned(protocol.Settings{Tailscale: true}))
	if err.Code != protocol.CodeCore {
		t.Fatalf("error: %v", err)
	}
	status := call[protocol.Status](t, c, protocol.OpStatus, nil)
	if status.Tailscale {
		t.Fatal("failed host change persisted")
	}
	reject.Store(false)
	call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{Tailscale: true}))
	call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{}))
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(enabled[len(enabled)-2:], []bool{true, false}) {
		t.Fatalf("host changes: %v", enabled)
	}
}

func TestUnsavedTailscaleChangeKeepsHostAndCoreTogether(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a read-only directory")
	}
	for _, tc := range []struct{ initial, refuseRollback bool }{{false, false}, {true, false}, {false, true}} {
		t.Run(fmt.Sprintf("enabled=%t/rollback-refused=%t", tc.initial, tc.refuseRollback), func(t *testing.T) {
			engine := &settingsRollbackCore{Core: fakecore.New(), initial: tc.initial}
			var host atomic.Bool
			h := serveCore(t, os.Getuid(), engine, daemon.WithTailscaleSync(func(_ context.Context, on bool) error { host.Store(on); return nil }))
			c := h.dial(t)
			call[protocol.Status](t, c, protocol.OpStart, nil)
			if tc.initial {
				call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{Tailscale: true}))
			}
			if err := os.Chmod(h.stateDir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(h.stateDir, 0o700) })
			engine.refuse.Store(tc.refuseRollback)
			if err := callErr(t, c, protocol.OpApply, owned(protocol.Settings{Tailscale: !tc.initial})); err.Code != protocol.CodeInternal {
				t.Fatalf("unsaved change: %v", err)
			}
			expected := tc.initial
			if tc.refuseRollback {
				expected = !tc.initial
			}
			cfg, running := engine.Config()
			status := call[protocol.Status](t, c, protocol.OpStatus, nil)
			if !running || cfg.Tailscale != expected || status.Tailscale != expected || host.Load() != expected {
				t.Fatalf("enabled core=%t/status=%t/host=%t running=%t; expected %t", cfg.Tailscale, status.Tailscale, host.Load(), running, expected)
			}
		})
	}
}

type settingsRollbackCore struct {
	*fakecore.Core
	initial bool
	refuse  atomic.Bool
}

func (c *settingsRollbackCore) Apply(ctx context.Context, cfg core.Config) error {
	if c.refuse.Load() && cfg.Tailscale == c.initial {
		return errors.New("previous settings no longer run")
	}
	return c.Core.Apply(ctx, cfg)
}

func TestDNSDestinationSettings(t *testing.T) {
	o := newOrigin(t)
	o.set("/work", page{body: workYAML})
	h := serve(t, os.Getuid(), o.opts()...)
	c := h.dial(t)
	call[protocol.Subscription](t, c, protocol.OpSubscriptionAdd, protocol.SubscriptionURLArgs{URL: o.url("/work")})
	for _, name := range []string{"Proxy", "Tokyo"} {
		st := call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{DNSDestination: name}))
		if st.DNSDestination != name {
			t.Fatalf("status lost DNS destination: %+v", st)
		}
	}
	h.restart(t)
	c = h.dial(t)
	call[protocol.Status](t, c, protocol.OpStart, nil)
	if cfg, _ := h.core.Config(); cfg.DNSDestination != "Tokyo" {
		t.Fatalf("restart lost DNS destination: %+v", cfg)
	}
	for _, name := range []string{"Missing", "GLOBAL", "DIRECT"} {
		err := callErr(t, c, protocol.OpApply, owned(protocol.Settings{DNSDestination: name}))
		if err.Code != protocol.CodeNotFound {
			t.Fatalf("unavailable destination %q: %v", name, err)
		}
	}
	for _, name := range []string{"bad\nname", strings.Repeat("x", 4096)} {
		err := callErr(t, c, protocol.OpApply, owned(protocol.Settings{DNSDestination: name}))
		if err.Code != protocol.CodeInvalid {
			t.Fatalf("invalid destination: %v", err)
		}
	}
	if st := call[protocol.Status](t, c, protocol.OpStatus, nil); st.DNSDestination != "Tokyo" {
		t.Fatalf("rejection changed settings: %+v", st)
	}
	st := call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{}))
	if st.DNSDestination != "" {
		t.Fatalf("could not restore default: %+v", st)
	}
}

func TestEmptyUserCategoriesAreRemovedOnApply(t *testing.T) {
	h := serve(t, os.Getuid())
	c := h.dial(t)
	call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{},
		protocol.RuleEntry{Category: &protocol.RuleCategory{ID: "11111111111111111111111111111111", Name: "Empty", Rules: []protocol.RuleEntry{}}},
		protocol.RuleEntry{Type: "MATCH", Target: "DIRECT"},
	))
	listed := call[protocol.RuleList](t, c, protocol.OpRules, nil)
	if len(listed.Entries) != 1 || listed.Entries[0].Type != "MATCH" {
		t.Fatalf("empty category was kept: %+v", listed)
	}
	h.restart(t)
	c = h.dial(t)
	listed = call[protocol.RuleList](t, c, protocol.OpRules, nil)
	if len(listed.Entries) != 1 || listed.Entries[0].Type != "MATCH" {
		t.Fatalf("empty category returned after restart: %+v", listed)
	}
}
