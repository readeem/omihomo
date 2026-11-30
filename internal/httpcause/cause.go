package httpcause

import (
	"errors"
	"net/url"
	"strings"
)

// WithoutURL strips request URL wrappers and redacts selected diagnostics.
// Other errors pass through intact so callers can see the original failure.
func WithoutURL(err error) error {
	for {
		wrapped, ok := err.(*url.Error)
		if !ok {
			break
		}
		err = wrapped.Err
	}
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "failed to parse Location header "):
		return errors.New("server sent an invalid redirect Location header")
	case strings.HasPrefix(msg, "net/http: HTTP/1.x transport connection broken: "):
		if reason, _, ok := strings.Cut(msg, `"`); ok {
			return errors.New(strings.TrimRight(reason, " :["))
		}
	case strings.HasPrefix(msg, "http2: server sent GOAWAY "):
		if reason, _, ok := strings.Cut(msg, ", debug="); ok {
			return errors.New(reason)
		}
	}
	return err
}
