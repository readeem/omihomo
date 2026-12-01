// Package cli is the omixoro command: the daemon itself, and the owner's
// subcommands, which talk to the daemon's socket and keep the owner's
// settings files.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/readeem/omixoro/internal/client"
	"github.com/readeem/omixoro/internal/migration"
	"github.com/readeem/omixoro/internal/protocol"
	"github.com/readeem/omixoro/internal/settings"
)

// Set at build time with -ldflags "-X ...cli.Version=vX.Y.Z".
var Version = "dev"

// Exit codes.
const (
	ExitOK          = 0
	ExitFailure     = 1
	ExitUsage       = 2
	ExitUnreachable = 10 // no daemon answers on the socket
	ExitState       = 11 // the call contradicts the current state
	ExitNotFound    = 12
	ExitForbidden   = 13 // this account does not own the daemon
	ExitVersion     = 14 // the daemon speaks another protocol version
	ExitUnsupported = 15
	ExitRejected    = 20 // a subscription's content is not usable
	ExitFetch       = 21 // a download failed
)

// Env is what a command reads and writes besides its arguments.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

// Run executes one command line and returns its exit code. Help goes to
// stderr and exits 0 when asked for, 2 after a usage error.
func Run(ctx context.Context, args []string, env Env) int {
	if len(args) == 1 && args[0] == "--internal-export-selections" {
		return exitCode(env, migration.ExportLegacySelections(env.Stdin, env.Stdout))
	}
	root := (&app{env: env}).root()
	if err := root.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		// The flag package has already printed the error and the usage.
		return ExitUsage
	}
	return exitCode(env, root.Run(ctx))
}

type app struct{ env Env }

type usageError struct {
	cmd *ffcli.Command
	msg string
}

func (e *usageError) Error() string { return e.msg }

func usage(cmd *ffcli.Command, format string, args ...any) error {
	return &usageError{cmd: cmd, msg: fmt.Sprintf(format, args...)}
}

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func exitCode(env Env, err error) int {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return ExitOK
	}
	fmt.Fprintf(env.Stderr, "omixoro: %v\n", err)
	var (
		uerr *usageError
		xerr *exitError
		verr *client.VersionError
		perr *protocol.Error
	)
	switch {
	case errors.As(err, &uerr):
		fmt.Fprintln(env.Stderr)
		uerr.cmd.FlagSet.Usage()
		return ExitUsage
	case errors.As(err, &xerr):
		return xerr.code
	case errors.As(err, &verr):
		return ExitVersion
	case errors.As(err, &perr):
		switch perr.Code {
		case protocol.CodeBadRequest, protocol.CodeInvalid, protocol.CodeUnknownOp:
			return ExitUsage
		case protocol.CodeNotRunning, protocol.CodeConflict:
			return ExitState
		case protocol.CodeNotFound:
			return ExitNotFound
		case protocol.CodeForbidden:
			return ExitForbidden
		case protocol.CodeUnsupported:
			return ExitUnsupported
		case protocol.CodeRejected:
			return ExitRejected
		case protocol.CodeFetch:
			return ExitFetch
		}
	}
	return ExitFailure
}

func (a *app) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.env.Stderr)
	return fs
}

func (a *app) group(name, shortUsage, help string, subs ...*ffcli.Command) *ffcli.Command {
	cmd := &ffcli.Command{Name: name, ShortUsage: shortUsage, ShortHelp: help,
		FlagSet: a.flags(name), Subcommands: subs}
	cmd.Exec = func(_ context.Context, args []string) error {
		if len(args) == 0 {
			return usage(cmd, "missing command")
		}
		return usage(cmd, "unknown command %q", args[0])
	}
	return cmd
}

type request func(cmd *ffcli.Command, args []string) (op string, callArgs any, err error)

func (a *app) call(name, shortUsage, help string, req request) *ffcli.Command {
	fs := a.flags(name)
	pretty := fs.Bool("pretty", false, "indent the JSON result")
	cmd := &ffcli.Command{Name: name, ShortUsage: shortUsage, ShortHelp: help, FlagSet: fs}
	cmd.Exec = func(ctx context.Context, args []string) error {
		op, callArgs, err := req(cmd, args)
		if err != nil {
			return err
		}
		c, err := dial(ctx)
		if err != nil {
			return err
		}
		defer c.Close()
		var result json.RawMessage
		if err := c.Call(ctx, op, callArgs, &result); err != nil {
			return err
		}
		return a.print(result, *pretty)
	}
	return cmd
}

func nargs(n int, op string, args func([]string) any) request {
	return func(cmd *ffcli.Command, rest []string) (string, any, error) {
		if len(rest) != n {
			return "", nil, usage(cmd, "%s takes %d arguments, got %d", cmd.Name, n, len(rest))
		}
		if args == nil {
			return op, nil, nil
		}
		return op, args(rest), nil
	}
}

func (a *app) root() *ffcli.Command {
	root := a.group("omixoro", "omixoro <command> [flags] [args...]", "",
		a.call("status", "omixoro status [--pretty]", "show the proxy's state and settings",
			nargs(0, protocol.OpStatus, nil)),
		a.call("start", "omixoro start [--pretty]", "start the proxy", nargs(0, protocol.OpStart, nil)),
		a.call("stop", "omixoro stop [--pretty]", "stop the proxy", nargs(0, protocol.OpStop, nil)),
		a.setCommand(),
		a.applyCommand(),
		a.subCommand(),
		a.exitCommand(),
		a.downloadCommand(),
		a.ruleCommand(),
		a.groupCommand(),
		a.connCommand(),
		a.egressCommand(),
		a.watchCommand(),
		a.versionCommand(),
		a.preflightCommand(),
		a.claimCommand(),
		a.daemonCommand(),
	)
	root.LongHelp = "Every command but version, preflight, claim and daemon talks to the daemon's socket\n" +
		"and prints one JSON line. set, rule add and rule remove also save settings.json and\n" +
		"rules.json in $XDG_CONFIG_HOME/omixoro, and apply runs what they hold. Flags go before\n" +
		"arguments; -- ends the flags. OMIXORO_SOCKET points at another socket. Run\n" +
		"omixoro <command> -h for more."
	exec := root.Exec
	root.Exec = func(ctx context.Context, args []string) error {
		if len(args) == 1 && args[0] == "help" {
			return flag.ErrHelp
		}
		return exec(ctx, args)
	}
	return root
}

// edit is a command that changes the owner's settings files. Its arguments
// are checked before anything is read; the change is applied to the daemon,
// and saved only once the daemon runs it. show is the op whose result it
// prints, or "" for the daemon's status.
func (a *app) edit(name, shortUsage, help, show string, parse func(cmd *ffcli.Command, args []string) (change, error)) *ffcli.Command {
	fs := a.flags(name)
	pretty := fs.Bool("pretty", false, "indent the JSON result")
	cmd := &ffcli.Command{Name: name, ShortUsage: shortUsage, ShortHelp: help, FlagSet: fs}
	cmd.Exec = func(ctx context.Context, args []string) error {
		ch, err := parse(cmd, args)
		if err != nil {
			return err
		}
		dir, err := settings.Dir()
		if err != nil {
			return err
		}
		lock, err := settings.Lock(dir)
		if err != nil {
			return err
		}
		defer lock.Close()
		v, err := settings.Load(dir)
		if err != nil {
			return err
		}
		c, err := dial(ctx)
		if err != nil {
			return err
		}
		defer c.Close()
		if err := ch(ctx, c, &v); err != nil {
			return err
		}
		v.Rules = protocol.PruneCategories(v.Rules)
		var result json.RawMessage
		if err := c.Call(ctx, protocol.OpApply, v, &result); err != nil {
			return err
		}
		if err := settings.Save(dir, v); err != nil {
			return fmt.Errorf("the daemon runs the change, but it was not saved: %w", err)
		}
		if show != "" {
			if err := c.Call(ctx, show, nil, &result); err != nil {
				return err
			}
		}
		return a.print(result, *pretty)
	}
	return cmd
}

// change makes one edit to the owner's settings, asking c what it needs to
// check it.
type change func(ctx context.Context, c *client.Client, v *protocol.ApplyArgs) error

func (a *app) setCommand() *ffcli.Command {
	setting := func(name, value, help string, parse func(string) (change, error)) *ffcli.Command {
		return a.edit(name, fmt.Sprintf("omixoro set %s [--pretty] %s", name, value), help, "",
			func(cmd *ffcli.Command, rest []string) (change, error) {
				if len(rest) != 1 {
					return nil, usage(cmd, "set %s takes one value", name)
				}
				ch, err := parse(rest[0])
				if err != nil {
					return nil, usage(cmd, "%v", err)
				}
				return ch, nil
			})
	}
	toggle := func(name, help string, field func(*protocol.Settings) *bool) *ffcli.Command {
		return setting(name, "<on|off>", help, func(v string) (change, error) {
			if v != "on" && v != "off" {
				return nil, fmt.Errorf("set %s takes on or off", name)
			}
			return func(_ context.Context, _ *client.Client, s *protocol.ApplyArgs) error {
				*field(&s.Settings) = v == "on"
				return nil
			}, nil
		})
	}
	return a.group("set", "omixoro set <setting> [--pretty] <value>", "change a setting",
		setting("core", "<mihomo|xray>", "choose the preferred proxy transport",
			func(v string) (change, error) {
				name := protocol.CoreName(v)
				if name != protocol.CoreMihomo && name != protocol.CoreXray {
					return nil, fmt.Errorf("core must be mihomo or xray")
				}
				return func(_ context.Context, _ *client.Client, s *protocol.ApplyArgs) error {
					s.Settings.Core = name
					return nil
				}, nil
			}),
		toggle("subscription-updates", "automatically update subscriptions while the proxy is on",
			func(s *protocol.Settings) *bool { return &s.SubscriptionUpdates }),
		setting("mode", "<rule|global|direct>", "route by rules, everything through the proxy, or nothing",
			func(v string) (change, error) {
				return func(_ context.Context, _ *client.Client, s *protocol.ApplyArgs) error {
					s.Settings.Mode = protocol.Mode(v)
					return nil
				}, nil
			}),
		setting("group", "<name>", `the primary group; "" for the first selectable one`,
			func(v string) (change, error) {
				return func(ctx context.Context, c *client.Client, s *protocol.ApplyArgs) error {
					if v != "" {
						if err := checkName(ctx, c, v, true); err != nil {
							return err
						}
					}
					s.Settings.PrimaryGroup = v
					return nil
				}, nil
			}),
		setting("dns-destination", "<name>", `DoH destination; "" follows the primary group`,
			func(v string) (change, error) {
				return func(_ context.Context, _ *client.Client, s *protocol.ApplyArgs) error {
					s.Settings.DNSDestination = v
					return nil
				}, nil
			}),
		toggle("tun", "route all of the machine's traffic through the proxy",
			func(s *protocol.Settings) *bool { return &s.TUN }),
		toggle("tun-redirect", "accelerate TUN with auto-redirect",
			func(s *protocol.Settings) *bool { return &s.TUNRedirect }),
		toggle("tailscale", "let tailscaled reach its servers through the proxy",
			func(s *protocol.Settings) *bool { return &s.Tailscale }),
		toggle("tailnet-proxy", "send the tailnet to the proxy server",
			func(s *protocol.Settings) *bool { return &s.TailnetProxy }),
		setting("exit-fail-closed", "<on|off>", "reject traffic when a configured exit is unavailable",
			func(v string) (change, error) {
				if v != "on" && v != "off" {
					return nil, fmt.Errorf("set exit-fail-closed takes on or off")
				}
				return func(_ context.Context, _ *client.Client, s *protocol.ApplyArgs) error {
					s.Settings.ExitFailOpen = v == "off"
					return nil
				}, nil
			}),
	)
}

// builtinTargets are the targets every subscription has.
var builtinTargets = []string{"DIRECT", "REJECT", "REJECT-DROP"}

// While stopped, targets may be staged for a different subscription.
func checkName(ctx context.Context, c *client.Client, name string, groupOnly bool) error {
	if !groupOnly && slices.Contains(builtinTargets, name) {
		return nil
	}
	var status protocol.Status
	if err := c.Call(ctx, protocol.OpStatus, nil, &status); err != nil {
		return err
	}
	if status.State != protocol.StateOn && status.State != protocol.StateDegraded {
		return nil
	}
	if !groupOnly && slices.ContainsFunc(status.Exits, func(ex protocol.ExitStatus) bool { return ex.Name == name }) {
		return nil
	}
	var list protocol.GroupList
	if err := c.Call(ctx, protocol.OpGroups, nil, &list); err != nil {
		return err
	}
	for _, g := range list.Groups {
		if g.Name == name {
			return nil
		}
		if !groupOnly && slices.ContainsFunc(g.Members, func(p protocol.Proxy) bool { return p.Name == name }) {
			return nil
		}
	}
	if groupOnly {
		return &exitError{ExitNotFound, fmt.Errorf("no group %q", name)}
	}
	return &exitError{ExitNotFound, fmt.Errorf("the active subscription has no group or proxy %q", name)}
}

func (a *app) applyCommand() *ffcli.Command {
	return a.edit("apply", "omixoro apply [--pretty]", "run what your settings files hold", "",
		func(cmd *ffcli.Command, rest []string) (change, error) {
			if len(rest) != 0 {
				return nil, usage(cmd, "apply takes no arguments")
			}
			return func(context.Context, *client.Client, *protocol.ApplyArgs) error { return nil }, nil
		})
}

func (a *app) subCommand() *ffcli.Command {
	name := func(verb, op, help string) *ffcli.Command {
		return a.call(verb, "omixoro sub "+verb+" [--pretty] <name>", help,
			nargs(1, op, func(rest []string) any { return protocol.NameArgs{Name: rest[0]} }))
	}
	return a.group("sub", "omixoro sub <command>", "manage subscriptions",
		a.call("list", "omixoro sub list [--pretty]", "list subscriptions", nargs(0, protocol.OpSubscriptions, nil)),
		name("configs", protocol.OpSubscriptionConfigs, "list a subscription's configs"),
		a.call("add", "omixoro sub add [--pretty] < url", "add the subscription whose URL is on stdin",
			func(cmd *ffcli.Command, rest []string) (string, any, error) {
				if len(rest) != 0 {
					return "", nil, usage(cmd, "sub add reads the URL from stdin, so it never shows in a process list")
				}
				url, err := readURL(a.env.Stdin)
				if err != nil {
					return "", nil, usage(cmd, "%v", err)
				}
				return protocol.OpSubscriptionAdd, protocol.SubscriptionURLArgs{URL: url}, nil
			}),
		name("update", protocol.OpSubscriptionUpdate, "fetch a subscription again"),
		name("activate", protocol.OpSubscriptionUse, "run a subscription's config"),
		name("remove", protocol.OpSubscriptionRemove, "remove a subscription"),
	)
}

func (a *app) exitCommand() *ffcli.Command {
	listFs := a.flags("list")
	listPretty := listFs.Bool("pretty", false, "indent the JSON result")
	listCmd := &ffcli.Command{
		Name:       "list",
		ShortUsage: "omixoro exit list [--pretty]",
		ShortHelp:  "list configured exits and their availability",
		FlagSet:    listFs,
	}
	listCmd.Exec = func(ctx context.Context, rest []string) error {
		if len(rest) != 0 {
			return usage(listCmd, "exit list takes no arguments")
		}
		c, err := dial(ctx)
		if err != nil {
			return err
		}
		defer c.Close()
		var st protocol.Status
		if err := c.Call(ctx, protocol.OpStatus, nil, &st); err != nil {
			return err
		}
		exits := st.Exits
		if exits == nil {
			exits = []protocol.ExitStatus{}
		}
		raw, err := json.Marshal(struct {
			Exits          []protocol.ExitStatus `json:"exits"`
			ActiveExit     string                `json:"active_exit,omitempty"`
			ExitFailClosed bool                  `json:"exit_fail_closed"`
		}{exits, st.ActiveExit, st.ExitFailClosed})
		if err != nil {
			return err
		}
		return a.print(raw, *listPretty)
	}

	addCmd := a.edit("add", "omixoro exit add [--pretty] <name> <subscription> <config>", "add a named exit", "",
		func(cmd *ffcli.Command, rest []string) (change, error) {
			if len(rest) != 3 {
				return nil, usage(cmd, "exit add takes <name> <subscription> <config>")
			}
			ex := protocol.Exit{Name: rest[0], Subscription: rest[1], Config: rest[2]}
			return func(_ context.Context, _ *client.Client, v *protocol.ApplyArgs) error {
				if slices.ContainsFunc(v.Settings.Exits, func(e protocol.Exit) bool { return e.Name == ex.Name }) {
					return &exitError{ExitState, fmt.Errorf("exit %q already exists", ex.Name)}
				}
				v.Settings.Exits = append(v.Settings.Exits, ex)
				return nil
			}, nil
		})

	updateCmd := a.edit("update", "omixoro exit update [--pretty] <old-name> <name> <subscription> <config>", "edit a named exit", "",
		func(cmd *ffcli.Command, rest []string) (change, error) {
			if len(rest) != 4 {
				return nil, usage(cmd, "exit update takes <old-name> <name> <subscription> <config>")
			}
			name := rest[0]
			ex := protocol.Exit{Name: rest[1], Subscription: rest[2], Config: rest[3]}
			return func(_ context.Context, _ *client.Client, v *protocol.ApplyArgs) error {
				idx := slices.IndexFunc(v.Settings.Exits, func(e protocol.Exit) bool { return e.Name == name })
				if idx < 0 {
					return &exitError{ExitNotFound, fmt.Errorf("no exit %q", name)}
				}
				if name != ex.Name {
					if slices.ContainsFunc(v.Settings.Exits, func(e protocol.Exit) bool { return e.Name == ex.Name }) {
						return &exitError{ExitState, fmt.Errorf("exit %q already exists", ex.Name)}
					}
					if v.Settings.ActiveExit == name {
						v.Settings.ActiveExit = ex.Name
					}
					if v.Settings.DNSDestination == name {
						v.Settings.DNSDestination = ex.Name
					}
					retargetExitRules(v.Rules, name, ex.Name)
				}
				v.Settings.Exits[idx] = ex
				return nil
			}, nil
		})

	removeCmd := a.edit("remove", "omixoro exit remove [--pretty] <name>", "remove a named exit", "",
		func(cmd *ffcli.Command, rest []string) (change, error) {
			if len(rest) != 1 {
				return nil, usage(cmd, "exit remove takes one name")
			}
			name := rest[0]
			return func(_ context.Context, _ *client.Client, v *protocol.ApplyArgs) error {
				idx := slices.IndexFunc(v.Settings.Exits, func(e protocol.Exit) bool { return e.Name == name })
				if idx < 0 {
					return &exitError{ExitNotFound, fmt.Errorf("no exit %q", name)}
				}
				v.Settings.Exits = slices.Delete(v.Settings.Exits, idx, idx+1)
				if v.Settings.ActiveExit == name {
					v.Settings.ActiveExit = ""
				}
				return nil
			}, nil
		})

	useCmd := a.edit("use", "omixoro exit use [--pretty] <name|none>", "route default traffic through an exit, or none", "",
		func(cmd *ffcli.Command, rest []string) (change, error) {
			if len(rest) != 1 {
				return nil, usage(cmd, "exit use takes one exit name or none")
			}
			name := rest[0]
			if name == "none" {
				name = ""
			}
			return func(_ context.Context, _ *client.Client, v *protocol.ApplyArgs) error {
				if name != "" && !slices.ContainsFunc(v.Settings.Exits, func(e protocol.Exit) bool { return e.Name == name }) {
					return &exitError{ExitNotFound, fmt.Errorf("no exit %q", name)}
				}
				v.Settings.ActiveExit = name
				return nil
			}, nil
		})

	return a.group("exit", "omixoro exit <command>", "manage named exits",
		listCmd, addCmd, updateCmd, removeCmd, useCmd,
	)
}

func retargetExitRules(entries []protocol.RuleEntry, name, newName string) {
	for i, entry := range entries {
		if entry.Category != nil {
			retargetExitRules(entry.Category.Rules, name, newName)
		} else if entry.Type != "SUB-RULE" && entry.Target == name {
			entries[i].Target = newName
		}
	}
}

func (a *app) groupCommand() *ffcli.Command {
	return a.group("group", "omixoro group <command>", "list groups and choose proxies",
		a.call("list", "omixoro group list [--pretty]", "list groups and their members",
			nargs(0, protocol.OpGroups, nil)),
		a.call("select", "omixoro group select [--pretty] <group> <proxy>", "select a proxy in a group",
			nargs(2, protocol.OpSelect, func(rest []string) any {
				return protocol.SelectArgs{Group: rest[0], Proxy: rest[1]}
			})),
		a.call("test", "omixoro group test [--pretty] <group> [<proxy>...]",
			"measure delays, of every member when no proxy is named",
			func(cmd *ffcli.Command, rest []string) (string, any, error) {
				if len(rest) == 0 {
					return "", nil, usage(cmd, "group test needs a group")
				}
				return protocol.OpDelayTest, protocol.DelayArgs{Group: rest[0], Proxies: rest[1:]}, nil
			}),
	)
}

func (a *app) egressCommand() *ffcli.Command {
	var global *bool
	cmd := a.call("egress", "omixoro egress [--pretty] [--global]", "show where traffic leaves the proxy",
		nargs(0, protocol.OpEgress, func([]string) any {
			return protocol.EgressArgs{Global: *global}
		}))
	global = cmd.FlagSet.Bool("global", false, "check the global route")
	return cmd
}

func (a *app) connCommand() *ffcli.Command {
	var all *bool
	closeCmd := a.call("close", "omixoro conn close [--pretty] --all | <id>...", "close connections",
		func(cmd *ffcli.Command, rest []string) (string, any, error) {
			if *all == (len(rest) > 0) {
				return "", nil, usage(cmd, "conn close takes connection ids or --all")
			}
			if *all {
				return protocol.OpCloseConnections, protocol.CloseArgs{All: true}, nil
			}
			return protocol.OpCloseConnections, protocol.CloseArgs{IDs: rest}, nil
		})
	all = closeCmd.FlagSet.Bool("all", false, "close every connection")
	var before, session, clearedAt *uint64
	historyCmd := a.call("history", "omixoro conn history [--pretty] [--before <id>] [--session <id>] [--cleared-at <revision>]", "read a page of session history with inbound and process attribution",
		func(cmd *ffcli.Command, rest []string) (string, any, error) {
			if len(rest) != 0 {
				return "", nil, usage(cmd, "conn history takes flags only")
			}
			return protocol.OpConnectionHistory, protocol.ConnectionHistoryArgs{Before: *before, Session: *session, ClearedAt: *clearedAt}, nil
		})
	before = historyCmd.FlagSet.Uint64("before", 0, "continue from the previous page's next value")
	session = historyCmd.FlagSet.Uint64("session", 0, "require the previous page's session")
	clearedAt = historyCmd.FlagSet.Uint64("cleared-at", 0, "require the previous page's cleared_at value; a clear returns reset")
	return a.group("conn", "omixoro conn <command>", "list, close and inspect connections",
		a.call("list", "omixoro conn list [--pretty]", "list open connections with process attribution", nargs(0, protocol.OpConnections, nil)),
		a.call("clear", "omixoro conn clear [--pretty]", "clear logged closed and blocked connections", nargs(0, protocol.OpClearConnectionLog, nil)),
		closeCmd, historyCmd,
	)
}

func (a *app) versionCommand() *ffcli.Command {
	cmd := &ffcli.Command{Name: "version", ShortUsage: "omixoro version", ShortHelp: "print this client's version",
		FlagSet: a.flags("version")}
	cmd.Exec = func(_ context.Context, args []string) error {
		if len(args) != 0 {
			return usage(cmd, "version takes no arguments")
		}
		fmt.Fprintf(a.env.Stdout, "omixoro %s (protocol %d)\n", Version, protocol.Version)
		return nil
	}
	return cmd
}

func (a *app) watchCommand() *ffcli.Command {
	cmd := &ffcli.Command{Name: "watch", ShortUsage: "omixoro watch [<stream>...]",
		ShortHelp: "print pushed events as JSON lines",
		LongHelp: "Streams are status, groups, rules, subscriptions, downloads, traffic and connections; all of\nthem by default.\n" +
			`Each event prints as {"stream","data"}, or {"stream","error"} when it could not be sent.`,
		FlagSet: a.flags("watch")}
	cmd.Exec = func(ctx context.Context, streams []string) error {
		if len(streams) == 0 {
			streams = []string{protocol.StreamStatus, protocol.StreamGroups, protocol.StreamRules,
				protocol.StreamSubscriptions, protocol.StreamDownloads, protocol.StreamTraffic, protocol.StreamConnections}
		}
		c, err := dial(ctx)
		if err != nil {
			return err
		}
		defer c.Close()
		if err := c.Call(ctx, protocol.OpSubscribe, protocol.StreamsArgs{Streams: streams}, nil); err != nil {
			return err
		}
		enc := json.NewEncoder(a.env.Stdout)
		for {
			select {
			case <-ctx.Done():
				return nil
			case ev, ok := <-c.Events():
				if !ok {
					return &exitError{ExitUnreachable, errors.New("the daemon closed the connection")}
				}
				enc.Encode(struct {
					Stream string          `json:"stream"`
					Data   json.RawMessage `json:"data,omitempty"`
					Error  *protocol.Error `json:"error,omitempty"`
				}{ev.Stream, ev.Data, ev.Error})
			}
		}
	}
	return cmd
}

func readURL(stdin io.Reader) (string, error) {
	if stdin == nil {
		return "", errors.New("sub add reads the URL from stdin")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, 8192))
	if err != nil {
		return "", fmt.Errorf("read the URL from stdin: %w", err)
	}
	url := strings.TrimSpace(string(raw))
	if url == "" {
		return "", errors.New("sub add reads the URL from stdin, and it was empty")
	}
	return url, nil
}

func dial(ctx context.Context) (*client.Client, error) {
	c, err := client.Dial(ctx, client.SocketPath())
	if err != nil {
		var (
			perr *protocol.Error
			verr *client.VersionError
		)
		if errors.As(err, &perr) || errors.As(err, &verr) {
			return nil, err
		}
		return nil, &exitError{ExitUnreachable, fmt.Errorf("the daemon is not running or not installed (%w)", err)}
	}
	return c, nil
}

// An empty result prints nothing.
func (a *app) print(result json.RawMessage, pretty bool) error {
	if len(result) == 0 || string(result) == "{}" {
		return nil
	}
	var (
		buf bytes.Buffer
		err error
	)
	if pretty {
		err = json.Indent(&buf, result, "", "  ")
	} else {
		err = json.Compact(&buf, result)
	}
	if err != nil {
		return fmt.Errorf("malformed result: %w", err)
	}
	buf.WriteByte('\n')
	_, err = a.env.Stdout.Write(buf.Bytes())
	return err
}

func (a *app) downloadCommand() *ffcli.Command {
	decision := func(name string, allow bool) *ffcli.Command {
		return a.call(name, "omixoro download "+name+" <id>", "respond to one pending direct download",
			nargs(1, protocol.OpDownloadDecision, func(args []string) any { return protocol.DownloadDecisionArgs{ID: args[0], Allow: allow} }))
	}
	return a.group("download", "omixoro download <command>", "approve or decline direct downloads",
		a.call("list", "omixoro download list [--pretty]", "list downloads waiting for approval", nargs(0, protocol.OpDownloads, nil)),
		decision("allow", true), decision("deny", false))
}
