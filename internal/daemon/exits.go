package daemon

import (
	"maps"
	"slices"
	"strings"

	"github.com/readeem/omixoro/internal/core"
	"github.com/readeem/omixoro/internal/protocol"
	"github.com/readeem/omixoro/internal/state"
)

const maxExits = 64

var reservedExitNames = []string{"DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL"}

func checkExits(exits []protocol.Exit, activeExit string) *protocol.Error {
	if len(exits) > maxExits {
		return fail(protocol.CodeInvalid, "at most %d exits", maxExits)
	}
	seen := map[string]bool{}
	for _, ex := range exits {
		if err := validName("exit name", ex.Name); err != nil {
			return err
		}
		if ex.Name != strings.TrimSpace(ex.Name) || strings.Contains(ex.Name, ",") {
			return fail(protocol.CodeInvalid, "exit name %q cannot have surrounding space or a comma", ex.Name)
		}
		if slices.Contains(reservedExitNames, ex.Name) {
			return fail(protocol.CodeInvalid, "exit name %q is reserved", ex.Name)
		}
		if seen[ex.Name] {
			return fail(protocol.CodeInvalid, "exit %q is defined twice", ex.Name)
		}
		seen[ex.Name] = true
		if err := validName("exit subscription", ex.Subscription); err != nil {
			return err
		}
		if err := validName("exit config", ex.Config); err != nil {
			return err
		}
	}
	if activeExit != "" {
		if err := validName("active exit", activeExit); err != nil {
			return err
		}
		if !seen[activeExit] {
			return fail(protocol.CodeInvalid, "active exit %q is not defined", activeExit)
		}
	}
	return nil
}

func applyExits(s state.Settings, p core.Profile, subs state.Subscriptions, load func(state.Subscription) (core.Profile, error)) (core.Profile, map[string]string, []protocol.ExitStatus) {
	if len(s.Exits) == 0 {
		return p, nil, nil
	}

	out := p
	out.Proxies = slices.Clone(p.Proxies)
	primary := core.PrimaryGroup(p.Groups, s.PrimaryGroup)

	subByName := make(map[string]state.Subscription, len(subs.List))
	loaded := map[string]core.Profile{}
	loadedErr := map[string]error{}
	for _, sub := range subs.List {
		subByName[sub.Name] = sub
		if sub.ID == subs.Active {
			loaded[sub.Name] = p
		}
	}

	statuses := make([]protocol.ExitStatus, 0, len(s.Exits))
	// A present but empty target keeps owner rules from falling through to a same-named proxy.
	targets := make(map[string]string, len(s.Exits))
	for _, ex := range s.Exits {
		st := protocol.ExitStatus{Name: ex.Name, Subscription: ex.Subscription, Config: ex.Config}
		target := ""
		sub, exists := subByName[ex.Subscription]
		switch {
		case hasTarget(p, ex.Name):
			st.Error = "name conflicts with the active subscription"
		case !exists:
			st.Error = "subscription not found"
		case primary == "":
			st.Error = "active subscription has no primary group"
		default:
			subProf, cached := loaded[ex.Subscription]
			err := loadedErr[ex.Subscription]
			if !cached && err == nil {
				subProf, err = load(sub)
				loaded[ex.Subscription], loadedErr[ex.Subscription] = subProf, err
			}
			if err != nil {
				st.Error = "subscription could not be read"
			} else {
				name := resolve(subProf, ex.Config)
				idx := slices.IndexFunc(subProf.Proxies, func(px core.Proxy) bool { return px.Name == name })
				if idx < 0 {
					st.Error = "config not found in subscription"
				} else {
					px := subProf.Proxies[idx]
					options := maps.Clone(px.Options)
					if options == nil {
						options = map[string]any{}
					}
					options["dialer-proxy"] = primary
					out.Proxies = append(out.Proxies, core.Proxy{Name: ex.Name, Type: px.Type, Options: options})
					st.Available = true
					target = ex.Name
				}
			}
		}

		if !st.Available && !s.ExitFailOpen {
			st.FailClosed = true
			target = "REJECT"
		}
		targets[ex.Name] = target
		statuses = append(statuses, st)
	}
	return out, targets, statuses
}

func (d *server) subscriptionConfigs(name string) (any, *protocol.Error) {
	sub, perr := d.findSub(name)
	if perr != nil {
		return nil, perr
	}
	d.mu.Lock()
	active := d.subs.Active == sub.ID
	p := d.profile
	d.mu.Unlock()

	if !active {
		var err error
		p, err = d.loadProfile(sub)
		if err != nil {
			return nil, fail(protocol.CodeRejected, "%s cannot be read: %v", sub.Name, err)
		}
	}
	configs := make([]protocol.SubscriptionConfig, 0, len(p.Proxies))
	for _, px := range p.Proxies {
		configs = append(configs, protocol.SubscriptionConfig{Name: px.Name, Type: px.Type, Label: px.Label()})
	}
	return protocol.SubscriptionConfigList{Configs: configs}, nil
}

func (d *server) exitUsedSub(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.ContainsFunc(d.settings.Exits, func(ex protocol.Exit) bool { return ex.Subscription == name })
}

func (d *server) refreshExitStatus() {
	d.mu.Lock()
	s, p, subs := d.settings, d.profile, d.subs
	d.mu.Unlock()
	_, _, statuses := applyExits(s, p, subs, d.loadProfile)
	d.mu.Lock()
	d.exitStatus = statuses
	d.mu.Unlock()
}
