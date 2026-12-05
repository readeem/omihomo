package mixray

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/readeem/mixray/adapter/outbound"
	"github.com/readeem/mixray/adapter/xray"
	"github.com/readeem/mixray/component/resolver"
	"github.com/readeem/mixray/constant"
	"github.com/readeem/mixray/tunnel"

	"github.com/readeem/omixoro/internal/core"
	"github.com/readeem/omixoro/internal/httpcause"
	"github.com/readeem/omixoro/internal/protocol"
	"github.com/readeem/omixoro/internal/uplink"
)

type uplinkDNS struct {
	constant.ProxyAdapter
	network uplink.Network
}

func (d *uplinkDNS) DialContext(ctx context.Context, _ *constant.Metadata) (constant.Conn, error) {
	conn, err := d.network.DialDNS(ctx)
	if err != nil {
		return nil, err
	}
	return outbound.NewConn(conn, d), nil
}

type bootstrapDNS struct {
	normal   resolver.Resolver
	provider resolver.Resolver
}

func (d *bootstrapDNS) ExchangeContext(ctx context.Context, query *dns.Msg) (*dns.Msg, error) {
	if xray.IsBootstrapLookup(ctx) {
		return d.provider.ExchangeContext(ctx, query)
	}
	normal := xray.WithBootstrapLookup(ctx)
	if ctx.Value(probeDNSLookup{}) != nil {
		var cancel context.CancelFunc
		normal, cancel = context.WithTimeout(normal, 2*time.Second)
		defer cancel()
	}
	answer, err := d.normal.ExchangeContext(normal, query)
	if err == nil || ctx.Err() != nil || !uplink.Recoverable(err) {
		return answer, err
	}
	return d.provider.ExchangeContext(ctx, query)
}

type questionClient interface {
	ExchangeContext(context.Context, *dns.Msg) (*dns.Msg, error)
}

type bootstrapResolver struct {
	client questionClient
}

var _ resolver.Resolver = bootstrapResolver{}

func (r bootstrapResolver) LookupIP(ctx context.Context, host string) ([]netip.Addr, error) {
	return lookupIPs(ctx, host, r)
}
func (r bootstrapResolver) lookup(ctx context.Context, host string, typ uint16) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is4() == (typ == dns.TypeA) {
			return []netip.Addr{ip.Unmap()}, nil
		}
		return nil, resolver.ErrIPNotFound
	}
	query := new(dns.Msg)
	query.SetQuestion(dns.Fqdn(host), typ)
	answer, err := r.ExchangeContext(ctx, query)
	if err = dnsResponseError(answer, err); err != nil {
		return nil, err
	}
	ips := extractIPs(answer, typ)
	if len(ips) == 0 {
		return nil, resolver.ErrIPNotFound
	}
	return ips, nil
}
func (r bootstrapResolver) LookupIPv4(ctx context.Context, host string) ([]netip.Addr, error) {
	return r.lookup(ctx, host, dns.TypeA)
}
func (r bootstrapResolver) LookupIPv6(ctx context.Context, host string) ([]netip.Addr, error) {
	return r.lookup(ctx, host, dns.TypeAAAA)
}
func (r bootstrapResolver) ResolveECH(ctx context.Context, host string) ([]byte, error) {
	query := new(dns.Msg)
	query.SetQuestion(dns.Fqdn(host), dns.TypeHTTPS)
	answer, err := r.ExchangeContext(ctx, query)
	if err = dnsResponseError(answer, err); err != nil {
		return nil, err
	}
	return extractECH(answer)
}
func (r bootstrapResolver) ExchangeContext(ctx context.Context, query *dns.Msg) (*dns.Msg, error) {
	if len(query.Question) != 1 {
		return nil, errors.New("DNS needs one question")
	}
	return r.client.ExchangeContext(ctx, query)
}
func (r bootstrapResolver) Invalid() bool    { return true }
func (r bootstrapResolver) ClearCache()      {}
func (r bootstrapResolver) ResetConnection() {}

// The engine's batch resolver discards all but its first endpoint error and
// resets contexts. Recovery needs every failure and the recursive dial context.
type downloadDNS struct {
	proxy constant.ProxyAdapter
	magic resolver.Resolver
}

func (d downloadDNS) ExchangeContext(ctx context.Context, query *dns.Msg) (*dns.Msg, error) {
	if strings.HasSuffix(strings.ToLower(query.Question[0].Name), ".ts.net.") {
		return d.magic.ExchangeContext(ctx, query)
	}
	wire, err := query.Pack()
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, DisableKeepAlives: true}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		metadata := &constant.Metadata{NetWork: constant.TCP, Type: constant.INNER}
		if err := metadata.SetRemoteAddress(address); err != nil {
			return nil, err
		}
		return d.proxy.DialContext(ctx, metadata)
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: uplink.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	exchange := func(ctx context.Context, endpoint string) (*dns.Msg, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wire))
		if err != nil {
			return nil, err
		}
		request.Header.Set("Content-Type", "application/dns-message")
		response, err := client.Do(request)
		if err != nil {
			// A chained proxy can close before DoH responds. Only endpoint
			// bootstrap may recover through uplink DNS in this case.
			if xray.IsBootstrapLookup(ctx) && d.proxy.ProxyInfo().DialerProxy != "" &&
				(errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
				err = &net.OpError{Op: "bootstrap DNS", Net: "tcp", Err: err}
			}
			return nil, err
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return nil, httpcause.StatusError{Code: response.StatusCode}
		}
		body, err := io.ReadAll(io.LimitReader(response.Body, 65536))
		if err != nil {
			return nil, err
		}
		if len(body) >= 65536 {
			return nil, errors.New("DNS response exceeds size limit")
		}
		answer := new(dns.Msg)
		if err := answer.Unpack(body); err != nil {
			return nil, err
		}
		if answer.Id != query.Id || len(answer.Question) != 1 || answer.Question[0] != query.Question[0] {
			return nil, errors.New("DNS response does not match question")
		}
		return answer, nil
	}
	var failures []error
	if ctx.Value(probeDNSLookup{}) == nil {
		for _, endpoint := range defaultNameservers {
			answer, err := exchange(ctx, endpoint)
			if err == nil {
				return answer, nil
			}
			failures = append(failures, err)
		}
		return nil, errors.Join(failures...)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type outcome struct {
		answer *dns.Msg
		err    error
	}
	results := make(chan outcome, len(defaultNameservers))
	for _, endpoint := range defaultNameservers {
		go func() {
			answer, err := exchange(ctx, endpoint)
			results <- outcome{answer, err}
		}()
	}
	var answer *dns.Msg
	for range defaultNameservers {
		result := <-results
		if result.err != nil {
			failures = append(failures, result.err)
		} else if result.answer.Rcode == dns.RcodeSuccess {
			return result.answer, nil
		} else if answer == nil {
			answer = result.answer
		}
	}
	if answer != nil {
		return answer, nil
	}
	return nil, errors.Join(failures...)
}

// DialDownload reports connectivity failures before HTTPS begins.
func (c *Core) DialDownload(ctx context.Context, network, address string) (net.Conn, error) {
	c.mu.Lock()
	running, rt, dnsResolver := c.running, c.current, c.downloadDNS
	c.mu.Unlock()
	if !running {
		return nil, &net.OpError{Op: "dial", Net: network, Err: core.ErrNotRunning}
	}
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("downloads require TCP")
	}
	ctx, cancel := withRuntimeLifetime(ctx, rt.probeContext)
	defer cancel()
	metadata := &constant.Metadata{NetWork: constant.TCP, Type: constant.INNER, Process: constant.MihomoName}
	if err := metadata.SetRemoteAddress(address); err != nil {
		return nil, err
	}
	if !metadata.Resolved() {
		var ips []netip.Addr
		var err error
		if rt.cfg.DNSDestination == "REJECT" || (rt.cfg.DNSDestination == "" && rt.cfg.ActiveExit == "REJECT") {
			err = &net.OpError{Op: "lookup", Err: errors.New("the configured DNS destination is unavailable")}
		} else {
			ips, err = lookupIPs(ctx, metadata.Host, dnsResolver)
		}
		if err != nil {
			// Provider DNS could pick an address the running rules would reject.
			if rt.cfg.Mode == protocol.ModeRule && len(rt.rules) > 0 {
				return nil, fmt.Errorf("%w: %w", uplink.ErrDownloadRoute, err)
			}
			return nil, err
		}
		metadata.DstIP = ips[0]
	}
	c.applyMu.Lock()
	if err := rt.probeContext.Err(); err != nil {
		c.applyMu.Unlock()
		return nil, err
	}
	proxy, _, err := tunnel.ResolveTCPRoute(metadata)
	c.applyMu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := uplink.CheckDownloadAddress(metadata.DstIP); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if proxy.Type() == constant.Reject || proxy.Type() == constant.RejectDrop {
		return nil, errors.New("download rejected by the routing policy")
	}
	// Dial the address checked against the rules. HTTP still owns SNI and Host.
	destination := metadata.AddrPort()
	metadata.Host = ""
	var conn constant.Conn
	if proxy.Name() == globalGroup && rt.cfg.ActiveExit == "REJECT" {
		err = &net.OpError{Op: "dial", Net: network, Err: errors.New("the download route is blocked by an unavailable exit")}
	} else {
		conn, err = proxy.DialContext(ctx, metadata)
	}
	if stopped := rt.probeContext.Err(); stopped != nil {
		if conn != nil {
			conn.Close()
		}
		return nil, stopped
	}
	if err == nil {
		return conn, nil
	}
	if proxy.Type() == constant.Direct {
		return nil, fmt.Errorf("%w: %w", uplink.ErrDownloadRoute, err)
	}
	return nil, &uplink.DownloadDialError{Destination: destination, Cause: err}
}

func newBootstrapResolver(normal, provider resolver.Resolver) bootstrapResolver {
	return bootstrapResolver{client: &bootstrapDNS{normal: normal, provider: provider}}
}

// Mihomo's combined LookupIP replaces both underlying failures with
// ErrIPNotFound. Keep them so TLS/authentication errors cannot permit recovery.
func lookupIPs(ctx context.Context, host string, r resolver.Resolver) ([]netip.Addr, error) {
	if r == nil {
		return nil, &net.OpError{Op: "lookup", Err: core.ErrNotRunning}
	}
	ips, first := r.LookupIPv4(ctx, host)
	if len(ips) > 0 {
		return ips, nil
	}
	if ctx.Err() != nil {
		return nil, errors.Join(first, ctx.Err())
	}
	ips, second := r.LookupIPv6(ctx, host)
	if len(ips) > 0 {
		return ips, nil
	}
	if first == nil && second == nil {
		return nil, resolver.ErrIPNotFound
	}
	return nil, errors.Join(first, second)
}

type probeDNSLookup struct{}

type probeDNSAnswer struct {
	message *dns.Msg
	err     error
}

type probeDNSAnswers map[dns.Question]probeDNSAnswer

var _ resolver.Resolver = probeDNSAnswers(nil)

func (answers probeDNSAnswers) hasHost(host string) bool {
	_, ok := answers[dns.Question{Name: dns.Fqdn(strings.ToLower(host)), Qtype: dns.TypeA, Qclass: dns.ClassINET}]
	return ok
}

func (answers probeDNSAnswers) LookupIP(ctx context.Context, host string) ([]netip.Addr, error) {
	ipv4, first := answers.LookupIPv4(ctx, host)
	ipv6, second := answers.LookupIPv6(ctx, host)
	if len(ipv4)+len(ipv6) == 0 {
		return nil, errors.Join(first, second)
	}
	return append(ipv4, ipv6...), nil
}

func (answers probeDNSAnswers) lookup(ctx context.Context, host string, typ uint16) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is4() == (typ == dns.TypeA) {
			return []netip.Addr{ip.Unmap()}, nil
		}
		return nil, resolver.ErrIPNotFound
	}
	query := new(dns.Msg)
	query.SetQuestion(dns.Fqdn(host), typ)
	answer, err := answers.ExchangeContext(ctx, query)
	if err = dnsResponseError(answer, err); err != nil {
		return nil, err
	}
	ips := extractIPs(answer, typ)
	if len(ips) == 0 {
		family := "IPv4"
		if typ == dns.TypeAAAA {
			family = "IPv6"
		}
		return nil, httpcause.DNSFailure("returned no " + family + " address")
	}
	return ips, nil
}

func (answers probeDNSAnswers) LookupIPv4(ctx context.Context, host string) ([]netip.Addr, error) {
	return answers.lookup(ctx, host, dns.TypeA)
}

func (answers probeDNSAnswers) LookupIPv6(ctx context.Context, host string) ([]netip.Addr, error) {
	return answers.lookup(ctx, host, dns.TypeAAAA)
}

func (answers probeDNSAnswers) ResolveECH(ctx context.Context, host string) ([]byte, error) {
	query := new(dns.Msg)
	query.SetQuestion(dns.Fqdn(host), dns.TypeHTTPS)
	answer, err := answers.ExchangeContext(ctx, query)
	if err = dnsResponseError(answer, err); err != nil {
		return nil, err
	}
	return extractECH(answer)
}

func (answers probeDNSAnswers) ExchangeContext(_ context.Context, query *dns.Msg) (*dns.Msg, error) {
	if len(query.Question) != 1 {
		return nil, errors.New("DNS needs one question")
	}
	question := query.Question[0]
	question.Name = strings.ToLower(question.Name)
	answer, ok := answers[question]
	if !ok {
		return nil, &net.DNSError{IsNotFound: true}
	}
	return answer.message, answer.err
}

func (probeDNSAnswers) Invalid() bool    { return true }
func (probeDNSAnswers) ClearCache()      {}
func (probeDNSAnswers) ResetConnection() {}

func extractIPs(answer *dns.Msg, typ uint16) []netip.Addr {
	var ips []netip.Addr
	for _, rr := range answer.Answer {
		switch rr := rr.(type) {
		case *dns.A:
			if typ == dns.TypeA {
				if ip, ok := netip.AddrFromSlice(rr.A); ok {
					ips = append(ips, ip.Unmap())
				}
			}
		case *dns.AAAA:
			if typ == dns.TypeAAAA {
				if ip, ok := netip.AddrFromSlice(rr.AAAA); ok {
					ips = append(ips, ip)
				}
			}
		}
	}
	return ips
}

func extractECH(answer *dns.Msg) ([]byte, error) {
	for _, rr := range answer.Answer {
		if resource, ok := rr.(*dns.HTTPS); ok {
			for _, value := range resource.Value {
				if config, ok := value.(*dns.SVCBECHConfig); ok {
					return config.ECH, nil
				}
			}
		}
	}
	return nil, errors.New("no ECH config found in DNS records")
}

func dnsResponseError(answer *dns.Msg, err error) error {
	if err != nil {
		return err
	}
	if answer.Rcode != dns.RcodeSuccess {
		return httpcause.DNSFailure(dns.RcodeToString[answer.Rcode])
	}
	return nil
}

func (answers probeDNSAnswers) prepareHost(ctx context.Context, r bootstrapResolver, host string) error {
	type result struct {
		question dns.Question
		answer   probeDNSAnswer
	}
	results := make(chan result, 2)
	for _, family := range []uint16{dns.TypeA, dns.TypeAAAA} {
		query := new(dns.Msg)
		query.SetQuestion(dns.Fqdn(strings.ToLower(host)), family)
		go func() {
			msg, err := r.ExchangeContext(ctx, query)
			results <- result{query.Question[0], probeDNSAnswer{msg, err}}
		}()
	}
	for range 2 {
		result := <-results
		answers[result.question] = result.answer
	}
	_, err := answers.LookupIP(ctx, host)
	return err
}

func (answers probeDNSAnswers) prepareECH(ctx context.Context, r bootstrapResolver, host string) error {
	question := dns.Question{Name: dns.Fqdn(strings.ToLower(host)), Qtype: dns.TypeHTTPS, Qclass: dns.ClassINET}
	if _, ok := answers[question]; !ok {
		query := new(dns.Msg)
		query.SetQuestion(question.Name, dns.TypeHTTPS)
		msg, err := r.ExchangeContext(ctx, query)
		answers[question] = probeDNSAnswer{msg, err}
	}
	_, err := answers.ResolveECH(ctx, host)
	return err
}
