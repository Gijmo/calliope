package bus

import "testing"

func TestWithSpelledTSRestoresTheEditorsSpelling(t *testing.T) {
	got := withSpelledTS([]byte(`{"ts":"2026-09-16T00:00:00Z","v":1}`), []byte(`{"ts":"2026-09-16T00:00:00.000Z"}`))
	if string(got) != `{"ts":"2026-09-16T00:00:00.000Z","v":1}` {
		t.Errorf("withSpelledTS = %s", got)
	}
	for _, c := range []struct{ value, raw string }{
		{`{"v":1}`, `{"v":1}`},
		{`not json`, `{"ts":"x"}`},
		{`{"v":1}`, `not json`},
	} {
		if got := withSpelledTS([]byte(c.value), []byte(c.raw)); string(got) != c.value {
			t.Errorf("withSpelledTS(%s, %s) = %s, want the value untouched", c.value, c.raw, got)
		}
	}
}
