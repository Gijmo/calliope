package bus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"
)

func bg() context.Context { return context.Background() }

var errBoom = errors.New("broker down")

func nodeAB() string { return strings.Repeat("ab", 32) }

func fixedAt() time.Time { return time.Date(2026, 9, 5, 21, 0, 0, 0, time.UTC) }

// captureLog routes slog's default logger into the returned buffer until the
// test ends.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return buf
}

// syncBuffer is a buffer a background goroutine may log into while a test reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// env is a getenv over a fixed map.
func env(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	return raw
}

// eventually polls cond until it holds or a generous bound passes.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// pointerOf is a well-formed body pointer; over edits it.
func pointerOf(over func(*BodyPointer)) BodyPointer {
	bodyPointer := BodyPointer{
		Kind:       "body",
		Node:       "n1",
		Section:    "s1",
		OffsetFrom: 0,
		OffsetTo:   6,
		Text:       "stable",
		TS:         test20260813t0000,
	}
	if over != nil {
		over(&bodyPointer)
	}

	return bodyPointer
}

// wireMsg is one complete telemetry envelope, extended by over.
func wireMsg(t *testing.T, over map[string]any) []byte {
	t.Helper()
	m := map[string]any{"v": 1, "ts": test20260813t0000, testNodeid: "n1", testEventid: "e1"}
	maps.Copy(m, over)

	return mustJSON(t, m)
}

func jsonInto(raw []byte, v any) error { return json.Unmarshal(raw, v) }
