package daemon_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/readeem/omihomo/internal/core"
	"github.com/readeem/omihomo/internal/daemon"
	"github.com/readeem/omihomo/internal/protocol"
)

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
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/entry":
			w.Header().Set("Content-Disposition", `attachment; filename="EntrySub"`)
			w.Write([]byte(entryYAML))
		case "/exit":
			w.Header().Set("Content-Disposition", `attachment; filename="ExitSub"`)
			w.Write([]byte(exitYAML))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	h := serve(t, os.Getuid(), daemon.WithTransport(srv.Client().Transport))
	c := h.dial(t)

	call[protocol.Subscription](t, c, protocol.OpSubscriptionAdd, protocol.SubscriptionURLArgs{URL: srv.URL + "/entry"})
	call[protocol.Subscription](t, c, protocol.OpSubscriptionAdd, protocol.SubscriptionURLArgs{URL: srv.URL + "/exit"})

	cfgs := call[protocol.SubscriptionConfigList](t, c, protocol.OpSubscriptionConfigs, protocol.NameArgs{Name: "ExitSub"})
	if len(cfgs.Configs) != 2 || cfgs.Configs[0].Name != "Static-NL" || cfgs.Configs[0].Type != "vless" || cfgs.Configs[0].Label != "XHTTP" ||
		cfgs.Configs[1].Name != "Static-US" || cfgs.Configs[1].Type != "ss" {
		t.Fatalf("subscription configs = %+v", cfgs.Configs)
	}

	call[protocol.Status](t, c, protocol.OpStart, nil)

	st := call[protocol.Status](t, c, protocol.OpApply, protocol.ApplyArgs{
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
	})

	if st.ActiveExit != "Work" || !st.ExitFailClosed || len(st.Exits) != 2 || !st.Exits[0].Available || !st.Exits[1].Available {
		t.Fatalf("status = %+v", st)
	}

	cfg, ok := h.core.Config()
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
	if cfg.ActiveExit != "Missing" {
		t.Fatalf("fail-closed ActiveExit = %q, want Missing", cfg.ActiveExit)
	}
	gIdx := slices.IndexFunc(cfg.Profile.Groups, func(g core.Group) bool { return g.Name == "Missing" })
	if gIdx < 0 || !slices.Equal(cfg.Profile.Groups[gIdx].Members, []string{"REJECT"}) || cfg.Profile.Groups[gIdx].Options["hidden"] != true {
		t.Fatalf("expected hidden REJECT group for fail-closed exit, got %+v", cfg.Profile.Groups)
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
