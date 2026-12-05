package mixray

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/readeem/mixray/adapter"
	"github.com/readeem/mixray/component/resolver"
	"github.com/readeem/mixray/constant"
	"github.com/readeem/mixray/tunnel"
	"github.com/readeem/mixray/tunnel/statistic"

	"github.com/readeem/omixoro/internal/core"
	"github.com/readeem/omixoro/internal/httpcause"
	"github.com/readeem/omixoro/internal/protocol"
	"github.com/readeem/omixoro/internal/uplink"
)

func (c *Core) TestDelay(ctx context.Context, group string, proxies []string, except string) (protocol.DelayResult, error) {
	if err := ctx.Err(); err != nil {
		return protocol.DelayResult{}, err
	}
	c.applyMu.Lock()
	g, err := c.group(group)
	if err != nil {
		c.applyMu.Unlock()
		return protocol.DelayResult{}, err
	}
	runtime := c.probeRuntime()
	tested := g.Proxies()
	c.applyMu.Unlock()
	ctx, cancel := withRuntimeLifetime(ctx, runtime.lifetime)
	defer cancel()
	if except != "" {
		tested = slices.DeleteFunc(slices.Clone(tested), func(p constant.Proxy) bool { return p.Name() == except })
	}
	if len(proxies) != 0 {
		members := make(map[string]constant.Proxy, len(tested))
		for _, p := range tested {
			members[p.Name()] = p
		}
		tested = make([]constant.Proxy, 0, len(proxies))
		for _, name := range proxies {
			p, ok := members[name]
			if !ok {
				return protocol.DelayResult{}, fmt.Errorf("proxy %q in group %q: %w", name, group, core.ErrNotFound)
			}
			tested = append(tested, p)
		}
	}

	result := protocol.DelayResult{Delays: make(map[string]int, len(tested)), Failures: make(map[string]string)}
	scheduling, stop := context.WithTimeout(ctx, 100*time.Second)
	defer stop()
	var mu sync.Mutex
	var pending sync.WaitGroup
schedule:
	for _, proxy := range tested {
		select {
		case c.delaySlots <- struct{}{}:
		case <-scheduling.Done():
			break schedule
		}
		if scheduling.Err() != nil {
			<-c.delaySlots
			break schedule
		}
		pending.Go(func() {
			defer func() { <-c.delaySlots }()
			delay, failure := runtime.probeDelay(ctx, proxy)
			mu.Lock()
			defer mu.Unlock()
			name := proxy.Name()
			result.Delays[name] = delay
			if failure == "" {
				delete(result.Failures, name)
			} else {
				result.Failures[name] = failure
			}
		})
	}
	pending.Wait()
	return result, ctx.Err()
}

func (p probeRuntime) probeDelay(ctx context.Context, proxy constant.Proxy) (int, string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		family  int
		delay   int
		failure string
	}
	results := make(chan result)
	for family, url := range []string{delayURL, delayIPv6URL} {
		go func() {
			delay, failure := p.measureDelay(ctx, proxy, url)
			results <- result{family, delay, failure}
		}()
	}
	var failures [2]string
	var delay int
	for range 2 {
		result := <-results
		if delay == 0 && result.delay > 0 {
			delay = result.delay
			cancel()
		}
		failures[result.family] = result.failure
	}
	if delay > 0 {
		return delay, ""
	}
	return 0, "IPv4: " + failures[0] + "\nIPv6: " + failures[1]
}

func (p probeRuntime) measureDelay(ctx context.Context, proxy constant.Proxy, url string) (int, string) {
	return core.ProbeHTTP(ctx, url, func(ctx context.Context, address string) (func(context.Context) (net.Conn, error), error) {
		metadata, err := probeMetadata(address)
		if err != nil {
			return nil, err
		}
		dial, err := p.prepare(ctx, proxy, metadata)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context) (net.Conn, error) { return dial(ctx) }, nil
	}, func(response *http.Response) error {
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return httpcause.StatusError{Code: response.StatusCode}
		}
		return nil
	})
}

func probeMetadata(address string) (*constant.Metadata, error) {
	metadata := &constant.Metadata{NetWork: constant.TCP, Type: constant.INNER}
	return metadata, metadata.SetRemoteAddress(address)
}

func (c *Core) PrepareProbe(ctx context.Context, name, address string) (func(context.Context) (net.Conn, error), error) {
	metadata, err := probeMetadata(address)
	if err != nil {
		return nil, err
	}
	metadata.SpecialProxy = name
	metadata.Process = constant.MihomoName
	c.applyMu.Lock()
	if _, _, err := c.state(); err != nil {
		c.applyMu.Unlock()
		return nil, err
	}
	runtime := c.probeRuntime()
	if name != "" && runtime.proxies[name] == nil {
		c.applyMu.Unlock()
		return nil, core.ErrNotFound
	}
	proxy, rule, err := tunnel.ResolveTCPRoute(metadata)
	observe := statistic.CaptureConnection()
	c.applyMu.Unlock()
	if err != nil {
		return nil, err
	}
	prepare, cancel := withRuntimeLifetime(ctx, runtime.lifetime)
	defer cancel()
	dial, err := runtime.prepare(prepare, proxy, metadata)
	if err != nil {
		return nil, err
	}
	return func(request context.Context) (net.Conn, error) {
		request, cancel := withRuntimeLifetime(request, runtime.lifetime)
		conn, err := dial(request)
		if err != nil {
			cancel()
			return nil, err
		}
		c.mu.Lock()
		if err := runtime.lifetime.Err(); err != nil {
			c.mu.Unlock()
			cancel()
			conn.Close()
			return nil, err
		}
		tracker := statistic.NewTCPTracker(conn, statistic.DefaultManager, metadata, rule, 0, 0, true, observe)
		c.mu.Unlock()
		closeConn := sync.OnceValue(func() error {
			cancel()
			return tracker.Close()
		})
		stop := context.AfterFunc(request, func() { _ = closeConn() })
		return &probeConn{Conn: tracker, close: func() error {
			stop()
			return closeConn()
		}}, nil
	}, nil
}

type probeConn struct {
	net.Conn
	close func() error
}

func (c *probeConn) Close() error { return c.close() }

type probeRuntime struct {
	lifetime context.Context
	dns      bootstrapResolver
	proxies  map[string]constant.Proxy
}

func (c *Core) probeRuntime() probeRuntime {
	c.mu.Lock()
	defer c.mu.Unlock()
	return probeRuntime{c.current.probeContext, c.probeDNS, tunnel.Proxies()}
}

func withRuntimeLifetime(ctx, lifetime context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(lifetime, cancel)
	if lifetime.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
	}
}

func (p probeRuntime) prepare(ctx context.Context, proxy constant.Proxy, metadata *constant.Metadata) (func(context.Context) (constant.Conn, error), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lookup, cancel := context.WithTimeout(context.WithValue(ctx, probeDNSLookup{}, true), uplink.Timeout)
	defer cancel()
	answers := make(probeDNSAnswers)
	dial, err := adapter.PrepareProbe(proxy, metadata, p.proxies, adapter.ProbeDNS{
		Resolver: answers,
		PrepareHost: func(host string) (bool, error) {
			if host == "" {
				return false, nil
			}
			if _, err := netip.ParseAddr(host); err == nil {
				return false, nil
			}
			if node, ok := resolver.DefaultHosts.Search(host, false); ok && len(node.IPs) != 0 {
				return false, nil
			}
			if !answers.hasHost(host) {
				if err := answers.prepareHost(lookup, p.dns, host); err != nil {
					return false, httpcause.ProbeDNSError{Cause: err}
				}
			}
			return true, nil
		},
		PrepareECH: func(host string) error {
			if err := answers.prepareECH(lookup, p.dns, host); err != nil {
				return httpcause.ProbeDNSError{Cause: err}
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	if err := lookup.Err(); err != nil {
		return nil, err
	}
	return func(ctx context.Context) (constant.Conn, error) {
		if err := p.lifetime.Err(); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, err := dial(ctx)
		if errors.Is(err, net.ErrClosed) && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return conn, err
	}, nil
}
