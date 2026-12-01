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

// applyExits attaches synthesized exit outbounds (or hidden REJECT groups when
// fail-closed) to a copy of p, returning the updated profile, the effective
// active exit name (empty if none is active or synthesized), and per-exit status.
func applyExits(
	s state.Settings,
	activeSubName string,
	p core.Profile,
	subs []state.Subscription,
	load func(state.Subscription) (core.Profile, error),
) (core.Profile, string, []protocol.ExitStatus) {
	if len(s.Exits) == 0 {
		return p, "", nil
	}

	out := p
	out.Proxies = slices.Clone(p.Proxies)
	out.Groups = slices.Clone(p.Groups)

	primary := core.PrimaryGroup(p.Groups, s.PrimaryGroup)

	taken := map[string]bool{}
	for _, px := range p.Proxies {
		taken[px.Name] = true
	}
	for _, g := range p.Groups {
		taken[g.Name] = true
	}

	subByName := map[string]state.Subscription{}
	for _, sub := range subs {
		subByName[sub.Name] = sub
	}
	loaded := map[string]core.Profile{}
	loadedErr := map[string]error{}
	if activeSubName != "" {
		loaded[activeSubName] = p
	}

	statuses := make([]protocol.ExitStatus, 0, len(s.Exits))
	synthesized := map[string]bool{}

	for _, ex := range s.Exits {
		st := protocol.ExitStatus{
			Name:         ex.Name,
			Subscription: ex.Subscription,
			Config:       ex.Config,
		}
		if taken[ex.Name] {
			st.Error = "name conflicts with the active subscription"
			statuses = append(statuses, st)
			continue
		}

		sub, ok := subByName[ex.Subscription]
		if !ok {
			st.Error = "subscription not found"
		} else {
			subProf, cached := loaded[ex.Subscription]
			err := loadedErr[ex.Subscription]
			if !cached && err == nil {
				subProf, err = load(sub)
				if err != nil {
					loadedErr[ex.Subscription] = err
				} else {
					loaded[ex.Subscription] = subProf
				}
			}
			if err != nil {
				st.Error = "subscription could not be read"
			} else {
				resolvedName := resolve(subProf, ex.Config)
				idx := slices.IndexFunc(subProf.Proxies, func(px core.Proxy) bool { return px.Name == resolvedName })
				if idx < 0 {
					st.Error = "config not found in subscription"
				} else if primary == "" {
					st.Error = "active subscription has no primary group"
				} else {
					src := subProf.Proxies[idx]
					opts := maps.Clone(src.Options)
					if opts == nil {
						opts = map[string]any{}
					}
					opts["dialer-proxy"] = primary
					out.Proxies = append(out.Proxies, core.Proxy{
						Name:    ex.Name,
						Type:    src.Type,
						Options: opts,
					})
					st.Available = true
					synthesized[ex.Name] = true
				}
			}
		}

		if !st.Available && !s.ExitFailOpen {
			out.Groups = append(out.Groups, core.Group{
				Name:    ex.Name,
				Type:    "select",
				Members: []string{"REJECT"},
				Options: map[string]any{"hidden": true},
			})
			st.FailClosed = true
			synthesized[ex.Name] = true
		}

		statuses = append(statuses, st)
	}

	activeExit := ""
	if s.ActiveExit != "" && synthesized[s.ActiveExit] {
		activeExit = s.ActiveExit
	}
	return out, activeExit, statuses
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
	s, p, subs := d.settings, d.profile, slices.Clone(d.subs.List)
	activeName := ""
	if sub := d.activeSub(); sub != nil {
		activeName = sub.Name
	}
	d.mu.Unlock()
	_, _, statuses := applyExits(s, activeName, p, subs, d.loadProfile)
	d.mu.Lock()
	d.exitStatus = statuses
	d.mu.Unlock()
}
