package httpcause

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"syscall"

	miTLS "github.com/metacubex/tls"
)

type StatusError struct{ Code int }

func (e StatusError) Error() string             { return fmt.Sprintf("HTTP %d", e.Code) }
func (e StatusError) HTTPStatus() (int, string) { return e.Code, "" }

type DNSFailure string

func (e DNSFailure) Error() string { return "DNS " + string(e) }

type ProbeDNSError struct{ Cause error }

func (e ProbeDNSError) Error() string { return "proxy DNS: " + e.Cause.Error() }
func (e ProbeDNSError) Unwrap() error { return e.Cause }

func ProbeFailure(err error, fallback string) string {
	err = WithoutURL(err)
	if e, ok := errors.AsType[ProbeDNSError](err); ok {
		return "proxy DNS: " + ProbeFailure(e.Cause, "lookup failed")
	}
	if joined, ok := errors.AsType[interface {
		error
		Unwrap() []error
	}](err); ok {
		var reasons []string
		for _, failure := range joined.Unwrap() {
			reason := ProbeFailure(failure, fallback)
			if !slices.Contains(reasons, reason) {
				reasons = append(reasons, reason)
			}
		}
		if len(reasons) > 0 {
			slices.Sort(reasons)
			return strings.Join(reasons, ", ")
		}
	}
	if e, ok := errors.AsType[interface {
		error
		HTTPStatus() (int, string)
	}](err); ok {
		code, detail := e.HTTPStatus()
		if detail != "" {
			return fmt.Sprintf("HTTP %d: %s", code, detail)
		}
		return fmt.Sprintf("HTTP %d", code)
	}
	var (
		lookup       *net.DNSError
		alert        tls.AlertError
		verification *tls.CertificateVerificationError
		miVerify     *miTLS.CertificateVerificationError
		record       tls.RecordHeaderError
		miRecord     miTLS.RecordHeaderError
		miAlert      miTLS.AlertError
		network      net.Error
		dns          DNSFailure
	)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline exceeded"
	case errors.As(err, &dns):
		return dns.Error()
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection reset"
	case errors.Is(err, syscall.ENETUNREACH):
		return "network unreachable"
	case errors.Is(err, syscall.EHOSTUNREACH):
		return "host unreachable"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected EOF"
	case errors.Is(err, io.EOF):
		return "EOF"
	case errors.As(err, &lookup) && lookup.IsNotFound:
		return "DNS name not found"
	case errors.As(err, &alert):
		return fmt.Sprintf("TLS handshake failed: %s", alert)
	case errors.As(err, &miAlert):
		return fmt.Sprintf("TLS handshake failed: %s", miAlert)
	case errors.As(err, &verification) || errors.As(err, &miVerify):
		if _, ok := errors.AsType[x509.HostnameError](err); ok {
			return "TLS handshake failed: certificate hostname mismatch"
		}
		if invalid, ok := errors.AsType[x509.CertificateInvalidError](err); ok && invalid.Reason == x509.Expired {
			return "TLS handshake failed: certificate expired or not yet valid"
		}
		return "TLS handshake failed: certificate verification failed"
	case errors.As(err, &record) || errors.As(err, &miRecord):
		return "TLS handshake failed: invalid TLS record"
	case errors.As(err, &network) && network.Timeout():
		return "I/O timeout"
	default:
		for cause := err; cause != nil; cause = errors.Unwrap(cause) {
			msg := cause.Error()
			switch msg {
			case "tls: handshake failure", "tls: protocol version not supported", "tls: no application protocol", "tls: bad certificate":
				return "TLS handshake failed: " + strings.TrimPrefix(msg, "tls: ")
			}
			if msg == http.ErrSchemeMismatch.Error() {
				return "TLS handshake failed: server returned HTTP"
			}
		}
		return fallback
	}
}
