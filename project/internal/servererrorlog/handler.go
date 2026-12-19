package servererrorlog

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const maxTextRunes = 512

var (
	redactBearer = regexp.MustCompile(`(?i)\bBearer\s+[^\s,;]+`)
	redactSecret = regexp.MustCompile(`(?i)\b(password|passwd|secret|token|api[_-]?key|authorization|cookie|refresh[_-]?token)\s*[:=]\s*[^\s,;]+`)
	redactQuery  = regexp.MustCompile(`(?i)(https?://[^\s?]+)\?[^\s]+`)
)

var safeAttributes = map[string]struct{}{
	"action":                  {},
	"cause":                   {},
	"duration_ms":             {},
	"error":                   {},
	"has_upstream_request_id": {},
	"job_id":                  {},
	"kind":                    {},
	"method":                  {},
	"request_id":              {},
	"route":                   {},
	"scope":                   {},
	"status":                  {},
}

type Handler struct {
	next  slog.Handler
	store *Store
	attrs []slog.Attr
}

func NewHandler(next slog.Handler, store *Store) slog.Handler {
	if next == nil {
		next = slog.NewTextHandler(io.Discard, nil)
	}
	return &Handler{next: next, store: store}
}

func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *Handler) Handle(ctx context.Context, record slog.Record) error {
	if h.store != nil && record.Level >= slog.LevelError {
		h.store.append(Entry{
			Level:      levelName(record.Level),
			Message:    safeText(record.Message),
			OccurredAt: record.Time.UTC(),
			Attributes: h.attributes(record),
		})
	}
	return h.next.Handle(ctx, record)
}

func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	combined := make([]slog.Attr, 0, len(h.attrs)+len(attrs))
	combined = append(combined, h.attrs...)
	combined = append(combined, attrs...)
	return &Handler{next: h.next.WithAttrs(attrs), store: h.store, attrs: combined}
}

func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{next: h.next.WithGroup(name), store: h.store, attrs: h.attrs}
}

func (h *Handler) attributes(record slog.Record) map[string]string {
	values := make(map[string]string)
	add := func(attr slog.Attr) bool {
		if _, ok := safeAttributes[attr.Key]; !ok {
			return true
		}
		value := safeText(slogValueText(attr.Value))
		if value == "" {
			return true
		}
		values[attr.Key] = value
		return true
	}
	for _, attr := range h.attrs {
		add(attr)
	}
	record.Attrs(func(attr slog.Attr) bool {
		add(attr)
		return true
	})
	if len(values) == 0 {
		return nil
	}
	return values
}

func levelName(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return "error"
	case level >= slog.LevelWarn:
		return "warn"
	default:
		return level.String()
	}
}

func slogValueText(value slog.Value) string {
	value = value.Resolve()
	switch value.Kind() {
	case slog.KindString:
		return value.String()
	case slog.KindInt64:
		return strconv.FormatInt(value.Int64(), 10)
	case slog.KindUint64:
		return strconv.FormatUint(value.Uint64(), 10)
	case slog.KindFloat64:
		return strconv.FormatFloat(value.Float64(), 'f', -1, 64)
	case slog.KindBool:
		return strconv.FormatBool(value.Bool())
	case slog.KindDuration:
		return value.Duration().String()
	case slog.KindTime:
		return value.Time().UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(value.Any())
	}
}

func safeText(value string) string {
	value = strings.ToValidUTF8(value, "�")
	value = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\t' {
			return ' '
		}
		return r
	}, value)
	value = redactQuery.ReplaceAllString(value, "$1?[已脱敏]")
	value = redactBearer.ReplaceAllString(value, "Bearer [已脱敏]")
	value = redactSecret.ReplaceAllString(value, "$1=[已脱敏]")
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= maxTextRunes {
		return value
	}
	runes := []rune(value)
	return string(runes[:maxTextRunes]) + "…"
}
