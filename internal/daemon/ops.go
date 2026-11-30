package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/readeem/omihomo/internal/core"
	"github.com/readeem/omihomo/internal/core/connlog"
	"github.com/readeem/omihomo/internal/protocol"
	"github.com/readeem/omihomo/internal/state"
)

// Bounds on what a client may name in one call.
const (
	maxName  = 256
	maxNames = 4096
)

func fail(code, format string, args ...any) *protocol.Error {
	return &protocol.Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func coreError(err error) *protocol.Error {
	switch {
	case errors.Is(err, core.ErrInvalid):
		return fail(protocol.CodeRejected, "%v", err)
	case errors.Is(err, core.ErrNotRunning):
		return fail(protocol.CodeNotRunning, "the proxy is not running")
	case errors.Is(err, core.ErrNotFound):
		return fail(protocol.CodeNotFound, "%v", err)
	case errors.Is(err, context.DeadlineExceeded):
		return fail(protocol.CodeCore, "timed out")
	default:
		return fail(protocol.CodeCore, "%v", err)
	}
}

func decode(raw json.RawMessage, v any) *protocol.Error {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	if err := protocol.Decode(raw, v); err != nil {
		return fail(protocol.CodeBadRequest, "invalid args: %v", err)
	}
	return nil
}

func validName(what, name string) *protocol.Error {
	if name == "" {
		return fail(protocol.CodeInvalid, "%s is empty", what)
	}
	if len(name) > maxName || strings.ContainsFunc(name, unicode.IsControl) {
		return fail(protocol.CodeInvalid, "%s is not a valid name", what)
	}
	return nil
}

func validNames(what string, names []string) *protocol.Error {
	if len(names) > maxNames {
		return fail(protocol.CodeInvalid, "too many %ss", what)
	}
	for _, n := range names {
		if err := validName(what, n); err != nil {
			return err
		}
	}
	return nil
}

func (d *server) handle(ctx context.Context, s *session, req protocol.Request) (any, *protocol.Error) {
	switch req.Op {
	case protocol.OpDownloads:
		if err := decode(req.Args, &struct{}{}); err != nil {
			return nil, err
		}
		return d.downloadList(), nil
	case protocol.OpDownloadDecision:
		var args protocol.DownloadDecisionArgs
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		return d.decideDownload(ctx, args)
	case protocol.OpStatus:
		if err := decode(req.Args, &struct{}{}); err != nil {
			return nil, err
		}
		return d.status(), nil
	case protocol.OpSubscribe, protocol.OpUnsubscribe:
		var args protocol.StreamsArgs
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		return d.subscribe(ctx, s, args.Streams, req.Op == protocol.OpSubscribe)
	case protocol.OpStart:
		if err := decode(req.Args, &struct{}{}); err != nil {
			return nil, err
		}
		return d.start(ctx)
	case protocol.OpStop:
		if err := decode(req.Args, &struct{}{}); err != nil {
			return nil, err
		}
		return d.stop(ctx)
	case protocol.OpApply:
		args := protocol.ApplyArgs{Settings: protocol.Settings{SubscriptionUpdates: true}}
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		return d.apply(ctx, args)
	case protocol.OpGroups:
		if err := decode(req.Args, &struct{}{}); err != nil {
			return nil, err
		}
		groups, err := d.core.Groups(ctx, d.groupConfig())
		if err != nil {
			return nil, coreError(err)
		}
		return protocol.GroupList{Groups: groups}, nil
	case protocol.OpSelect:
		var args protocol.SelectArgs
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		return d.selectProxy(ctx, args)
	case protocol.OpDelayTest:
		var args protocol.DelayArgs
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		return d.testDelay(ctx, args)
	case protocol.OpRules:
		if err := decode(req.Args, &struct{}{}); err != nil {
			return nil, err
		}
		return d.rules(ctx)
	case protocol.OpConnectionHistory:
		var args protocol.ConnectionHistoryArgs
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		if args.Before != 0 && args.Since != nil {
			return nil, fail(protocol.CodeInvalid, "before and since cannot be combined")
		}
		page, err := d.core.ConnectionHistory(ctx, args)
		if errors.Is(err, connlog.ErrSessionChanged) {
			return nil, fail(protocol.CodeConflict, "%v", err)
		}
		if err != nil {
			return nil, coreError(err)
		}
		return page, nil
	case protocol.OpClearConnectionLog:
		if err := decode(req.Args, &struct{}{}); err != nil {
			return nil, err
		}
		d.pubMu.Lock()
		defer d.pubMu.Unlock()
		d.core.ClearConnectionLog()
		d.broadcastConnections(ctx)
		return protocol.Empty{}, nil
	case protocol.OpConnections:
		if err := decode(req.Args, &struct{}{}); err != nil {
			return nil, err
		}
		conns, err := d.core.Connections(ctx)
		if err != nil {
			return nil, coreError(err)
		}
		return conns, nil
	case protocol.OpCloseConnections:
		var args protocol.CloseArgs
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		return d.closeConnections(ctx, args)
	case protocol.OpEgress:
		var args protocol.EgressArgs
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		return d.egress(ctx, args)
	case protocol.OpSubscriptions:
		if err := decode(req.Args, &struct{}{}); err != nil {
			return nil, err
		}
		return d.subscriptionList(), nil
	case protocol.OpSubscriptionConfigs:
		var args protocol.NameArgs
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		return d.subscriptionConfigs(args.Name)
	case protocol.OpSubscriptionAdd:
		var args protocol.SubscriptionURLArgs
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		return d.addSubscription(ctx, args.URL)
	case protocol.OpSubscriptionUpdate, protocol.OpSubscriptionUse, protocol.OpSubscriptionRemove:
		var args protocol.NameArgs
		if err := decode(req.Args, &args); err != nil {
			return nil, err
		}
		switch req.Op {
		case protocol.OpSubscriptionUpdate:
			return d.updateSubscription(ctx, args.Name)
		case protocol.OpSubscriptionUse:
			return d.activateSubscription(ctx, args.Name)
		}
		return d.removeSubscription(ctx, args.Name)
	default:
		return nil, fail(protocol.CodeUnknownOp, "unknown op %q", req.Op)
	}
}

func (d *server) status() protocol.Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	routed := []string{}
	for _, p := range bypass(d.settings) {
		routed = append(routed, p.String())
	}
	active := ""
	if sub := d.activeSub(); sub != nil {
		active = sub.Name
	}
	var choices []protocol.CoreName
	if len(d.cfg.cores) > 1 {
		choices = d.cfg.cores
	}
	return protocol.Status{
		Core:                d.preferredCore(d.settings.Core),
		CoreChoices:         choices,
		State:               d.state,
		Detail:              d.detail,
		ActiveSubscription:  active,
		PrimaryGroup:        d.settings.PrimaryGroup,
		DNSDestination:      resolve(d.profile, d.settings.DNSDestination),
		Mode:                d.settings.Mode,
		TUN:                 d.settings.TUN,
		TUNRedirect:         d.settings.TUNRedirect,
		Tailscale:           d.settings.Tailscale,
		TailscalePresent:    d.cfg.tailscalePresent(),
		TailnetProxy:        d.settings.TailnetProxy,
		SubscriptionUpdates: d.settings.SubscriptionUpdates,
		Exits:               slices.Clone(d.exitStatus),
		ActiveExit:          d.settings.ActiveExit,
		ExitFailClosed:      !d.settings.ExitFailOpen,
		StartedAt:           d.startedAt,
		TUNBypass:           routed,
	}
}

var (
	stateStreams = []string{protocol.StreamStatus, protocol.StreamGroups, protocol.StreamRules, protocol.StreamSubscriptions, protocol.StreamDownloads}

	allStreams = append(slices.Clone(stateStreams), protocol.StreamTraffic, protocol.StreamConnections)
)

func (d *server) snapshot(ctx context.Context, stream string) any {
	switch stream {
	case protocol.StreamDownloads:
		return d.downloadList()
	case protocol.StreamStatus:
		return d.status()
	case protocol.StreamGroups:
		groups, err := d.core.Groups(ctx, d.groupConfig())
		if err != nil {
			groups = []protocol.Group{}
		}
		return protocol.GroupList{Groups: groups}
	case protocol.StreamRules:
		rules, _ := d.rules(ctx)
		return rules
	case protocol.StreamSubscriptions:
		return d.subscriptionList()
	}
	return nil
}

func (d *server) publish(ctx context.Context) {
	d.pubMu.Lock()
	defer d.pubMu.Unlock()
	for _, stream := range stateStreams {
		d.publishLocked(ctx, stream, nil)
	}
}

// publishLocked pushes stream to its subscribers if it changed, and to also
// regardless. The caller holds pubMu.
func (d *server) publishLocked(ctx context.Context, stream string, also *session) {
	data := d.snapshot(ctx, stream)
	if status, ok := data.(protocol.Status); ok {
		// Clients discard their groups when the subscription or start time changes.
		if status.ActiveSubscription != d.lastStatus.ActiveSubscription || status.StartedAt != d.lastStatus.StartedAt || status.Core != d.lastStatus.Core {
			delete(d.lastPushed, protocol.StreamGroups)
		}
		d.lastStatus = status
	}
	b := d.eventLine(stream, data)
	if !bytes.Equal(d.lastPushed[stream], b) {
		d.lastPushed[stream] = b
		for _, s := range d.subscribers(stream) {
			if s != also {
				s.sendLine(b)
			}
		}
	}
	if also != nil {
		also.sendLine(b)
	}
}

// Subscribing to a state stream pushes its current value before the reply.
func (d *server) subscribe(ctx context.Context, s *session, streams []string, on bool) (any, *protocol.Error) {
	if len(streams) == 0 {
		return nil, fail(protocol.CodeInvalid, "no streams named")
	}
	for _, stream := range streams {
		if !slices.Contains(allStreams, stream) {
			return nil, fail(protocol.CodeInvalid, "unknown stream %q", stream)
		}
	}
	d.pubMu.Lock()
	defer d.pubMu.Unlock()
	var fresh []string
	d.mu.Lock()
	for _, stream := range streams {
		if on && !s.streams[stream] {
			fresh = append(fresh, stream)
		}
		if on {
			s.streams[stream] = true
		} else {
			delete(s.streams, stream)
		}
	}
	d.mu.Unlock()
	for _, stream := range fresh {
		if slices.Contains(stateStreams, stream) {
			d.publishLocked(ctx, stream, s)
		} else if stream == protocol.StreamConnections {
			if data, err := d.core.Connections(ctx); err == nil {
				s.sendLine(d.eventLine(stream, data))
			}
		}
	}
	return protocol.Empty{}, nil
}

func (d *server) setState(state, detail string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state = state
	d.detail = detail
	if state != protocol.StateOn && state != protocol.StateDegraded && d.refreshCancel != nil {
		d.refreshCancel()
	}
	switch state {
	case protocol.StateOn:
		if d.startedAt == 0 {
			d.startedAt = time.Now().UnixMilli()
		}
	case protocol.StateStopped:
		d.startedAt = 0
	}
}

func (d *server) start(ctx context.Context) (any, *protocol.Error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()
	if err := d.startLocked(ctx); err != nil {
		return nil, err
	}
	if err := d.saveRunning(true); err != nil {
		return nil, err
	}
	return d.status(), nil
}

// startLocked starts the proxy on the active profile. The caller holds
// opMu.
func (d *server) startLocked(ctx context.Context) *protocol.Error {
	d.mu.Lock()
	d.restorePending = false
	d.mu.Unlock()
	if d.running() {
		return nil
	}
	if err := checkSettings(d.settings.Settings); err != nil {
		d.setState(protocol.StateStopped, err.Message)
		d.publish(ctx)
		return err
	}
	if err := checkRules(d.settings.Rules); err != nil {
		d.setState(protocol.StateStopped, err.Message)
		d.publish(ctx)
		return err
	}
	if active := d.activeSub(); active != nil {
		p, err := d.loadProfile(*active)
		if err != nil {
			detail := "the active subscription could not be read: " + err.Error()
			d.setState(protocol.StateStopped, detail)
			d.publish(ctx)
			return fail(protocol.CodeRejected, "%s", detail)
		}
		d.mu.Lock()
		d.profile = p
		d.mu.Unlock()
		d.refreshExitStatus()
	}
	d.setState(protocol.StateStarting, "")
	d.publish(ctx)
	d.mu.Lock()
	s, p := d.settings, d.profile
	d.mu.Unlock()
	cfg := d.runConfig(s, p)
	err := d.ensureGeodata(ctx, d.core, cfg.Profile)
	if err == nil {
		err = d.core.Apply(ctx, cfg)
	}
	if err != nil {
		d.log.Error("start the proxy", "err", err)
		d.setState(protocol.StateStopped, err.Error())
		d.publish(ctx)
		return coreError(err)
	}
	d.log.Info("proxy started")
	d.setState(protocol.StateOn, "")
	d.publish(ctx)
	return nil
}

func (d *server) stop(ctx context.Context) (any, *protocol.Error) {
	resume := d.pauseRefreshes()
	defer resume()
	d.opMu.Lock()
	defer d.opMu.Unlock()
	d.mu.Lock()
	d.restorePending = false
	d.mu.Unlock()
	if err := d.core.Stop(ctx); err != nil {
		d.log.Error("stop the proxy", "err", err)
		return nil, coreError(err)
	}
	d.log.Info("proxy stopped")
	d.setState(protocol.StateStopped, "")
	d.publish(ctx)
	if err := d.saveRunning(false); err != nil {
		return nil, err
	}
	return d.status(), nil
}

// saveRunning records whether the proxy should be on after a restart.
func (d *server) saveRunning(on bool) *protocol.Error {
	d.mu.Lock()
	next := d.settings
	d.mu.Unlock()
	if next.Running == on {
		return nil
	}
	next.Running = on
	return d.saveSettings(next)
}

// saveSettings stores next and makes it current. The caller holds opMu.
func (d *server) saveSettings(next state.Settings) *protocol.Error {
	if err := d.store.SaveSettings(next); err != nil {
		d.log.Error("save the settings", "err", err)
		return fail(protocol.CodeInternal, "the settings could not be saved: %v", err)
	}
	d.mu.Lock()
	d.settings = next
	if !next.SubscriptionUpdates && d.refreshCancel != nil {
		d.refreshCancel()
	}
	d.mu.Unlock()
	return nil
}

func (d *server) commitSettings(ctx context.Context, next state.Settings, p core.Profile) *protocol.Error {
	d.mu.Lock()
	prev := d.settings
	d.mu.Unlock()
	syncHost := func(on bool) error {
		if d.cfg.tailscaleSync == nil {
			return nil
		}
		return d.cfg.tailscaleSync(ctx, on)
	}
	changed := next.Tailscale != prev.Tailscale
	revert := func(failure *protocol.Error) *protocol.Error {
		var hostErr error
		if changed && !prev.Tailscale {
			hostErr = syncHost(false)
		}
		restored := d.rollback(ctx, prev, p)
		if changed && prev.Tailscale {
			hostErr = errors.Join(hostErr, syncHost(true))
		}
		if !restored {
			d.mu.Lock()
			d.settings = next
			d.mu.Unlock()
			if changed {
				hostErr = errors.Join(hostErr, syncHost(next.Tailscale))
			}
		}
		if hostErr != nil {
			d.log.Error("restore Tailscale integration", "err", hostErr)
			failure.Message += "; restore Tailscale integration: " + hostErr.Error()
		}
		return failure
	}
	if changed && !next.Tailscale {
		if err := syncHost(false); err != nil {
			return fail(protocol.CodeCore, "Tailscale integration failed: %v", err)
		}
	}
	if err := d.reapply(ctx, next, p); err != nil {
		if changed && !next.Tailscale {
			if restore := syncHost(prev.Tailscale); restore != nil {
				err.Message += "; restore Tailscale integration: " + restore.Error()
			}
		}
		return err
	}
	if changed && next.Tailscale {
		if err := syncHost(true); err != nil {
			return revert(fail(protocol.CodeCore, "Tailscale integration failed: %v", err))
		}
	}
	if err := d.saveSettings(next); err != nil {
		return revert(err)
	}
	return nil
}

func (d *server) rollback(ctx context.Context, s state.Settings, p core.Profile) bool {
	if !d.running() {
		return true
	}
	if err := d.reapply(ctx, s, p); err != nil {
		d.log.Error("run the stored config again", "err", err.Message)
		return false
	}
	return true
}

// reapply runs next settings and profile on a running core, or checks them
// while it is stopped. A core that cannot put the previous config
// back is shown stopped. The caller holds opMu.
func (d *server) reapply(ctx context.Context, next state.Settings, p core.Profile) *protocol.Error {
	if !d.running() {
		// Nothing runs, but what is stored is what the next start runs, so
		// the core checks it, with the geodata that takes.
		cfg := d.runConfig(next, p)
		if err := d.ensureGeodata(ctx, d.core, cfg.Profile); err != nil {
			return fail(protocol.CodeFetch, "%v", err)
		}
		if err := ctx.Err(); err != nil {
			return coreError(err)
		}
		if err := d.core.Check(ctx, cfg); err != nil {
			return fail(protocol.CodeCore, "the core would not run it: %v", err)
		}
		return nil
	}
	cfg := d.runConfig(next, p)
	err := d.ensureGeodata(ctx, d.core, cfg.Profile)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = d.core.Apply(ctx, cfg)
	}
	if err != nil {
		d.log.Error("apply a change", "err", err)
		if errors.Is(err, core.ErrStopped) {
			d.setState(protocol.StateStopped, err.Error())
			d.publish(ctx)
		}
		return coreError(err)
	}
	return nil
}

// acceptContent reports why subscription content p would not run with s: it runs
// p when p is to be what runs and the proxy is on, and only checks it
// otherwise, so content that fails is never stored as one that works. The
// caller holds opMu.
func (d *server) acceptContent(ctx context.Context, s state.Settings, p core.Profile, runs bool) *protocol.Error {
	if runs && d.running() {
		return d.reapply(ctx, s, p)
	}
	cfg := d.runConfig(s, p)
	if err := d.ensureGeodata(ctx, d.core, cfg.Profile); err != nil {
		return fail(protocol.CodeFetch, "%v", err)
	}
	if err := ctx.Err(); err != nil {
		return coreError(err)
	}
	if err := d.core.Check(ctx, cfg); err != nil {
		return fail(protocol.CodeRejected, "the core would not run it: %v", err)
	}
	return nil
}

// apply runs and stores the owner's settings and rules in place of the
// current ones. Applying what is already stored changes nothing.
func (d *server) apply(ctx context.Context, args protocol.ApplyArgs) (any, *protocol.Error) {
	if err := checkSettings(args.Settings); err != nil {
		return nil, err
	}
	if err := checkRules(args.Rules); err != nil {
		return nil, err
	}
	if !args.Settings.SubscriptionUpdates {
		resume := d.pauseRefreshes()
		defer resume()
	}

	d.opMu.Lock()
	defer d.opMu.Unlock()
	d.mu.Lock()
	next, p := d.settings, d.profile
	d.mu.Unlock()

	in := args.Settings
	if in.Core == "" {
		in.Core = next.Core
	} else if err := d.checkCore(in.Core); err != nil {
		return nil, err
	}
	rules := protocol.PruneCategories(args.Rules)
	current := next.Settings
	current.Core = in.Core
	current.SubscriptionUpdates = in.SubscriptionUpdates
	if reflect.DeepEqual(in, current) && reflect.DeepEqual(rules, next.Rules) && d.preferredCore(in.Core) == d.preferredCore(next.Core) {
		if !reflect.DeepEqual(in, next.Settings) {
			next.Settings = in
			if err := d.saveSettings(next); err != nil {
				return nil, err
			}
			d.refreshExitStatus()
			d.publish(ctx)
		}
		return d.status(), nil
	}
	d.mu.Lock()
	subs := slices.Clone(d.subs.List)
	activeName := ""
	if sub := d.activeSub(); sub != nil {
		activeName = sub.Name
	}
	d.mu.Unlock()
	effectiveProfile, _, _ := applyExits(state.Settings{Settings: in, Rules: rules}, activeName, p, subs, d.loadProfile)
	if dns := resolve(effectiveProfile, in.DNSDestination); dns != "" && (dns == "GLOBAL" || !(slices.ContainsFunc(effectiveProfile.Groups, func(g core.Group) bool { return g.Name == dns }) || slices.ContainsFunc(effectiveProfile.Proxies, func(px core.Proxy) bool { return px.Name == dns }))) {
		return nil, fail(protocol.CodeNotFound, "DNS destination %q is unavailable in the active subscription", in.DNSDestination)
	}
	// Only turning Tailscale on needs tailscaled, so settings that keep it on
	// still apply after tailscaled is gone.
	if (in.Tailscale && !next.Tailscale || in.TailnetProxy && !next.TailnetProxy) && !d.cfg.tailscalePresent() {
		return nil, fail(protocol.CodeConflict, "tailscaled is not installed")
	}
	next.Settings, next.Rules = in, rules
	if err := d.commitSettings(ctx, next, p); err != nil {
		return nil, err
	}
	d.refreshExitStatus()
	d.publish(ctx)
	return d.status(), nil
}

func checkSettings(s protocol.Settings) *protocol.Error {
	if s.DNSDestination != "" {
		if err := validName("DNS destination", s.DNSDestination); err != nil {
			return err
		}
	}
	if s.CategoryTargets != (protocol.CategoryTargets{}) {
		return fail(protocol.CodeInvalid, "legacy category_targets are no longer supported; remove category_targets from settings.json before applying")
	}

	switch s.Mode {
	case protocol.ModeRule, protocol.ModeGlobal, protocol.ModeDirect:
	default:
		return fail(protocol.CodeInvalid, "mode must be rule, global or direct")
	}
	if err := checkExits(s.Exits, s.ActiveExit); err != nil {
		return err
	}
	if s.PrimaryGroup != "" {
		return validName("primary group", s.PrimaryGroup)
	}
	return nil
}

func (d *server) selectProxy(ctx context.Context, args protocol.SelectArgs) (any, *protocol.Error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()
	if err := validName("group", args.Group); err != nil {
		return nil, err
	}
	if err := validName("proxy", args.Proxy); err != nil {
		return nil, err
	}
	if err := d.core.Select(ctx, d.groupConfig(), args.Group, args.Proxy); err != nil {
		return nil, coreError(err)
	}
	d.publish(ctx)
	groups, err := d.core.Groups(ctx, d.groupConfig())
	if err != nil {
		return nil, coreError(err)
	}
	for _, g := range groups {
		if g.Name == args.Group {
			return g, nil
		}
	}
	return nil, fail(protocol.CodeNotFound, "group %q is gone", args.Group)
}

func (d *server) testDelay(ctx context.Context, args protocol.DelayArgs) (any, *protocol.Error) {
	if err := validName("group", args.Group); err != nil {
		return nil, err
	}
	if err := validNames("proxy", args.Proxies); err != nil {
		return nil, err
	}
	if args.Except != "" {
		if err := validName("proxy", args.Except); err != nil {
			return nil, err
		}
		if len(args.Proxies) > 0 {
			return nil, fail(protocol.CodeInvalid, "except requires a whole-group test")
		}
	}
	delays, err := d.core.TestDelay(ctx, args.Group, args.Proxies, args.Except)
	if err != nil {
		return nil, coreError(err)
	}
	return protocol.DelayResult{Delays: delays}, nil
}

func (d *server) rules(ctx context.Context) (protocol.RuleList, *protocol.Error) {
	d.mu.Lock()
	s, p, subs := d.settings, d.profile, slices.Clone(d.subs.List)
	activeName := ""
	if sub := d.activeSub(); sub != nil {
		activeName = sub.Name
	}
	d.mu.Unlock()

	primary := core.PrimaryGroup(p.Groups, s.PrimaryGroup)
	effectiveProfile, activeExit, _ := applyExits(s, activeName, p, subs, d.loadProfile)
	_, out := compileRules(s.Rules, effectiveProfile)
	cfg := d.runConfig(s, p)
	for _, r := range core.IntegrationRules(cfg) {
		out = append(out, protocol.Rule{Type: r.Type, Value: r.Value, Target: r.Target, Params: strings.Join(r.Params, " "),
			Source: protocol.SourceOmihomo, Category: "omihomo", Disabled: s.OmihomoRulesDisabled, Inactive: s.OmihomoRulesDisabled})
	}
	for _, r := range rewriteSubscriptionRules(p.Rules, primary, activeExit) {
		out = append(out, protocol.Rule{Type: r.Type, Value: r.Value, Target: r.Target, Params: strings.Join(r.Params, " "),
			Source: protocol.SourceSubscription, Category: "subscription", Disabled: s.SubscriptionRulesDisabled, Inactive: s.SubscriptionRulesDisabled})
	}
	caught := false
	for i := range out {
		if out[i].Inactive {
			continue
		}
		out[i].Unreachable = caught
		if out[i].Type == "MATCH" {
			caught = true
		}
	}
	sets := make([]string, 0, len(p.RuleSets))
	for _, set := range p.RuleSets {
		sets = append(sets, set.Name)
	}
	return protocol.RuleList{Rules: out, Entries: s.Rules, OmihomoDisabled: s.OmihomoRulesDisabled,
		SubscriptionDisabled: s.SubscriptionRulesDisabled, RuleSets: sets, SubRules: slices.Sorted(maps.Keys(p.SubRules))}, nil
}

func (d *server) closeConnections(ctx context.Context, args protocol.CloseArgs) (any, *protocol.Error) {
	if args.All == (len(args.IDs) > 0) {
		return nil, fail(protocol.CodeInvalid, "name either connection ids or all")
	}
	ids := args.IDs
	if args.All {
		ids = nil
	} else if err := validNames("connection id", ids); err != nil {
		return nil, err
	}
	if err := d.core.CloseConnections(ctx, ids); err != nil {
		return nil, coreError(err)
	}
	return protocol.Empty{}, nil
}

func (d *server) egress(ctx context.Context, args protocol.EgressArgs) (any, *protocol.Error) {
	if !d.running() {
		return nil, fail(protocol.CodeNotRunning, "the proxy is not running")
	}
	dial := d.core.DialContext
	if args.Global {
		dial = func(ctx context.Context, _, address string) (net.Conn, error) {
			return d.core.DialProxy(ctx, "GLOBAL", address)
		}
	}
	var hopDial func(context.Context, string, string) (net.Conn, error)
	if args.Group != "" || args.Proxy != "" {
		if err := validName("group", args.Group); err != nil {
			return nil, err
		}
		if err := validName("proxy", args.Proxy); err != nil {
			return nil, err
		}
		groups, err := d.core.Groups(ctx, d.groupConfig())
		if err != nil {
			return nil, coreError(err)
		}
		if !slices.ContainsFunc(groups, func(g protocol.Group) bool {
			return g.Name == args.Group && slices.ContainsFunc(g.Members, func(p protocol.Proxy) bool { return p.Name == args.Proxy })
		}) {
			return nil, fail(protocol.CodeNotFound, "proxy %q in group %q is unavailable", args.Proxy, args.Group)
		}
		hopDial = func(ctx context.Context, _, address string) (net.Conn, error) {
			return d.core.DialProxy(ctx, args.Proxy, address)
		}
		if !args.Global {
			dial, hopDial = hopDial, nil
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var hop protocol.Egress
	var wg sync.WaitGroup
	if hopDial != nil {
		wg.Go(func() { hop, _ = d.checkEgress(ctx, hopDial) })
	}
	egress, err := d.checkEgress(ctx, dial)
	wg.Wait()
	if hop.IP != "" {
		egress.Hop = &hop
	} else if err != nil {
		return nil, fail(protocol.CodeCore, "egress check failed: %v", err)
	}
	return egress, nil
}

func (d *server) checkEgress(ctx context.Context, dial func(context.Context, string, string) (net.Conn, error)) (protocol.Egress, error) {
	client := &http.Client{
		Transport:     &http.Transport{DialContext: dial, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	var ipv4, ipv6 protocol.Egress
	var err4, err6 error
	var wg sync.WaitGroup
	wg.Go(func() { ipv4, err4 = probeEgress(ctx, client, d.cfg.egressURL, true) })
	if d.cfg.ipv6EgressURL != "" {
		wg.Go(func() { ipv6, err6 = probeEgress(ctx, client, d.cfg.ipv6EgressURL, false) })
	}
	wg.Wait()

	switch {
	case err4 == nil:
		ipv4.IPv6 = ipv6.IP
		return ipv4, nil
	case ipv6.IP != "":
		ipv6.IPv6 = ipv6.IP
		return ipv6, nil
	default:
		return protocol.Egress{}, errors.Join(err4, err6)
	}
}

func probeEgress(ctx context.Context, client *http.Client, url string, ipv4 bool) (protocol.Egress, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return protocol.Egress{}, err
	}
	began := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return protocol.Egress{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return protocol.Egress{}, errors.New(resp.Status)
	}
	ip, err := traceIP(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return protocol.Egress{}, err
	}
	if ip.Is4() != ipv4 {
		return protocol.Egress{}, fmt.Errorf("the trace returned an address from the wrong family")
	}
	return protocol.Egress{IP: ip.String(), Latency: max(1, int(time.Since(began).Milliseconds()))}, nil
}

func traceIP(r io.Reader) (netip.Addr, error) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		value, ok := strings.CutPrefix(scanner.Text(), "ip=")
		if !ok {
			continue
		}
		addr, err := netip.ParseAddr(strings.TrimSpace(value))
		if err != nil || addr.Zone() != "" {
			return netip.Addr{}, errors.New("the trace has no valid address")
		}
		return addr.Unmap(), nil
	}
	return netip.Addr{}, errors.New("the trace has no address")
}
