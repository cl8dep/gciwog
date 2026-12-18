package logger

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"time"

	"gciwog/internal/store"
)

// New returns a logger that writes JSON to stdout and queues records for async DB storage.
// Call slog.SetDefault with the result to replace the global logger.
func New(st *store.Store, level slog.Level) *slog.Logger {
	stdout := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})
	ch := make(chan *store.ServerLog, 512)
	go func() {
		for l := range ch {
			_ = st.InsertLog(l)
		}
	}()
	db := &dbHandler{ch: ch, level: level}
	return slog.New(&multi{[]slog.Handler{stdout, db}})
}

// ParseLevel maps a config string to a slog level, defaulting to Info.
func ParseLevel(s string) slog.Level {
	var l slog.Level
	if err := l.UnmarshalText([]byte(s)); err != nil {
		return slog.LevelInfo
	}
	return l
}

// multi fans out to multiple handlers.
type multi struct{ hs []slog.Handler }

func (m *multi) Enabled(ctx context.Context, l slog.Level) bool {
	for _, h := range m.hs {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	return false
}

func (m *multi) Handle(ctx context.Context, r slog.Record) error {
	for _, h := range m.hs {
		if h.Enabled(ctx, r.Level) {
			_ = h.Handle(ctx, r)
		}
	}
	return nil
}

func (m *multi) WithAttrs(attrs []slog.Attr) slog.Handler {
	hs := make([]slog.Handler, len(m.hs))
	for i, h := range m.hs {
		hs[i] = h.WithAttrs(attrs)
	}
	return &multi{hs}
}

func (m *multi) WithGroup(name string) slog.Handler {
	hs := make([]slog.Handler, len(m.hs))
	for i, h := range m.hs {
		hs[i] = h.WithGroup(name)
	}
	return &multi{hs}
}

// dbHandler enqueues log records for async DB insertion.
type dbHandler struct {
	ch    chan *store.ServerLog
	level slog.Level
	attrs []slog.Attr
}

func (h *dbHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }

func (h *dbHandler) Handle(_ context.Context, r slog.Record) error {
	fields := make(map[string]any, len(h.attrs)+r.NumAttrs())
	for _, a := range h.attrs {
		fields[a.Key] = a.Value.Any()
	}
	r.Attrs(func(a slog.Attr) bool {
		fields[a.Key] = a.Value.Any()
		return true
	})
	var fieldsJSON string
	if len(fields) > 0 {
		b, _ := json.Marshal(fields)
		fieldsJSON = string(b)
	}
	t := r.Time
	if t.IsZero() {
		t = time.Now()
	}
	select {
	case h.ch <- &store.ServerLog{
		LoggedAt: t,
		Level:    r.Level.String(),
		Msg:      r.Message,
		Fields:   fieldsJSON,
	}:
	default: // drop if channel is full; stdout already has the record
	}
	return nil
}

func (h *dbHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	merged := make([]slog.Attr, len(h.attrs)+len(attrs))
	copy(merged, h.attrs)
	copy(merged[len(h.attrs):], attrs)
	return &dbHandler{ch: h.ch, level: h.level, attrs: merged}
}

func (h *dbHandler) WithGroup(string) slog.Handler { return h }
