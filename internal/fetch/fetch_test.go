package fetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"github.com/readeem/omixoro/internal/testdns"
	"github.com/readeem/omixoro/internal/uplink"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const token = "s3cr3tT0ken"

// server starts a TLS server and a Fetcher that trusts it.
func server(t *testing.T, h http.HandlerFunc) (*httptest.Server, *Fetcher) {
	t.Helper()
	return serverWith(t, h, func(*http.Transport) {})
}

func serverWith(t *testing.T, h http.HandlerFunc, tweak func(*http.Transport)) (*httptest.Server, *Fetcher) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // handshakes the tests fail on purpose
	srv.StartTLS()
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tweak(tr)
	t.Cleanup(tr.CloseIdleConnections)
	return srv, New(tr)
}

func get(f *Fetcher, url string) (*Response, error) {
	return f.Get(context.Background(), Request{URL: url, AllowDirect: true, Timeout: 5 * time.Second})
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGet(t *testing.T) {
	var ua, accept atomic.Value
	srv, f := server(t, func(w http.ResponseWriter, r *http.Request) {
		ua.Store(r.Header.Get("User-Agent"))
		accept.Store(r.Header.Get("Accept"))
		w.Header().Set("Subscription-Userinfo", "upload=1; download=2")
		w.Write([]byte("proxies: []\n"))
	})
	resp, err := get(f, srv.URL+"/sub?token="+token)
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Body) != "proxies: []\n" {
		t.Errorf("body = %q", resp.Body)
	}
	if got := resp.Header.Get("Subscription-Userinfo"); got != "upload=1; download=2" {
		t.Errorf("Subscription-Userinfo = %q", got)
	}
	if ua.Load() != UserAgent {
		t.Errorf("User-Agent = %q, want %q", ua.Load(), UserAgent)
	}
	if accept.Load() != "*/*" {
		t.Errorf("Accept = %q", accept.Load())
	}
}

func TestPlainHTTPRefusedBeforeRequest(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	_, err := New(nil).Get(context.Background(), Request{URL: srv.URL + "/sub?token=" + token})
	if !errors.Is(err, ErrInsecure) {
		t.Fatalf("err = %v, want ErrInsecure", err)
	}
	if hits.Load() != 0 {
		t.Errorf("server saw %d requests", hits.Load())
	}
}

func TestRedirects(t *testing.T) {
	srv, f := server(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-https":
			http.Redirect(w, r, "/final?token="+token, http.StatusFound)
		case "/to-http":
			http.Redirect(w, r, "http://127.0.0.1:1/final?token="+token, http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop?token="+token, http.StatusFound)
		case "/final":
			w.Write([]byte("ok"))
		}
	})
	resp, err := get(f, srv.URL+"/to-https")
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Body) != "ok" {
		t.Errorf("body = %q", resp.Body)
	}
	if _, err := get(f, srv.URL+"/to-http"); !errors.Is(err, ErrInsecure) {
		t.Errorf("redirect to http: err = %v, want ErrInsecure", err)
	}
	if _, err := get(f, srv.URL+"/loop"); err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Errorf("redirect loop: err = %v", err)
	}
}

// A redirect never tells the next server where it came from: that URL
// carries the subscription's token.
func TestRedirectsSendNoReferer(t *testing.T) {
	referers := make(chan string, 4)
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		referers <- r.Header.Get("Referer")
		if r.URL.Path == "/hop" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer other.Close()
	srv, f := server(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/hop", http.StatusFound)
	})
	if _, err := get(f, srv.URL+"/s?token="+token); err != nil {
		t.Fatal(err)
	}
	close(referers)
	for ref := range referers {
		if ref != "" {
			t.Errorf("a redirect sent Referer %q", ref)
		}
	}
}

func TestTooLarge(t *testing.T) {
	const limit = 1 << 10
	big := bytes.Repeat([]byte("a"), limit+1)
	srv, f := server(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/length":
			w.Header().Set("Content-Length", strconv.Itoa(len(big)))
			w.Write(big)
		case "/chunked":
			// Flushing first sends no Content-Length.
			w.Write(big[:10])
			w.(http.Flusher).Flush()
			w.Write(big[10:])
		case "/early":
			// Announces a huge body and stalls: only the Content-Length
			// check fails this before the timeout.
			w.Header().Set("Content-Length", strconv.Itoa(1<<30))
			w.Write(big[:10])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/exact":
			w.Write(big[:limit])
		}
	})
	for _, path := range []string{"/length", "/chunked", "/early"} {
		_, err := f.Get(context.Background(), Request{URL: srv.URL + path, MaxBytes: limit, Timeout: 5 * time.Second})
		if !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: err = %v, want ErrTooLarge", path, err)
		}
	}
	resp, err := f.Get(context.Background(), Request{URL: srv.URL + "/exact", MaxBytes: limit})
	if err != nil || len(resp.Body) != limit {
		t.Errorf("body at the limit: err = %v", err)
	}
}

func TestGzip(t *testing.T) {
	plain := []byte(strings.Repeat("proxies: []\n", 100))
	small := gzipped(t, plain)
	bomb := gzipped(t, make([]byte, 8<<20))
	handler := func(w http.ResponseWriter, r *http.Request) {
		// Gzips whether or not the client asked.
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Profile-Update-Interval", "24")
		if r.URL.Path == "/bomb" {
			w.Write(bomb)
			return
		}
		w.Write(small)
	}
	transports := map[string]func(*http.Transport){
		"transport decodes": func(*http.Transport) {},
		"fetch decodes":     func(tr *http.Transport) { tr.DisableCompression = true },
	}
	for name, tweak := range transports {
		t.Run(name, func(t *testing.T) {
			srv, f := serverWith(t, handler, tweak)
			resp, err := get(f, srv.URL+"/sub")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(resp.Body, plain) {
				t.Errorf("body not decoded: %d bytes", len(resp.Body))
			}
			if ce := resp.Header.Get("Content-Encoding"); ce != "" {
				t.Errorf("Content-Encoding = %q after decoding", ce)
			}
			if resp.Header.Get("Profile-Update-Interval") != "24" {
				t.Error("headers lost")
			}
			_, err = f.Get(context.Background(), Request{URL: srv.URL + "/bomb", MaxBytes: 1 << 20, Timeout: 5 * time.Second})
			if !errors.Is(err, ErrTooLarge) {
				t.Errorf("gzip bomb: err = %v, want ErrTooLarge", err)
			}
		})
	}
}

func TestStatus(t *testing.T) {
	date := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	srv, f := server(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/seconds":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/date":
			w.Header().Set("Retry-After", date)
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	})
	cases := []struct {
		path     string
		code     int
		min, max time.Duration
	}{
		{"/missing", 404, 0, 0},
		{"/seconds", 429, 120 * time.Second, 120 * time.Second},
		{"/date", 503, 58 * time.Minute, time.Hour},
	}
	for _, c := range cases {
		_, err := get(f, srv.URL+c.path)
		var se *StatusError
		if !errors.As(err, &se) {
			t.Errorf("%s: err = %v, want *StatusError", c.path, err)
			continue
		}
		if se.Code != c.code || se.RetryAfter < c.min || se.RetryAfter > c.max {
			t.Errorf("%s: %+v, want code %d, retry after %s..%s", c.path, se, c.code, c.min, c.max)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"", 0},
		{"0", 0},
		{" 30 ", 30 * time.Second},
		{"-5", 0},
		{"1.5", 0},
		{"soon", 0},
		{"99999999", maxRetryAfter},
		{"999999999999999999999999", maxRetryAfter},
		{now.Add(90 * time.Second).Format(http.TimeFormat), 90 * time.Second},
		{now.Add(-time.Hour).Format(http.TimeFormat), 0},
		{now.Add(400 * 24 * time.Hour).Format(http.TimeFormat), maxRetryAfter},
	}
	for _, c := range cases {
		if got := retryAfter(c.in, now); got != c.want {
			t.Errorf("retryAfter(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestTimeout(t *testing.T) {
	srv, f := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/body" {
			w.Write([]byte("partial"))
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	})
	for _, path := range []string{"/headers", "/body"} {
		start := time.Now()
		_, err := f.Get(context.Background(), Request{URL: srv.URL + path, Timeout: 100 * time.Millisecond})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: err = %v, want deadline exceeded", path, err)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("%s: took %s", path, d)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err := f.Get(ctx, Request{URL: srv.URL + "/headers"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: err = %v, want context.Canceled", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGetReportsTransportCause(t *testing.T) {
	cause := errors.New("the proxy exit is unavailable")
	f := New(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, cause
	}))
	_, err := get(f, "https://example.invalid/sub?token="+token)
	if !errors.Is(err, cause) || err.Error() != "download failed: "+cause.Error() {
		t.Fatalf("Get error = %v, want the transport cause", err)
	}
}

type cancelAtEOF struct {
	io.Reader
	cancel context.CancelCauseFunc
	cause  error
}

func (b cancelAtEOF) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		b.cancel(b.cause)
	}
	return n, err
}

func TestCanceledAtBodyEOF(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(cause.Error(), func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			f := New(roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(cancelAtEOF{strings.NewReader("partial"), cancel, cause}),
				}, nil
			}))
			resp, err := f.Get(ctx, Request{URL: "https://example.invalid/sub"})
			if !errors.Is(err, cause) || resp != nil {
				t.Fatalf("Get = %v, %v; want no response and %v", resp, err, cause)
			}
		})
	}
}

func TestErrorsHideURL(t *testing.T) {
	srv, f := server(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/large":
			w.Write(make([]byte, 2048))
		case "/to-http":
			http.Redirect(w, r, "http://127.0.0.1:1/x?token="+token, http.StatusFound)
		case "/bad-location":
			w.Header().Set("Location", "https://[bad/x?token="+token)
			w.WriteHeader(http.StatusFound)
		case "/relative-bad-location":
			// Neither the request's path nor its query appears in it.
			w.Header().Set("Location", "/redirect/%zz?secret="+token)
			w.WriteHeader(http.StatusFound)
		case "/bad-length":
			conn, buf, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			fmt.Fprintf(buf, "HTTP/1.1 200 OK\r\nContent-Length: %s\r\n\r\n", r.URL.RawQuery)
			buf.Flush()
		case "/bad-gzip":
			w.Header().Set("Content-Encoding", "gzip")
			w.Write([]byte("not gzip " + token))
		case "/slow":
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	})
	closed := httptest.NewTLSServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	untrusted := New(nil) // does not trust the test certificate
	cases := []struct {
		name string
		f    *Fetcher
		url  string
	}{
		{"status", f, srv.URL + "/missing/" + token + "?token=" + token},
		{"too large", f, srv.URL + "/large?token=" + token},
		{"relative bad location", f, srv.URL + "/relative-bad-location?other=1"},
		{"redirect to http", f, srv.URL + "/to-http?token=" + token},
		{"bad location", f, srv.URL + "/bad-location?token=" + token},
		{"bad content length", f, srv.URL + "/bad-length?token=" + token},
		{"bad gzip", f, srv.URL + "/bad-gzip?token=" + token},
		{"timeout", f, srv.URL + "/slow?token=" + token},
		{"refused", f, closedURL + "/sub?token=" + token},
		{"untrusted certificate", untrusted, srv.URL + "/sub?token=" + token},
		{"userinfo", untrusted, strings.Replace(srv.URL, "https://", "https://user:"+token+"@", 1) + "/sub"},
		{"token in path", untrusted, srv.URL + "/sub/" + token},
		{"plain http", f, "http://example.com/sub?token=" + token},
		{"whitespace", f, "https://example.com/sub?token=" + token + " x"},
		{"unparsable", f, "https://[bad/sub?token=" + token},
	}
	for _, c := range cases {
		_, err := c.f.Get(context.Background(), Request{URL: c.url, MaxBytes: 1024, Timeout: 500 * time.Millisecond})
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		t.Logf("%s: %v", c.name, err)
		if strings.Contains(err.Error(), token) {
			t.Errorf("%s: error leaks the token: %v", c.name, err)
		}
		if !strings.HasPrefix(err.Error(), "download failed: ") {
			t.Errorf("%s: error = %q", c.name, err)
		}
	}
}

func TestCheckURL(t *testing.T) {
	cases := []struct {
		url string
		ok  bool
	}{
		{"https://example.com/sub?token=abc&flag=clash", true},
		{"https://user:pass@example.com:8443/api/v1/sub#frag", true},
		{"HTTPS://example.com/sub", true},
		{"https://[::1]:443/sub", true},
		{"", false},
		{"http://example.com/sub", false},
		{"ftp://example.com/sub", false},
		{"example.com/sub", false},
		{"https:///sub", false},
		{"https://:443/sub", false},
		{"https:opaque", false},
		{"https://example.com/a b", false},
		{" https://example.com/sub", false},
		{"https://example.com/sub\n", false},
		{"https://example.com/\x00", false},
		{"https://example.com/\x7f", false},
		{"https://example.com/ ", false},
		{"https://example.com/\xff", false},
		{"https://[bad/sub", false},
		{"https://example.com/" + strings.Repeat("a", maxURLBytes), false},
	}
	for _, c := range cases {
		err := CheckURL(c.url)
		if (err == nil) != c.ok {
			t.Errorf("CheckURL(%.40q) = %v, want ok=%v", c.url, err, c.ok)
		}
		if err != nil && c.url != "" && strings.Contains(err.Error(), c.url) {
			t.Errorf("CheckURL(%.40q) repeats the URL: %v", c.url, err)
		}
	}
	if err := CheckURL("http://example.com"); !errors.Is(err, ErrInsecure) {
		t.Errorf("http: err = %v, want ErrInsecure", err)
	}
}

func TestDefaultTransport(t *testing.T) {
	tr, ok := New(nil).client.Transport.(*http.Transport)
	if !ok {
		t.Fatal("default transport is not an *http.Transport")
	}
	if tr.Proxy != nil {
		t.Error("default transport uses a proxy")
	}
	if tr.TLSClientConfig == nil || tr.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Error("default transport allows TLS below 1.2")
	}
	if tr.DisableCompression {
		t.Error("default transport does not ask for gzip")
	}
}

func TestDownloadConnectivityRecovery(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "example.com" {
			t.Errorf("lost HTTPS hostname: %q", r.TLS.ServerName)
		}
		io.WriteString(w, "subscription")
	}))
	defer srv.Close()
	var proxyCalls, directCalls int
	healthy := false
	proxy := func(ctx context.Context, network, address string) (net.Conn, error) {
		proxyCalls++
		if !healthy {
			return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.ECONNREFUSED}
		}
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	direct := func(ctx context.Context, network, address string) (net.Conn, error) {
		directCalls++
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	transport := RoutedTransport(proxy, direct)
	transport.TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	f := New(transport)
	for _, up := range []bool{false, true, false, true} {
		healthy = up
		if _, err := get(f, "https://example.com/sub?token="+token); err != nil {
			t.Fatal(err)
		}
	}
	if proxyCalls != 4 || directCalls != 2 {
		t.Fatalf("proxy/direct attempts = %d/%d", proxyCalls, directCalls)
	}
}

func TestCancellingDownloadCancelsItsDial(t *testing.T) {
	for _, route := range []string{"proxy", "direct"} {
		t.Run(route, func(t *testing.T) {
			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			defer close(release)
			returned := make(chan struct{})
			blocked := func(ctx context.Context) (net.Conn, error) {
				entered <- struct{}{}
				select {
				case <-ctx.Done():
				case <-release:
				}
				close(returned)
				return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
			}
			var directCalls atomic.Int32
			transport := RoutedTransport(func(ctx context.Context, _, _ string) (net.Conn, error) {
				if route == "proxy" {
					return blocked(ctx)
				}
				return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
			}, func(ctx context.Context, _, _ string) (net.Conn, error) {
				if route == "direct" {
					return blocked(ctx)
				}
				directCalls.Add(1)
				return nil, context.Canceled
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := New(transport).Get(ctx, Request{URL: "https://example.com/sub", AllowDirect: true})
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("download did not begin dialing")
			}
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("download did not cancel")
			}
			select {
			case <-returned:
			case <-time.After(time.Second):
				t.Fatal("dial outlived the cancelled download")
			}
			if directCalls.Load() != 0 {
				t.Fatal("cancelled proxy dial started direct recovery")
			}
		})
	}
}

func TestRecoveryDoesNotRetryTLSAuthenticationOrHTTPFailures(t *testing.T) {
	for _, failure := range []error{
		errors.New("proxy authentication failed"),
		fmt.Errorf("proxy lookup: %w", fmt.Errorf("DNS lookup: %w", errors.Join(&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, &StatusError{Code: http.StatusUnauthorized}))),
		&tls.CertificateVerificationError{Err: errors.New("certificate verification failed")},
		tls.AlertError(42),
	} {
		t.Run(failure.Error(), func(t *testing.T) {
			directCalls := 0
			transport := RoutedTransport(func(context.Context, string, string) (net.Conn, error) { return nil, failure },
				func(context.Context, string, string) (net.Conn, error) {
					directCalls++
					return nil, errors.New("unexpected recovery")
				})
			_, err := get(New(transport), "https://example.com/sub?token="+token)
			if err == nil || directCalls != 0 {
				t.Fatalf("non-connectivity error allowed recovery: %v, %d", err, directCalls)
			}
		})
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		directCalls := 0
		transport := RoutedTransport(func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}, func(context.Context, string, string) (net.Conn, error) {
			directCalls++
			return nil, errors.New("unexpected recovery")
		})
		transport.TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
		_, err := get(New(transport), srv.URL)
		srv.Close()
		var response *StatusError
		if !errors.As(err, &response) || response.Code != status || directCalls != 0 {
			t.Fatalf("HTTP failure retried: %v, %d", err, directCalls)
		}
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("untrusted HTTPS was reached") }))
	defer srv.Close()
	directCalls := 0
	transport := RoutedTransport(func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}, func(context.Context, string, string) (net.Conn, error) {
		directCalls++
		return nil, errors.New("unexpected recovery")
	})
	_, err := get(New(transport), srv.URL)
	if err == nil || directCalls != 0 {
		t.Fatalf("TLS failure retried: %v, %d", err, directCalls)
	}
}

func TestDefaultDownloadsCannotReachPrivateHTTPS(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	tr := defaultTransport()
	tr.TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	_, err := get(New(tr), srv.URL+"/"+token)
	if err == nil || !strings.Contains(err.Error(), "public address") || hits.Load() != 0 {
		t.Fatalf("private HTTPS reached: err=%v hits=%d", err, hits.Load())
	}
}

func TestRedirectCannotRebindToPrivateAddress(t *testing.T) {
	for _, target := range []string{"https://example.com/private?token=" + token, "https://127.0.0.1/private?token=" + token, "https://[::ffff:127.0.0.1]/private?token=" + token} {
		t.Run(target, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/origin" {
					t.Error("private redirect received HTTP")
				}
				w.Header().Set("Location", target)
				w.WriteHeader(http.StatusFound)
			}))
			defer srv.Close()
			server := testdns.Serve(t, "127.0.0.1:0", "127.0.0.1")
			dialer := downloadDialer()
			dialer.Resolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, server.String())
			}}
			tr := defaultTransport()
			tr.DisableKeepAlives = true
			tr.TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
			var calls atomic.Int32
			tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				if calls.Add(1) == 1 {
					return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
				}
				return dialer.DialContext(ctx, network, address)
			}
			_, err := get(New(tr), "https://example.com/origin")
			if !errors.Is(err, uplink.ErrDownloadAddress) || strings.Contains(err.Error(), token) {
				t.Fatalf("redirect bypassed destination guard: %v", err)
			}
		})
	}
}

func TestDirectDownloadNeedsPermissionForEachRequest(t *testing.T) {
	var directCalls atomic.Int32
	transport := RoutedTransport(func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	}, func(context.Context, string, string) (net.Conn, error) {
		directCalls.Add(1)
		return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	})
	downloader := New(transport)
	for _, allow := range []bool{false, true, false} {
		_, err := downloader.Get(t.Context(), Request{URL: "https://example.com/sub?token=" + token, AllowDirect: allow})
		if !allow && !errors.Is(err, ErrDirectRequired) {
			t.Fatalf("missing approval error: %v", err)
		}
	}
	if directCalls.Load() != 1 {
		t.Fatalf("permission escaped its request: %d direct dials", directCalls.Load())
	}
}
