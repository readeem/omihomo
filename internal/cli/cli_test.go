package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/readeem/omihomo/internal/cli"
	"github.com/readeem/omihomo/internal/core/fakecore"
	"github.com/readeem/omihomo/internal/daemon"
	"github.com/readeem/omihomo/internal/protocol"
	"github.com/readeem/omihomo/internal/settings"
)

// TestMain keeps every test away from the account's own settings files.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--internal-export-selections" {
		os.Exit(cli.Run(context.Background(), os.Args[1:], cli.Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}))
	}
	dir, err := os.MkdirTemp("", "omihomo-cli-config-")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// serve runs a fake-core daemon owned by ownerUID and points the CLI at it.
func serve(t *testing.T, ownerUID int, opts ...daemon.ConfigOpt) {
	t.Helper()
	dir, err := os.MkdirTemp("", "omihomo-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ownerFile := filepath.Join(dir, "owner")
	os.WriteFile(ownerFile, []byte(fmt.Sprintln(ownerUID)), 0o600)
	socket := filepath.Join(dir, "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	d, err := daemon.New(fakecore.New(), append([]daemon.ConfigOpt{
		daemon.WithOwnerFile(ownerFile),
		daemon.WithStateDir(filepath.Join(dir, "state")),
		daemon.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		daemon.WithTailscaleProbe(func() bool { return false }),
	}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	go func() { d.Run(ctx, l); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	t.Setenv("OMIHOMO_SOCKET", socket)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
}

func run(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	code := cli.Run(ctx, args, cli.Env{Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errOut})
	return code, out.String(), errOut.String()
}

func TestSubscriptionUpdatesSettingIsSaved(t *testing.T) {
	serve(t, os.Getuid())
	for _, value := range []string{"off", "on"} {
		code, out, stderr := run(t, "", "set", "subscription-updates", value)
		if code != 0 {
			t.Fatalf("set %s: %d %s", value, code, stderr)
		}
		var status protocol.Status
		if err := json.Unmarshal([]byte(out), &status); err != nil || status.SubscriptionUpdates != (value == "on") {
			t.Fatalf("status after %s: %s, %v", value, out, err)
		}
		dir, _ := settings.Dir()
		data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		var savedSettings struct {
			SubscriptionUpdates *bool `json:"subscription_updates"`
		}
		if err := json.Unmarshal(data, &savedSettings); err != nil || savedSettings.SubscriptionUpdates == nil || *savedSettings.SubscriptionUpdates != (value == "on") {
			t.Fatalf("saved after %s: %s, %v", value, data, err)
		}
	}
}

func TestCommandsRunOverTheSocket(t *testing.T) {
	serve(t, os.Getuid())

	code, out, _ := run(t, "", "status")
	var st protocol.Status
	if code != cli.ExitOK || json.Unmarshal([]byte(out), &st) != nil || st.State != "stopped" {
		t.Fatalf("status: %d %q", code, out)
	}
	if code, _, _ := run(t, "", "group", "list"); code != cli.ExitState {
		t.Fatalf("group list while stopped exit %d", code)
	}
	if code, _, errOut := run(t, "", "start"); code != cli.ExitOK {
		t.Fatalf("start: %d %s", code, errOut)
	}
	if code, out, _ := run(t, "", "set", "mode", "global"); code != cli.ExitOK || !strings.Contains(out, `"mode":"global"`) {
		t.Fatalf("set mode: %d %q", code, out)
	}
	if code, out, _ := run(t, "", "set", "tun", "--pretty", "on"); code != cli.ExitOK || !strings.Contains(out, "\n  \"tun\": true") {
		t.Fatalf("set tun --pretty: %d %q", code, out)
	}
	if code, out, _ := run(t, "", "group", "select", "Proxy", "Frankfurt"); code != cli.ExitOK || !strings.Contains(out, `"now":"Frankfurt"`) {
		t.Fatalf("select: %d %q", code, out)
	}
	if code, _, _ := run(t, "", "group", "select", "Proxy", "Mars"); code != cli.ExitNotFound {
		t.Fatalf("select unknown exit %d", code)
	}
	if code, out, _ := run(t, "", "group", "test", "Auto", "Tokyo"); code != cli.ExitOK || strings.TrimSpace(out) != `{"delays":{"Tokyo":120}}` {
		t.Fatalf("test: %d %q", code, out)
	}
	code, out, _ = run(t, "", "conn", "list")
	var list protocol.Connections
	if code != cli.ExitOK || json.Unmarshal([]byte(out), &list) != nil || len(list.Connections) != 2 ||
		list.Connections[0].ProcessStatus != protocol.ProcessResolved || list.Connections[1].ProcessReason != protocol.ProcessSocketNotFound {
		t.Fatalf("connection list: %d %q", code, out)
	}
	if code, out, _ := run(t, "", "conn", "close", "--all"); code != cli.ExitOK || out != "" {
		t.Fatalf("close all: %d %q", code, out)
	}
	code, out, _ = run(t, "", "conn", "history")
	var history protocol.ConnectionHistory
	if code != cli.ExitOK || json.Unmarshal([]byte(out), &history) != nil || len(history.Rows) != 2 ||
		history.Rows[0].Inbound != "tun" || history.Rows[0].Process != "unknown" ||
		history.Rows[0].ProcessStatus != protocol.ProcessLookupFailed || history.Rows[0].ProcessReason != protocol.ProcessSocketNotFound {
		t.Fatalf("connection history: %d %q", code, out)
	}
	if code, out, _ := run(t, "", "conn", "clear"); code != cli.ExitOK || out != "" {
		t.Fatalf("clear connection log: %d %q", code, out)
	}
	code, out, _ = run(t, "", "conn", "history")
	if code != cli.ExitOK || json.Unmarshal([]byte(out), &history) != nil || len(history.Rows) != 0 {
		t.Fatalf("cleared connection history: %d %q", code, out)
	}
	code, out, _ = run(t, "", "conn", "history", "--before", "2", "--session", fmt.Sprint(history.Session))
	var continuation protocol.ConnectionHistory
	if code != cli.ExitOK || json.Unmarshal([]byte(out), &continuation) != nil || !continuation.Reset || len(continuation.Rows) != 0 {
		t.Fatalf("history cursor from before clearing: %d %q", code, out)
	}
	code, out, _ = run(t, "", "conn", "history", "--before", "2", "--session", fmt.Sprint(history.Session), "--cleared-at", fmt.Sprint(history.ClearedAt))
	var resumed protocol.ConnectionHistory
	if code != cli.ExitOK || json.Unmarshal([]byte(out), &resumed) != nil || resumed.Reset || len(resumed.Rows) != 0 {
		t.Fatalf("history cursor with current clear revision: %d %q", code, out)
	}
	if code, _, _ := run(t, "", "set", "tailscale", "on"); code != cli.ExitState {
		t.Fatalf("tailscale without tailscaled exit %d", code)
	}
	if code, _, _ := run(t, "http://example.com/sub\n", "sub", "add"); code != cli.ExitUsage {
		t.Fatalf("sub add over http exit %d", code)
	}
	if code, _, _ := run(t, "", "stop"); code != cli.ExitOK {
		t.Fatalf("stop exit %d", code)
	}
}

func TestAutomaticGroupsCanBePrimary(t *testing.T) {
	serve(t, os.Getuid())
	if code, _, errOut := run(t, "", "start"); code != cli.ExitOK {
		t.Fatalf("start: %d %s", code, errOut)
	}
	if code, out, errOut := run(t, "", "set", "group", "Auto"); code != cli.ExitOK || !strings.Contains(out, `"primary_group":"Auto"`) {
		t.Fatalf("make automatic group primary: %d %s %s", code, out, errOut)
	}
	if code, _, _ := run(t, "", "group", "select", "Auto", "Tokyo"); code != cli.ExitNotFound {
		t.Fatalf("select member of automatic group: %d", code)
	}
}

func TestSubscriptionAndSettingsCommands(t *testing.T) {
	var body atomic.Value
	body.Store("proxies:\n  - {name: Tokyo, type: trojan, server: tokyo.example, port: 443, password: p}\n" +
		"proxy-groups:\n  - {name: Proxy, type: select, proxies: [Tokyo, DIRECT]}\nrules:\n  - MATCH,Proxy\n")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Profile-Title", "Work")
		w.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=3")
		fmt.Fprint(w, body.Load())
	}))
	defer srv.Close()
	serve(t, os.Getuid(), daemon.WithTransport(srv.Client().Transport))

	code, out, errOut := run(t, srv.URL+"/s?token=s3cret\n", "sub", "add")
	var sub protocol.Subscription
	if code != cli.ExitOK || json.Unmarshal([]byte(out), &sub) != nil || sub.Name != "Work" || !sub.Active || *sub.Total != 3 {
		t.Fatalf("sub add: %d %q %s", code, out, errOut)
	}
	if code, out, _ := run(t, "", "sub", "list"); code != cli.ExitOK || !strings.Contains(out, `"name":"Work"`) || strings.Contains(out, "s3cret") {
		t.Fatalf("sub list: %d %q", code, out)
	}
	for _, name := range []string{"Proxy", "Tokyo", ""} {
		if code, out, errOut := run(t, "", "set", "dns-destination", "--", name); code != cli.ExitOK || !strings.Contains(out, `"dns_destination":"`+name+`"`) {
			t.Fatalf("set DNS destination: %d %s %s", code, out, errOut)
		}
	}
	if code, _, _ := run(t, "", "set", "dns-destination", "Missing"); code != cli.ExitNotFound {
		t.Fatalf("unknown DNS destination exit %d", code)
	}
	if code, out, errOut := run(t, "", "sub", "update", "Work"); code != cli.ExitOK || !strings.Contains(out, `"name":"Work"`) {
		t.Fatalf("an update right after the add: %d %q %s", code, out, errOut)
	}
	if code, _, _ := run(t, "", "rule", "add", "DOMAIN-SUFFIX", "example.com", "Proxy"); code != cli.ExitOK {
		t.Fatalf("rule add exit %d", code)
	}
	if code, _, errOut := run(t, "", "rule", "add", "IP-CIDR", "not-a-cidr", "DIRECT"); code != cli.ExitUsage || !strings.Contains(errOut, "invalid IP-CIDR") {
		t.Fatalf("rule add with a bad value: %d %s", code, errOut)
	}
	if code, out, _ := run(t, "", "rule", "list"); code != cli.ExitOK || !strings.Contains(out, `"value":"example.com"`) {
		t.Fatalf("rule list: %d %q", code, out)
	}
	if code, out, _ := run(t, "", "set", "mode", "direct"); code != cli.ExitOK || !strings.Contains(out, `"active_subscription":"Work"`) {
		t.Fatalf("set mode: %d %q", code, out)
	}
	if code, _, _ := run(t, "", "start"); code != cli.ExitOK {
		t.Fatalf("start exit %d", code)
	}
	if code, _, _ := run(t, "", "sub", "remove", "Work"); code != cli.ExitState {
		t.Fatalf("removing the running subscription exit %d", code)
	}
	if code, _, _ := run(t, "", "rule", "remove", "1"); code != cli.ExitOK {
		t.Fatalf("rule remove exit %d", code)
	}
	if code, _, _ := run(t, "", "stop"); code != cli.ExitOK {
		t.Fatalf("stop exit %d", code)
	}
	if code, out, errOut := run(t, "", "group", "list"); code != cli.ExitOK || !strings.Contains(out, `"name":"Proxy"`) {
		t.Fatalf("offline subscription groups: %d %s %s", code, out, errOut)
	}
	if code, out, errOut := run(t, "", "set", "group", "Elsewhere"); code != cli.ExitOK || !strings.Contains(out, `"primary_group":"Elsewhere"`) {
		t.Fatalf("stage a primary group from another subscription: %d %s %s", code, out, errOut)
	}
	if code, _, errOut := run(t, "", "rule", "add", "DOMAIN", "a.example", "Elsewhere"); code != cli.ExitOK {
		t.Fatalf("stage a rule target from another subscription: %d %s", code, errOut)
	}
	if code, out, _ := run(t, "", "sub", "remove", "Work"); code != cli.ExitOK || out != "" {
		t.Fatalf("sub remove: %d %q", code, out)
	}
	body.Store("not a subscription")
	if code, _, _ := run(t, srv.URL+"/other\n", "sub", "add"); code != cli.ExitRejected {
		t.Fatalf("an unusable subscription exit %d", code)
	}
	if code, _, _ := run(t, "https://127.0.0.1:1/none\n", "sub", "add"); code != cli.ExitFetch {
		t.Fatalf("an unreachable subscription exit %d", code)
	}
}

// Changes land in the owner's settings files once the daemon runs them, and
// edits to the files run on apply.
func TestSettingsFilesHoldTheChanges(t *testing.T) {
	serve(t, os.Getuid())
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "omihomo")
	file := func(name string) string {
		t.Helper()
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return string(b)
	}
	if code, _, errOut := run(t, "", "set", "tun", "on"); code != cli.ExitOK {
		t.Fatalf("set tun: %d %s", code, errOut)
	}
	if code, _, errOut := run(t, "", "rule", "add", "domain-suffix", "example.com", "Elsewhere"); code != cli.ExitOK {
		t.Fatalf("rule add while stopped: %d %s", code, errOut)
	}
	if got := file("settings.json"); got != "{\n  \"subscription_updates\": true,\n  \"mode\": \"rule\",\n  \"tun\": true\n}\n" {
		t.Errorf("settings.json = %q", got)
	}
	if got := file("rules.json"); !strings.Contains(got, `"type": "DOMAIN-SUFFIX"`) {
		t.Errorf("rules.json = %q", got)
	}

	// What the daemon refuses is not saved.
	if code, _, _ := run(t, "", "set", "tailscale", "on"); code != cli.ExitState {
		t.Fatalf("tailscale without tailscaled exit %d", code)
	}
	if code, _, _ := run(t, "", "rule", "remove", "2"); code != cli.ExitNotFound {
		t.Fatalf("removing a rule that is not there exit %d", code)
	}
	if strings.Contains(file("settings.json"), "tailscale") {
		t.Errorf("a refused change was saved: %s", file("settings.json"))
	}

	// While the proxy runs, a name it lacks is refused.
	if code, _, _ := run(t, "", "start"); code != cli.ExitOK {
		t.Fatalf("start exit %d", code)
	}
	if code, _, _ := run(t, "", "rule", "add", "DOMAIN", "a.example", "Elsewhere"); code != cli.ExitNotFound {
		t.Errorf("rule add for a missing target exit %d", code)
	}
	if code, _, _ := run(t, "", "rule", "add", "DOMAIN", "a.example", "Tokyo"); code != cli.ExitOK {
		t.Errorf("rule add for a proxy exit %d", code)
	}
	if code, out, errOut := run(t, "", "rule", "list"); code != cli.ExitOK || !strings.Contains(out, `"target":"Elsewhere"`) {
		t.Fatalf("the unavailable target must keep its rule index: %d %s %s", code, out, errOut)
	}
	if code, out, errOut := run(t, "", "rule", "remove", "1"); code != cli.ExitOK || strings.Contains(out, `"target":"Elsewhere"`) || !strings.Contains(out, `"target":"Tokyo"`) {
		t.Fatalf("remove the first saved rule: %d %s %s", code, out, errOut)
	}
	if code, _, _ := run(t, "", "set", "group", "Missing"); code != cli.ExitNotFound {
		t.Errorf("a missing group became primary, exit %d", code)
	}

	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"mode":"global"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := run(t, "", "apply"); code != cli.ExitOK || !strings.Contains(out, `"mode":"global"`) || !strings.Contains(out, `"tun":false`) {
		t.Fatalf("apply: %d %q", code, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "rules.json"), []byte(`[{"type":"DOMAIN"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := run(t, "", "apply"); code != cli.ExitUsage || !strings.Contains(errOut, "rule 1") {
		t.Fatalf("apply an incomplete rule: %d %s", code, errOut)
	}
}

func TestCorePreferenceLivesInSettings(t *testing.T) {
	serve(t, os.Getuid(), daemon.WithCores(protocol.CoreMihomo, protocol.CoreXray))
	if code, _, errOut := run(t, "", "set", "core", "xray"); code != cli.ExitOK {
		t.Fatalf("set core: %d %s", code, errOut)
	}
	dir, err := settings.Dir()
	if err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil || !strings.Contains(string(saved), `"core": "xray"`) {
		t.Fatalf("saved core: %s (%v)", saved, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"core":"mihomo","mode":"rule"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := run(t, "", "apply"); code != cli.ExitOK || !strings.Contains(out, `"core":"mihomo"`) {
		t.Fatalf("apply core: %d %s %s", code, out, errOut)
	}
}

func TestUsageErrorsNeverReachTheDaemon(t *testing.T) {
	t.Setenv("OMIHOMO_SOCKET", filepath.Join(t.TempDir(), "none"))
	for _, args := range [][]string{
		{"set", "tun", "maybe"},
		{"set", "colour", "blue"},
		{"rule", "remove", "0"},
		{"sub", "add", "https://token@example.com"},
		{"conn", "close"},
		{"frobnicate"},
	} {
		if code, _, _ := run(t, "", args...); code != cli.ExitUsage {
			t.Errorf("%v exit %d", args, code)
		}
	}
	if code, _, _ := run(t, "", "sub", "add"); code != cli.ExitUsage {
		t.Errorf("sub add with empty stdin exit %d", code)
	}
}

func TestHelpSucceeds(t *testing.T) {
	t.Setenv("OMIHOMO_SOCKET", filepath.Join(t.TempDir(), "none"))
	for _, args := range [][]string{
		{"--help"},
		{"-h"},
		{"help"},
		{"status", "--help"},
		{"group", "select", "-h"},
		{"set", "--help"},
		{"daemon", "--help"},
	} {
		code, out, errOut := run(t, "", args...)
		if code != cli.ExitOK || out != "" || !strings.Contains(errOut, "USAGE") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	if _, _, errOut := run(t, "", "--help"); !strings.Contains(errOut, "watch") || !strings.Contains(errOut, "daemon") {
		t.Errorf("root help does not list every command: %q", errOut)
	}
}

func TestArgumentsAreChecked(t *testing.T) {
	t.Setenv("OMIHOMO_SOCKET", filepath.Join(t.TempDir(), "none"))
	for _, args := range [][]string{
		{},
		{"version", "unexpected"},
		{"status", "extra"},
		{"set"},
		{"set", "mode"},
		{"set", "mode", "rule", "global"},
		{"group", "select", "Proxy"},
		{"group", "select", "Proxy", "Tokyo", "--pretty"},
		{"conn", "close", "--all", "abc"},
		{"status", "--verbose"},
		{"daemon", "--core", "fake", "extra"},
		{"daemon", "--core", "nope"},
	} {
		if code, _, errOut := run(t, "", args...); code != cli.ExitUsage || !strings.Contains(errOut, "USAGE") {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
}

func TestFlagsEndAtDoubleDash(t *testing.T) {
	serve(t, os.Getuid())
	if code, _, errOut := run(t, "", "start"); code != cli.ExitOK {
		t.Fatalf("start: %d %s", code, errOut)
	}
	code, _, errOut := run(t, "", "group", "select", "--", "Proxy", "--pretty")
	if code != cli.ExitNotFound || !strings.Contains(errOut, "--pretty") {
		t.Fatalf("select a proxy named --pretty: %d %q", code, errOut)
	}
}

func TestVersion(t *testing.T) {
	if code, out, _ := run(t, "", "version"); code != cli.ExitOK || !strings.Contains(out, "protocol") {
		t.Fatalf("version: %d %q", code, out)
	}
}

func TestNoDaemon(t *testing.T) {
	t.Setenv("OMIHOMO_SOCKET", filepath.Join(t.TempDir(), "none"))
	if code, _, errOut := run(t, "", "status"); code != cli.ExitUnreachable || !strings.Contains(errOut, "not running") {
		t.Fatalf("status without a daemon: %d %q", code, errOut)
	}
}

func TestNotTheOwner(t *testing.T) {
	serve(t, os.Getuid()+1)
	if code, _, errOut := run(t, "", "status"); code != cli.ExitForbidden || !strings.Contains(errOut, "does not own") {
		t.Fatalf("status as another account: %d %q", code, errOut)
	}
}

func TestProtocolMismatch(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(conn, `{"type":"hello","protocol":%d,"version":"future"}`+"\n", protocol.Version+1)
		io.Copy(io.Discard, conn)
	}()
	t.Setenv("OMIHOMO_SOCKET", socket)
	if code, _, errOut := run(t, "", "status"); code != cli.ExitVersion || !strings.Contains(errOut, "update the core") {
		t.Fatalf("status against a newer daemon: %d %q", code, errOut)
	}
}

func TestWatchPrintsEvents(t *testing.T) {
	serve(t, os.Getuid())
	ctx, cancel := context.WithCancel(context.Background())
	var out syncBuffer
	done := make(chan int)
	go func() {
		done <- cli.Run(ctx, []string{"watch", "status"}, cli.Env{Stdout: &out, Stderr: io.Discard})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(out.String(), `"stream":"status"`) {
		if time.Now().After(deadline) {
			t.Fatalf("no event printed: %q", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if code := <-done; code != cli.ExitOK {
		t.Fatalf("watch exit %d", code)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRuleEditsPreservePositionAndFlags(t *testing.T) {
	serve(t, os.Getuid())
	for _, args := range [][]string{
		{"rule", "add", "DOMAIN", "first.example", "DIRECT"},
		{"rule", "add", "DOMAIN", "second.example", "DIRECT"},
		{"rule", "update", "1", "IP-CIDR", "10.0.0.0/8", "REJECT", "no-resolve"},
	} {
		if code, _, stderr := run(t, "", args...); code != cli.ExitOK {
			t.Fatalf("%v: %d %s", args, code, stderr)
		}
	}
	code, out, stderr := run(t, "", "rule", "list")
	var listed protocol.RuleList
	if code != cli.ExitOK || json.Unmarshal([]byte(out), &listed) != nil {
		t.Fatalf("list: %d %s", code, stderr)
	}
	if len(listed.Rules) != 2 || listed.Rules[0].Type != "IP-CIDR" || listed.Rules[0].Params != "no-resolve" ||
		listed.Rules[1].Value != "second.example" || listed.Rules[1].Target != "DIRECT" {
		t.Fatalf("edited rules: %+v", listed.Rules)
	}
	if code, _, stderr := run(t, "", "rule", "update", "3", "MATCH", "", "DIRECT"); code != cli.ExitNotFound {
		t.Fatalf("missing index: %d %s", code, stderr)
	}

}

func TestRuleMovesPreserveOrderAndContents(t *testing.T) {
	serve(t, os.Getuid())
	for _, args := range [][]string{
		{"rule", "add", "DOMAIN", "first.example", "DIRECT"},
		{"rule", "add", "IP-CIDR", "10.0.0.0/8", "REJECT", "no-resolve"},
		{"rule", "add", "MATCH", "", "DIRECT"},
		{"rule", "move", "3", "1"},
	} {
		if code, _, stderr := run(t, "", args...); code != cli.ExitOK {
			t.Fatalf("%v: %d %s", args, code, stderr)
		}
	}
	assertRules := func(wantFirst string, wantLast string) {
		t.Helper()
		code, out, stderr := run(t, "", "rule", "list")
		var listed protocol.RuleList
		if code != cli.ExitOK || json.Unmarshal([]byte(out), &listed) != nil {
			t.Fatalf("list: %d %s", code, stderr)
		}
		if len(listed.Rules) != 3 || listed.Rules[0].Type != wantFirst || listed.Rules[2].Type != wantLast {
			t.Fatalf("order: %+v", listed.Rules)
		}
		for _, rule := range listed.Rules {
			if rule.Type == "IP-CIDR" && (rule.Params != "no-resolve" || rule.Target != "REJECT") {
				t.Fatalf("move changed contents: %+v", rule)
			}
		}
	}
	assertRules("MATCH", "IP-CIDR")
	if code, _, stderr := run(t, "", "rule", "move", "1", "3"); code != cli.ExitOK {
		t.Fatalf("move down: %d %s", code, stderr)
	}
	assertRules("DOMAIN", "MATCH")
	if code, _, stderr := run(t, "", "rule", "move", "2", "2"); code != cli.ExitOK {
		t.Fatalf("same position: %d %s", code, stderr)
	}
	for _, indices := range [][]string{{"0", "1"}, {"1", "0"}, {"4", "1"}, {"1", "4"}, {"-1", "2"}, {"x", "1"}} {
		if code, _, _ := run(t, "", append([]string{"rule", "move"}, indices...)...); code == cli.ExitOK {
			t.Fatalf("accepted indices %v", indices)
		}
		assertRules("DOMAIN", "MATCH")
	}
}

func TestNamedCategoriesAndRuleToggles(t *testing.T) {
	serve(t, os.Getuid())
	command := func(args ...string) protocol.RuleList {
		t.Helper()
		code, out, stderr := run(t, "", args...)
		if code != cli.ExitOK {
			t.Fatalf("%v: %d %s", args, code, stderr)
		}
		var listed protocol.RuleList
		if err := json.Unmarshal([]byte(out), &listed); err != nil {
			t.Fatal(err)
		}
		return listed
	}
	listed := command("rule", "add", "DOMAIN", "first.example", "DIRECT", "", "", "true", "Work")
	id := listed.Entries[0].Category.ID
	command("rule", "add", "DOMAIN", "second.example", "DIRECT", "", id, "false")
	command("rule", "category", "target", id, "REJECT")
	listed = command("rule", "add", "DOMAIN", "third.example", "DIRECT", "", id, "true")
	if listed.Rules[0].Target != "REJECT" || listed.Rules[2].Target != "DIRECT" {
		t.Fatalf("bulk target became inheritance: %+v", listed)
	}
	listed = command("rule", "category", "disable", id)
	if !listed.Rules[0].Inactive || listed.Rules[0].Disabled {
		t.Fatalf("category changed individual toggle: %+v", listed)
	}
	listed = command("rule", "category", "enable", id)
	if listed.Rules[0].Inactive || !listed.Rules[1].Inactive || !listed.Rules[1].Disabled {
		t.Fatalf("individual toggle was lost: %+v", listed)
	}
	command("rule", "enable", "2")
	command("rule", "disable", "1")
	command("rule", "category", "rename", id, "Renamed")
	command("rule", "add", "MATCH", "", "DIRECT")
	listed = command("rule", "entry-move", "2", "1")
	if listed.Rules[0].Type != "MATCH" || !listed.Rules[2].Unreachable || listed.Entries[1].Category.ID != id || listed.Entries[1].Category.Name != "Renamed" {
		t.Fatalf("category move or rename: %+v", listed)
	}
	listed = command("rule", "update", "3", "DOMAIN", "second.example", "REJECT", "", "", "true")
	if len(listed.Entries[1].Category.Rules) != 2 || listed.Rules[len(listed.Rules)-1].Category != "" {
		t.Fatalf("move out of category: %+v", listed)
	}
	command("rule", "category", "disable", "subscription")
	listed = command("rule", "category", "disable", "omihomo")
	if !listed.SubscriptionDisabled || !listed.OmihomoDisabled {
		t.Fatalf("fixed category toggle: %+v", listed)
	}
	for _, id := range []string{"subscription", "omihomo"} {
		for _, args := range [][]string{{"rule", "category", "target", id, "REJECT"}, {"rule", "category", "rename", id, "Changed"}, {"rule", "category", "remove", id}} {
			if code, _, _ := run(t, "", args...); code != cli.ExitNotFound {
				t.Fatalf("read-only category accepted %v: %d", args, code)
			}
		}
	}
	listed = command("rule", "category", "remove", id)
	if len(listed.Entries) != 4 || !listed.Rules[1].Disabled {
		t.Fatalf("ungroup lost rules or toggle: %+v", listed)
	}
}

func TestCategoriesAreCreatedWithRulesAndRemovedWhenEmpty(t *testing.T) {
	serve(t, os.Getuid())
	command := func(args ...string) protocol.RuleList {
		t.Helper()
		code, out, stderr := run(t, "", args...)
		if code != cli.ExitOK {
			t.Fatalf("%v: %d %s", args, code, stderr)
		}
		var listed protocol.RuleList
		if err := json.Unmarshal([]byte(out), &listed); err != nil {
			t.Fatal(err)
		}
		return listed
	}
	listed := command("rule", "add", "DOMAIN", "first.example", "DIRECT", "", "", "true", "First")
	old := listed.Entries[0].Category.ID
	listed = command("rule", "update", "1", "DOMAIN", "first.example", "DIRECT", "", "", "true", "Second")
	if len(listed.Entries) != 1 || listed.Entries[0].Category.ID == old || listed.Entries[0].Category.Name != "Second" || len(listed.Entries[0].Category.Rules) != 1 {
		t.Fatalf("move left an empty category: %+v", listed)
	}
	listed = command("rule", "remove", "1")
	if len(listed.Entries) != 0 || len(listed.Rules) != 0 {
		t.Fatalf("deleting the last rule kept its category: %+v", listed)
	}
	dir, err := settings.Dir()
	if err != nil {
		t.Fatal(err)
	}
	saved, err := settings.Load(dir)
	if err != nil || len(saved.Rules) != 0 {
		t.Fatalf("saved empty categories: %+v, %v", saved, err)
	}
	if code, _, _ := run(t, "", "rule", "add", "IP-CIDR", "invalid", "DIRECT", "", "", "true", "Refused"); code == cli.ExitOK {
		t.Fatal("an invalid rule created a category")
	}
	listed = command("rule", "list")
	if len(listed.Entries) != 0 {
		t.Fatalf("a refused rule left a category: %+v", listed)
	}
}

func TestExitCommandsManageExitsAndRules(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/entry":
			w.Header().Set("Content-Disposition", `attachment; filename="EntrySub"`)
			w.Write([]byte("proxies:\n  - {name: Entry-A, type: socks5, server: 198.51.100.1, port: 1080}\nproxy-groups:\n  - {name: Proxy, type: select, proxies: [Entry-A]}\nrules:\n  - MATCH,Proxy\n"))
		case "/exit":
			w.Header().Set("Content-Disposition", `attachment; filename="ExitSub"`)
			w.Write([]byte("proxies:\n  - {name: Static-NL, type: vless, server: 203.0.113.10, port: 443, uuid: 92d696db-0166-464e-91bb-b65f72b3d665}\nproxy-groups:\n  - {name: VPS, type: select, proxies: [Static-NL]}\nrules:\n  - MATCH,VPS\n"))
		}
	}))
	defer srv.Close()

	serve(t, os.Getuid(), daemon.WithTransport(srv.Client().Transport))
	if code, _, stderr := run(t, srv.URL+"/entry\n", "sub", "add"); code != cli.ExitOK {
		t.Fatalf("sub add entry: %d %s", code, stderr)
	}
	if code, _, stderr := run(t, srv.URL+"/exit\n", "sub", "add"); code != cli.ExitOK {
		t.Fatalf("sub add exit: %d %s", code, stderr)
	}
	if code, out, stderr := run(t, "", "sub", "configs", "ExitSub"); code != cli.ExitOK || !strings.Contains(out, `"Static-NL"`) || !strings.Contains(out, `"vless"`) {
		t.Fatalf("sub configs: %d %s %s", code, out, stderr)
	}
	if code, _, stderr := run(t, "", "start"); code != cli.ExitOK {
		t.Fatalf("start: %d %s", code, stderr)
	}
	if code, _, stderr := run(t, "", "exit", "add", "Work", "ExitSub", "Static-NL"); code != cli.ExitOK {
		t.Fatalf("exit add: %d %s", code, stderr)
	}
	if code, _, stderr := run(t, "", "exit", "use", "Work"); code != cli.ExitOK {
		t.Fatalf("exit use: %d %s", code, stderr)
	}
	if code, out, stderr := run(t, "", "exit", "list"); code != cli.ExitOK || !strings.Contains(out, `"active_exit":"Work"`) || !strings.Contains(out, `"exit_fail_closed":true`) {
		t.Fatalf("exit list: %d %s %s", code, out, stderr)
	}
	if code, _, stderr := run(t, "", "rule", "add", "DOMAIN-SUFFIX", "bank.test", "Work"); code != cli.ExitOK {
		t.Fatalf("rule add targeting exit: %d %s", code, stderr)
	}
	if code, _, stderr := run(t, "", "rule", "add", "DOMAIN", "work.test", "Work", "", "", "false", "Work rules"); code != cli.ExitOK {
		t.Fatalf("category rule targeting exit: %d %s", code, stderr)
	}
	if code, _, stderr := run(t, "", "rule", "add", "SUB-RULE", "(NETWORK,tcp)", "Work"); code != cli.ExitOK {
		t.Fatalf("sub-rule with the same name: %d %s", code, stderr)
	}
	if code, _, stderr := run(t, "", "set", "dns-destination", "Work"); code != cli.ExitOK {
		t.Fatalf("set exit as DNS destination: %d %s", code, stderr)
	}
	if code, _, stderr := run(t, "", "exit", "add", "Spare", "ExitSub", "Static-NL"); code != cli.ExitOK {
		t.Fatalf("add a second exit: %d %s", code, stderr)
	}
	if code, _, stderr := run(t, "", "exit", "update", "Work", "Spare", "EntrySub", "Entry-A"); code != cli.ExitState {
		t.Fatalf("rename to existing exit: %d %s", code, stderr)
	}
	code, out, stderr := run(t, "", "exit", "update", "Work", "Office", "EntrySub", "Entry-A")
	var updated protocol.Status
	if code != cli.ExitOK || json.Unmarshal([]byte(out), &updated) != nil {
		t.Fatalf("exit update: %d %s %s", code, out, stderr)
	}
	if len(updated.Exits) != 2 || updated.Exits[0] != (protocol.ExitStatus{
		Name: "Office", Subscription: "EntrySub", Config: "Entry-A", Available: true,
	}) || updated.Exits[1].Name != "Spare" || updated.ActiveExit != "Office" || updated.DNSDestination != "Office" {
		t.Fatalf("exit update changed the order or lost the active route or DNS destination: %+v", updated)
	}
	code, out, stderr = run(t, "", "rule", "list")
	var listed protocol.RuleList
	if code != cli.ExitOK || json.Unmarshal([]byte(out), &listed) != nil {
		t.Fatalf("rules after exit update: %d %s %s", code, out, stderr)
	}
	if len(listed.Entries) != 3 || listed.Entries[0].Target != "Office" ||
		listed.Entries[1].Category.Rules[0].Target != "Office" || listed.Entries[2].Target != "Work" {
		t.Fatalf("exit update lost a rule target or renamed a sub-rule: %+v", listed.Rules)
	}
	if code, out, stderr := run(t, "", "set", "exit-fail-closed", "off"); code != cli.ExitOK || !strings.Contains(out, `"exit_fail_closed":false`) {
		t.Fatalf("set exit-fail-closed off: %d %s %s", code, out, stderr)
	}
	if code, out, stderr := run(t, "", "exit", "use", "none"); code != cli.ExitOK || strings.Contains(out, `"active_exit":"Office"`) {
		t.Fatalf("exit use none: %d %s %s", code, out, stderr)
	}
	if code, _, stderr := run(t, "", "set", "dns-destination", ""); code != cli.ExitOK {
		t.Fatalf("clear explicit DNS destination: %d %s", code, stderr)
	}
	if code, _, stderr := run(t, "", "exit", "remove", "Office"); code != cli.ExitOK {
		t.Fatalf("exit remove: %d %s", code, stderr)
	}
}
