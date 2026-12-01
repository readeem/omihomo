// Package fakecore is an in-memory Core for tests and for running the daemon
// without a proxy engine. It proxies nothing: DialContext connects directly.
package fakecore

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/readeem/omihomo/internal/core"
	"github.com/readeem/omihomo/internal/core/connlog"
	"github.com/readeem/omihomo/internal/protocol"
)

// Delays are what TestDelay reports for each fixture proxy; 0 is a failure.
var Delays = map[string]int{"Tokyo": 120, "Frankfurt": 0, "Amsterdam": 85, "DIRECT": 3}

// Core is a fake core.Core with a fixed set of groups, rules and
// connections. The zero value is not usable; call New.
type Core struct {
	mu           sync.Mutex
	running      bool
	cfg          core.Config
	applyErr     error
	checkErr     error
	groups       []protocol.Group
	connections  []protocol.Connection
	history      *connlog.History
	session      uint64
	closeRecords map[string]func()
	geodata      func(core.Profile) []core.GeodataFile
}

var _ core.Core = (*Core)(nil)

// New returns a stopped fake core with the fixture loaded.
func New() *Core {
	c := &Core{}
	c.reset()
	return c
}

func (c *Core) reset() {
	member := func(name, typ string) protocol.Proxy {
		return protocol.Proxy{Name: name, Type: typ, Alive: true}
	}
	c.groups = []protocol.Group{
		{Name: "Proxy", Type: "select", Now: "Tokyo", Selectable: true, Members: []protocol.Proxy{
			member("Tokyo", "vless"), member("Frankfurt", "trojan"), member("Amsterdam", "hysteria2"),
			member("Auto", "url-test"), member("DIRECT", "direct"),
		}},
		{Name: "Auto", Type: "url-test", Now: "Amsterdam", Members: []protocol.Proxy{
			member("Tokyo", "vless"), member("Frankfurt", "trojan"), member("Amsterdam", "hysteria2"),
		}},
	}
	start := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC).UnixMilli()
	c.connections = []protocol.Connection{
		{ID: "c1", Network: "tcp", Inbound: "tun", Host: "example.com", Process: "firefox",
			ProcessStatus: protocol.ProcessResolved,
			SourceIP:      "198.18.0.1", SourcePort: 50000, DestinationIP: "93.184.215.14", DestinationPort: 443,
			Chain: "Tokyo", Rule: "Match", Upload: 1200, Download: 48000, StartedAt: start},
		{ID: "c2", Network: "udp", Inbound: "tun", Host: "dns.google",
			ProcessStatus: protocol.ProcessLookupFailed, ProcessReason: protocol.ProcessSocketNotFound,
			SourceIP: "198.18.0.1", SourcePort: 50001, DestinationIP: "8.8.8.8", DestinationPort: 443,
			Chain: "DIRECT", Rule: "DomainSuffix(google)", Upload: 300, Download: 900, StartedAt: start},
	}
}

// FailApply makes every following Apply fail with err, or succeed again
// with nil.
func (c *Core) FailApply(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.applyErr = err
}

// FailCheck makes every following Check fail with err, or succeed again
// with nil.
func (c *Core) FailCheck(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checkErr = err
}

func (c *Core) Check(ctx context.Context, cfg core.Config) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checkErr
}

// Config is the config the core last applied, and whether it is running.
func (c *Core) Config() (core.Config, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg, c.running
}

func (c *Core) Apply(ctx context.Context, cfg core.Config) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.applyErr != nil {
		if errors.Is(c.applyErr, core.ErrStopped) {
			c.closeConnections(nil)
			c.running = false
		}
		return c.applyErr
	}
	if !c.running {
		c.reset()
		c.beginHistory()
	}
	c.cfg = cfg
	c.running = true
	return nil
}

func (c *Core) Stop(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeConnections(nil)
	c.running = false
	return nil
}

func (c *Core) Groups(ctx context.Context, cfg core.Config) ([]protocol.Group, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running && len(cfg.Profile.Groups) == 0 {
		return nil, core.ErrNotRunning
	}
	out := make([]protocol.Group, len(c.groups))
	for i, g := range c.groups {
		g.Members = slices.Clone(g.Members)
		out[i] = g
	}
	return out, nil
}

func (c *Core) group(name string) *protocol.Group {
	for i := range c.groups {
		if c.groups[i].Name == name {
			return &c.groups[i]
		}
	}
	return nil
}

func (c *Core) Select(ctx context.Context, cfg core.Config, group, proxy string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running && len(cfg.Profile.Groups) == 0 {
		return core.ErrNotRunning
	}
	g := c.group(group)
	if g == nil || !g.Selectable {
		return fmt.Errorf("selectable group %q: %w", group, core.ErrNotFound)
	}
	if !slices.ContainsFunc(g.Members, func(p protocol.Proxy) bool { return p.Name == proxy }) {
		return fmt.Errorf("proxy %q in group %q: %w", proxy, group, core.ErrNotFound)
	}
	g.Now = proxy
	return nil
}

func (c *Core) TestDelay(ctx context.Context, group string, proxies []string, except string) (protocol.DelayResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running {
		return protocol.DelayResult{}, core.ErrNotRunning
	}
	g := c.group(group)
	if g == nil {
		return protocol.DelayResult{}, fmt.Errorf("group %q: %w", group, core.ErrNotFound)
	}
	out := map[string]int{}
	for _, m := range g.Members {
		if m.Name == except || len(proxies) > 0 && !slices.Contains(proxies, m.Name) {
			continue
		}
		out[m.Name] = Delays[m.Name]
	}
	for _, name := range proxies {
		if _, ok := out[name]; !ok {
			return protocol.DelayResult{}, fmt.Errorf("proxy %q in group %q: %w", name, group, core.ErrNotFound)
		}
	}
	for i := range c.groups {
		for j, m := range c.groups[i].Members {
			if d, ok := out[m.Name]; ok {
				c.groups[i].Members[j].Delay = d
				c.groups[i].Members[j].Alive = d > 0
			}
		}
	}
	result := protocol.DelayResult{Delays: out}
	for name, delay := range out {
		if delay == 0 {
			if result.Failures == nil {
				result.Failures = make(map[string]string)
			}
			result.Failures[name] = "IPv4: EOF\nIPv6: HTTP 502"
		}
	}
	return result, nil
}

func (c *Core) Rules(ctx context.Context) ([]protocol.Rule, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running {
		return nil, core.ErrNotRunning
	}
	var rules []protocol.Rule
	for _, r := range c.cfg.Profile.Rules {
		if r.Source == protocol.SourceUser {
			rules = append(rules, protocol.Rule{Type: r.Type, Value: r.Value, Target: r.Target, Params: strings.Join(r.Params, " "), Source: r.Source})
		}
	}
	return append(rules,
		protocol.Rule{Type: "DOMAIN-SUFFIX", Value: "google.com", Target: "DIRECT", Source: protocol.SourceSubscription},
		protocol.Rule{Type: "MATCH", Value: "", Target: "Proxy", Source: protocol.SourceSubscription},
	), nil
}

func (c *Core) Connections(ctx context.Context) (protocol.Connections, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := protocol.Connections{Connections: []protocol.Connection{}}
	if c.history != nil {
		out.Summary, _ = c.history.Summary()
		out.UploadTotal, out.DownloadTotal = out.Summary.Upload, out.Summary.Download
	}
	if c.running {
		out.Open = len(c.connections)
		out.Connections = slices.Clone(c.connections)
	}
	return out, nil
}

func (c *Core) ConnectionHistory(ctx context.Context, args protocol.ConnectionHistoryArgs) (protocol.ConnectionHistory, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.history == nil {
		if args.Session != 0 {
			return protocol.ConnectionHistory{}, connlog.ErrSessionChanged
		}
		return protocol.ConnectionHistory{Rows: []protocol.ConnectionHistoryRow{}}, nil
	}
	return c.history.Page(ctx, args)
}

func (c *Core) ClearConnectionLog() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.history != nil {
		c.history.Clear()
	}
}

func (c *Core) CloseConnections(ctx context.Context, ids []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running {
		return core.ErrNotRunning
	}
	c.closeConnections(ids)
	return nil
}

func (c *Core) closeConnections(ids []string) {
	c.connections = slices.DeleteFunc(c.connections, func(conn protocol.Connection) bool {
		if c.history == nil || ids != nil && !slices.Contains(ids, conn.ID) {
			return false
		}
		c.closeRecords[conn.ID]()
		delete(c.closeRecords, conn.ID)
		return true
	})
}

func (c *Core) beginHistory() {
	if c.history != nil {
		c.history.Discard()
	}
	c.session++
	c.history = connlog.New("", c.session)
	c.closeRecords = make(map[string]func(), len(c.connections))
	for _, conn := range c.connections {
		process := conn.Process
		if process == "" {
			process = "unknown"
		}
		key := connlog.Key{Process: process, ProcessStatus: conn.ProcessStatus, ProcessReason: conn.ProcessReason,
			Destination: net.JoinHostPort(conn.Host, strconv.Itoa(conn.DestinationPort)), Network: conn.Network, Inbound: conn.Inbound,
			Outbound: conn.Chain, Rule: conn.Rule}
		c.closeRecords[conn.ID] = c.history.Start(conn.ID, key, func() (int64, int64) { return conn.Upload, conn.Download }, nil)
	}
}

func (c *Core) Traffic(ctx context.Context) (protocol.Traffic, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running {
		return protocol.Traffic{}, core.ErrNotRunning
	}
	return protocol.Traffic{Up: 2048, Down: 65536}, nil
}

func (c *Core) PrepareProbe(_ context.Context, _, address string) (func(context.Context) (net.Conn, error), error) {
	return func(ctx context.Context) (net.Conn, error) {
		return c.DialContext(ctx, "tcp", address)
	}, nil
}

func (c *Core) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	c.mu.Lock()
	running := c.running
	c.mu.Unlock()
	if !running {
		return nil, core.ErrNotRunning
	}
	var d net.Dialer
	return d.DialContext(ctx, network, address)
}

// ParseLinks reads one link per line as scheme://password@server:port#name,
// enough for tests; it knows no protocol and decodes no base64.
func (c *Core) ParseLinks(data []byte) ([]map[string]any, error) {
	var out []map[string]any
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		u, err := url.Parse(line)
		if err != nil || u.Scheme == "" || u.Hostname() == "" {
			continue
		}
		port, _ := strconv.Atoi(u.Port())
		out = append(out, map[string]any{"name": u.Fragment, "type": u.Scheme, "server": u.Hostname(),
			"port": port, "password": u.User.Username()})
	}
	if len(out) == 0 {
		return nil, errors.New("no links")
	}
	return out, nil
}

// SetGeodata makes Geodata answer with need, or nothing when need is nil.
func (c *Core) SetGeodata(need func(core.Profile) []core.GeodataFile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.geodata = need
}

func (c *Core) Geodata(p core.Profile) []core.GeodataFile {
	c.mu.Lock()
	need := c.geodata
	c.mu.Unlock()
	if need == nil {
		return nil
	}
	return need(p)
}

// InstallGeodata takes any file that is not empty.
func (c *Core) InstallGeodata(f core.GeodataFile, path string, p core.Profile) error {
	info, err := os.Stat(path)
	if err == nil && info.Size() == 0 {
		err = errors.New("empty")
	}
	if err != nil {
		return err
	}
	return os.Rename(path, f.Path)
}

func (c *Core) DialDownload(ctx context.Context, network, address string) (net.Conn, error) {
	return c.DialContext(ctx, network, address)
}
