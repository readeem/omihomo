package core

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/readeem/omixoro/internal/httpcause"
)

const ProbeTimeout = 5 * time.Second

// ProbeHTTP starts the request deadline after prepare returns. inspect must
// consume any response body it needs before returning.
func ProbeHTTP(ctx context.Context, url string, prepare func(context.Context, string) (func(context.Context) (net.Conn, error), error), inspect func(*http.Response) error) (int, string) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return 0, "invalid probe URL"
	}
	dial, err := prepare(ctx, probeAddress(req.URL))
	if err != nil {
		return 0, httpcause.ProbeFailure(err, "probe preparation failed")
	}
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	began := time.Now()
	conn, err := dial(ctx)
	if err != nil {
		return 0, httpcause.ProbeFailure(err, "proxy connection failed")
	}
	defer conn.Close()
	transport := &http.Transport{
		DialContext:       func(context.Context, string, string) (net.Conn, error) { return conn, nil },
		DisableKeepAlives: true,
	}
	response, err := transport.RoundTrip(req.WithContext(ctx))
	if err != nil {
		return 0, httpcause.ProbeFailure(err, "HTTP request failed")
	}
	defer response.Body.Close()
	if err := inspect(response); err != nil {
		return 0, httpcause.ProbeFailure(err, err.Error())
	}
	return max(1, int(time.Since(began).Milliseconds())), ""
}

func probeAddress(u *url.URL) string {
	if u.Port() != "" {
		return u.Host
	}
	port := "443"
	if u.Scheme == "http" {
		port = "80"
	}
	return net.JoinHostPort(u.Hostname(), port)
}
