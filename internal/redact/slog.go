package redact

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
)

var sensitiveKey = regexp.MustCompile(`(?i)(?:` + secretWords + `)|^uid$`)

// SensitiveKey reports whether a key name (a JSON member, a log attribute, a
// group) marks its value as secret, whatever the value's type or shape. It is
// the same rule the JSON pair patterns and the slog handler use.
func SensitiveKey(key string) bool { return sensitiveKey.MatchString(key) }

type handler struct {
	inner slog.Handler
	debug bool
	// secret is true once a secret-named group has been opened with WithGroup:
	// everything logged after that, as record attributes or attached with
	// WithAttrs, lives inside that group and is masked whole.
	secret bool
}

// NewSlogHandler wraps inner so that every message and every attribute value
// passes through Redactor.Diagnostic: secrets are always masked, and
// quoted object names are removed unless debug is true. Attributes with a
// secret-sounding key are masked whole.
func NewSlogHandler(inner slog.Handler, debug bool) slog.Handler {
	return handler{inner: inner, debug: debug}
}

func (h handler) Enabled(ctx context.Context, l slog.Level) bool { return h.inner.Enabled(ctx, l) }

func (h handler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, std.Diagnostic(r.Message, h.debug), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.clean(a))
		return true
	})
	return h.inner.Handle(ctx, out)
}

func (h handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	cleaned := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		cleaned[i] = h.clean(a)
	}
	return handler{inner: h.inner.WithAttrs(cleaned), debug: h.debug, secret: h.secret}
}

// WithGroup opens a group on the inner handler unchanged, so ordinary groups
// keep their structure (and an empty name stays slog's no-op, which the inner
// handler implements). If the name is secret-named, the handler remembers it:
// from here on nothing it is given is shown.
func (h handler) WithGroup(name string) slog.Handler {
	return handler{inner: h.inner.WithGroup(name), debug: h.debug, secret: h.secret || sensitiveKey.MatchString(name)}
}

func (h handler) clean(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	if h.secret || sensitiveKey.MatchString(a.Key) { // inside a secret group, or secret-named itself: masked whole
		return slog.String(a.Key, Mask)
	}
	if v.Kind() == slog.KindGroup {
		group := v.Group()
		cleaned := make([]slog.Attr, len(group))
		for i, g := range group {
			cleaned[i] = h.clean(g)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(cleaned...)}
	}
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, std.Diagnostic(v.String(), h.debug))
	case slog.KindAny:
		return slog.String(a.Key, std.Diagnostic(strings.TrimSpace(fmt.Sprintf("%+v", v.Any())), h.debug))
	}
	return slog.Attr{Key: a.Key, Value: v}
}
