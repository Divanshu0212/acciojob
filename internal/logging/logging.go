// Package logging builds the process-wide slog logger: JSON to stdout, level
// from LOG_LEVEL, wrapped in a MaskingHandler so PII never reaches log sinks.
// internal/safety supplies the real masker (PLANNING.md §5.5); until then the
// masker is the identity function.
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// Masker rewrites a string, replacing PII with placeholders.
type Masker func(string) string

// ParseLevel maps LOG_LEVEL values to slog levels.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "", "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return slog.LevelInfo, fmt.Errorf("unknown log level %q", s)
}

// New returns a JSON logger writing to w at the given level. If mask is
// non-nil every message and string attribute passes through it.
func New(w io.Writer, level string, mask Masker) (*slog.Logger, error) {
	lvl, err := ParseLevel(level)
	if err != nil {
		return nil, err
	}
	var h slog.Handler = slog.NewJSONHandler(w, &slog.HandlerOptions{Level: lvl})
	if mask != nil {
		h = NewMaskingHandler(h, mask)
	}
	return slog.New(h), nil
}

// MaskingHandler wraps another slog.Handler and applies a Masker to the
// record message and to every string-valued attribute, recursing into
// groups. error values and fmt.Stringers are rendered to strings and masked
// too (their text often carries user input). Other Any values (structs, maps)
// pass through untouched: do not log raw domain objects; log masked fields.
type MaskingHandler struct {
	inner slog.Handler
	mask  Masker
}

// NewMaskingHandler wraps inner.
func NewMaskingHandler(inner slog.Handler, mask Masker) *MaskingHandler {
	if mask == nil {
		mask = func(s string) string { return s }
	}
	return &MaskingHandler{inner: inner, mask: mask}
}

// Enabled implements slog.Handler.
func (h *MaskingHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.inner.Enabled(ctx, l)
}

// Handle implements slog.Handler.
func (h *MaskingHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, h.mask(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.maskAttr(a))
		return true
	})
	return h.inner.Handle(ctx, out)
}

// WithAttrs implements slog.Handler.
func (h *MaskingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	masked := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		masked[i] = h.maskAttr(a)
	}
	return &MaskingHandler{inner: h.inner.WithAttrs(masked), mask: h.mask}
}

// WithGroup implements slog.Handler.
func (h *MaskingHandler) WithGroup(name string) slog.Handler {
	return &MaskingHandler{inner: h.inner.WithGroup(name), mask: h.mask}
}

func (h *MaskingHandler) maskAttr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, h.mask(v.String()))
	case slog.KindGroup:
		group := v.Group()
		masked := make([]any, len(group))
		for i, ga := range group {
			masked[i] = h.maskAttr(ga)
		}
		return slog.Group(a.Key, masked...)
	case slog.KindAny:
		switch x := v.Any().(type) {
		case error:
			return slog.String(a.Key, h.mask(x.Error()))
		case fmt.Stringer:
			return slog.String(a.Key, h.mask(x.String()))
		case []byte:
			return slog.String(a.Key, h.mask(string(x)))
		}
	}
	return slog.Attr{Key: a.Key, Value: v}
}

var _ slog.Handler = (*MaskingHandler)(nil)
