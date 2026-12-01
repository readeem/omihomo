package daemon_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/readeem/omixoro/internal/core"
	"github.com/readeem/omixoro/internal/core/fakecore"
	"github.com/readeem/omixoro/internal/daemon"
	"github.com/readeem/omixoro/internal/protocol"
)

type dnsCheckingCore struct{ *fakecore.Core }

func (c dnsCheckingCore) Check(ctx context.Context, cfg core.Config) error {
	if cfg.DNSDestination == "Proxy" && !slices.ContainsFunc(cfg.Profile.Groups, func(group core.Group) bool { return group.Name == "Proxy" }) {
		return errors.New("DNS group is unavailable")
	}
	return c.Core.Check(ctx, cfg)
}

func TestExitsCrossSubscriptionChainingAndActiveExit(t *testing.T) {
	entryYAML := `
proxies:
  - {name: Entry-A, type: socks5, server: 198.51.100.1, port: 1080}
proxy-groups:
  - {name: Proxy, type: select, proxies: [Entry-A]}
rules:
  - DOMAIN-SUFFIX,direct.test,DIRECT
  - MATCH,Proxy
`
	exitYAML := `
proxies:
  - {name: Static-NL, type: vless, server: 203.0.113.10, port: 443, uuid: 92d696db-0166-464e-91bb-b65f72b3d665, network: xhttp}
  - {name: Static-US, type: ss, server: 203.0.113.11, port: 8388, cipher: aes-128-gcm, password: secret}
proxy-groups:
  - {name: VPS, type: select, proxies: [Static-NL, Static-US]}
rules:
  - MATCH,VPS
`
	var refreshed atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/entry":
			w.Header().Set("Content-Disposition", `attachment; filename="EntrySub"`)
			w.Write([]byte(entryYAML))
		case "/exit":
			w.Header().Set("Content-Disposition", `attachment; filename="ExitSub"`)
			body := exitYAML
			if refreshed.Load() {
				body = strings.ReplaceAll(body, "Static-NL", "New-NL")
				body = strings.ReplaceAll(body, "203.0.113.10", "203.0.113.12")
			}
			w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	engine := dnsCheckingCore{fakecore.New()}
	h := serveCore(t, os.Getuid(), engine, daemon.WithTransport(srv.Client().Transport))
	c := h.dial(t)

	call[protocol.Subscription](t, c, protocol.OpSubscriptionAdd, protocol.SubscriptionURLArgs{URL: srv.URL + "/entry"})
	call[protocol.Status](t, c, protocol.OpApply, owned(protocol.Settings{DNSDestination: "Proxy"}))
	call[protocol.Subscription](t, c, protocol.OpSubscriptionAdd, protocol.SubscriptionURLArgs{URL: srv.URL + "/exit"})

	cfgs := call[protocol.SubscriptionConfigList](t, c, protocol.OpSubscriptionConfigs, protocol.NameArgs{Name: "ExitSub"})
	if len(cfgs.Configs) != 2 || cfgs.Configs[0].Name != "Static-NL" || cfgs.Configs[0].Type != "vless" || cfgs.Configs[0].Label != "XHTTP" ||
		cfgs.Configs[1].Name != "Static-US" || cfgs.Configs[1].Type != "ss" {
		t.Fatalf("subscription configs = %+v", cfgs.Configs)
	}

	call[protocol.Status](t, c, protocol.OpStart, nil)

	settings := protocol.ApplyArgs{
		Settings: protocol.Settings{
			Mode:                protocol.ModeRule,
			SubscriptionUpdates: true,
			Exits: []protocol.Exit{
				{Name: "Work", Subscription: "ExitSub", Config: "Static-NL"},
				{Name: "Bank", Subscription: "ExitSub", Config: "Static-US"},
			},
			ActiveExit: "Work",
		},
		Rules: []protocol.RuleEntry{
			{Type: "DOMAIN-SUFFIX", Value: "bank.test", Target: "Bank"},
		},
	}
	st := call[protocol.Status](t, c, protocol.OpApply, settings)

	if st.ActiveExit != "Work" || !st.ExitFailClosed || len(st.Exits) != 2 || !st.Exits[0].Available || !st.Exits[1].Available {
		t.Fatalf("status = %+v", st)
	}

	cfg, ok := engine.Config()
	if !ok || cfg.ActiveExit != "Work" {
		t.Fatalf("core ActiveExit = %q (ok=%v), want Work", cfg.ActiveExit, ok)
	}
	idx := slices.IndexFunc(cfg.Profile.Proxies, func(p core.Proxy) bool { return p.Name == "Work" })
	if idx < 0 || cfg.Profile.Proxies[idx].Options["dialer-proxy"] != "Proxy" {
		t.Fatalf("synthesized Work proxy = %+v", cfg.Profile.Proxies)
	}
	var sawBank, sawDirect, sawMatchWork bool
	for _, r := range cfg.Profile.Rules {
		switch {
		case r.Type == "DOMAIN-SUFFIX" && r.Value == "bank.test" && r.Target == "Bank":
			sawBank = true
		case r.Type == "DOMAIN-SUFFIX" && r.Value == "direct.test" && r.Target == "DIRECT":
			sawDirect = true
		case r.Type == "MATCH" && r.Target == "Work":
			sawMatchWork = true
		}
	}
	if !sawBank || !sawDirect || !sawMatchWork {
		t.Fatalf("unexpected compiled rules: %+v", cfg.Profile.Rules)
	}

	for _, step := range []struct{ subscription, primary string }{{"ExitSub", "VPS"}, {"EntrySub", "Proxy"}} {
		st = call[protocol.Status](t, c, protocol.OpSubscriptionUse, protocol.NameArgs{Name: step.subscription})
		cfg, _ = engine.Config()
		idx = slices.IndexFunc(cfg.Profile.Proxies, func(p core.Proxy) bool { return p.Name == "Work" })
		if len(st.Exits) != 2 || !st.Exits[0].Available || cfg.ActiveExit != "Work" ||
			idx < 0 || cfg.Profile.Proxies[idx].Options["dialer-proxy"] != step.primary {
			t.Fatalf("switch to %s: exit status = %+v, active target = %q, proxies = %+v", step.subscription, st.Exits, cfg.ActiveExit, cfg.Profile.Proxies)
		}
	}

	settings.Settings.DNSDestination = "Proxy"
	call[protocol.Status](t, c, protocol.OpApply, settings)
	refreshed.Store(true)
	engine.FailApply(errors.New("could not reload the running exit"))
	args := protocol.NameArgs{Name: "ExitSub"}
	if err := callErr(t, c, protocol.OpSubscriptionUpdate, args); err.Code != protocol.CodeCore {
		t.Fatalf("refresh error = %+v", err)
	}
	cfgs = call[protocol.SubscriptionConfigList](t, c, protocol.OpSubscriptionConfigs, args)
	st = call[protocol.Status](t, c, protocol.OpStatus, nil)
	cfg, _ = engine.Config()
	if cfgs.Configs[0].Name != "Static-NL" || !st.Exits[0].Available || cfg.ActiveExit != "Work" {
		t.Fatalf("failed refresh changed source or exit: configs = %+v, status = %+v, target = %q", cfgs.Configs, st.Exits, cfg.ActiveExit)
	}

	engine.FailApply(nil)
	call[protocol.Subscription](t, c, protocol.OpSubscriptionUpdate, args)
	cfgs = call[protocol.SubscriptionConfigList](t, c, protocol.OpSubscriptionConfigs, args)
	st = call[protocol.Status](t, c, protocol.OpStatus, nil)
	cfg, _ = engine.Config()
	if cfgs.Configs[0].Name != "New-NL" || !st.Exits[0].FailClosed || cfg.ActiveExit != "REJECT" || cfg.DNSDestination != "Proxy" {
		t.Fatalf("successful refresh did not preserve DNS and update the exit: configs = %+v, status = %+v, target = %q, DNS = %q", cfgs.Configs, st.Exits, cfg.ActiveExit, cfg.DNSDestination)
	}
}

func TestExitNameCollision(t *testing.T) {
	const entry = `
proxies:
  - {name: Work, type: socks5, server: 198.51.100.1, port: 1080}
proxy-groups:
  - {name: Proxy, type: select, proxies: [Work]}
rules:
  - DOMAIN-SUFFIX,provider.test,Work
  - MATCH,Proxy
`
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="EntrySub"`)
		w.Write([]byte(entry))
	}))
	defer srv.Close()

	h := serve(t, os.Getuid(), daemon.WithTransport(srv.Client().Transport))
	c := h.dial(t)
	call[protocol.Subscription](t, c, protocol.OpSubscriptionAdd, protocol.SubscriptionURLArgs{URL: srv.URL})
	call[protocol.Status](t, c, protocol.OpStart, nil)

	args := protocol.ApplyArgs{
		Settings: protocol.Settings{
			Mode: protocol.ModeRule, SubscriptionUpdates: true,
			Exits:      []protocol.Exit{{Name: "Work", Subscription: "EntrySub", Config: "Work"}},
			ActiveExit: "Work", DNSDestination: "Work",
		},
		Rules: []protocol.RuleEntry{{Type: "DOMAIN-SUFFIX", Value: "bank.test", Target: "Work"}},
	}
	st := call[protocol.Status](t, c, protocol.OpApply, args)
	cfg, _ := h.core.Config()
	if len(st.Exits) != 1 || !st.Exits[0].FailClosed || st.Exits[0].Available || st.DNSDestination != "Work" ||
		cfg.ActiveExit != "REJECT" || cfg.DNSDestination != "REJECT" {
		t.Fatalf("colliding exit = %+v, DNS = %q, runtime targets = %q / %q", st.Exits, st.DNSDestination, cfg.ActiveExit, cfg.DNSDestination)
	}
	if got := cfg.Profile.Rules; len(got) != 3 || got[0].Target != "REJECT" || got[1].Target != "Work" || got[2].Target != "REJECT" {
		t.Fatalf("compiled rules = %+v", got)
	}
	if got := call[protocol.RuleList](t, c, protocol.OpRules, nil).Rules; len(got) != 3 ||
		got[0].Target != "Work" || got[0].EffectiveTarget != "REJECT" || got[0].Inactive ||
		got[1].Target != "Work" || got[2].Target != "REJECT" {
		t.Fatalf("listed rules = %+v", got)
	}

	args.Settings.ExitFailOpen = true
	st = call[protocol.Status](t, c, protocol.OpApply, args)
	cfg, _ = h.core.Config()
	if st.DNSDestination != "Work" || cfg.DNSDestination != "" {
		t.Fatalf("fail-open DNS destination saved as %q, effective %q", st.DNSDestination, cfg.DNSDestination)
	}
	if got := cfg.Profile.Rules; cfg.ActiveExit != "" || len(got) != 2 || got[0].Target != "Work" || got[1].Target != "Proxy" {
		t.Fatalf("fail-open active target = %q, compiled rules = %+v", cfg.ActiveExit, got)
	}
	if got := call[protocol.RuleList](t, c, protocol.OpRules, nil).Rules; len(got) == 0 || got[0].Target != "Work" || !got[0].Inactive {
		t.Fatalf("listed rules = %+v", got)
	}
}

func TestExitsFailClosedAndFailOpen(t *testing.T) {
	entryYAML := `
proxies:
  - {name: Entry-A, type: socks5, server: 198.51.100.1, port: 1080}
proxy-groups:
  - {name: Proxy, type: select, proxies: [Entry-A]}
rules:
  - MATCH,Proxy
`
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="EntrySub"`)
		w.Write([]byte(entryYAML))
	}))
	defer srv.Close()

	h := serve(t, os.Getuid(), daemon.WithTransport(srv.Client().Transport))
	c := h.dial(t)

	call[protocol.Subscription](t, c, protocol.OpSubscriptionAdd, protocol.SubscriptionURLArgs{URL: srv.URL + "/entry"})
	call[protocol.Status](t, c, protocol.OpStart, nil)

	st := call[protocol.Status](t, c, protocol.OpApply, protocol.ApplyArgs{
		Settings: protocol.Settings{
			Mode:                protocol.ModeRule,
			SubscriptionUpdates: true,
			Exits:               []protocol.Exit{{Name: "Missing", Subscription: "GoneSub", Config: "Node"}},
			ActiveExit:          "Missing",
		},
		Rules: []protocol.RuleEntry{
			{Type: "DOMAIN-SUFFIX", Value: "bank.test", Target: "Missing"},
		},
	})

	if len(st.Exits) != 1 || st.Exits[0].Available || !st.Exits[0].FailClosed {
		t.Fatalf("expected fail-closed exit status, got %+v", st.Exits)
	}
	cfg, _ := h.core.Config()
	if cfg.ActiveExit != "REJECT" || len(cfg.Profile.Rules) == 0 || cfg.Profile.Rules[0].Target != "REJECT" {
		t.Fatalf("fail-closed target = %q, compiled rules = %+v", cfg.ActiveExit, cfg.Profile.Rules)
	}
	rl := call[protocol.RuleList](t, c, protocol.OpRules, nil)
	if len(rl.Rules) == 0 || rl.Rules[0].Target != "Missing" || rl.Rules[0].Inactive {
		t.Fatalf("expected fail-closed rule to remain active, got %+v", rl.Rules)
	}

	st = call[protocol.Status](t, c, protocol.OpApply, protocol.ApplyArgs{
		Settings: protocol.Settings{
			Mode:                protocol.ModeRule,
			SubscriptionUpdates: true,
			Exits:               []protocol.Exit{{Name: "Missing", Subscription: "GoneSub", Config: "Node"}},
			ActiveExit:          "Missing",
			ExitFailOpen:        true,
		},
		Rules: []protocol.RuleEntry{
			{Type: "DOMAIN-SUFFIX", Value: "bank.test", Target: "Missing"},
		},
	})

	if st.ExitFailClosed || len(st.Exits) != 1 || st.Exits[0].Available || st.Exits[0].FailClosed {
		t.Fatalf("expected fail-open exit status, got %+v", st)
	}
	cfg, _ = h.core.Config()
	if cfg.ActiveExit != "" {
		t.Fatalf("fail-open ActiveExit = %q, want empty", cfg.ActiveExit)
	}
	rl = call[protocol.RuleList](t, c, protocol.OpRules, nil)
	if len(rl.Rules) == 0 || !rl.Rules[0].Inactive {
		t.Fatalf("expected fail-open rule to be inactive, got %+v", rl.Rules)
	}
}
