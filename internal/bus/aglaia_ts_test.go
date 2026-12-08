package bus

import "testing"

func TestWithSpelledTSRestoresTheEditorsSpelling(t *testing.T) {
	t.Parallel()
	got := withSpelledTS([]byte(`{"ts":"2026-09-16T00:00:00Z","v":1}`), []byte(`{"ts":"2026-09-16T00:00:00.000Z"}`))
	if string(got) != `{"ts":"2026-09-16T00:00:00.000Z","v":1}` {
		t.Errorf("withSpelledTS = %s", got)
	}
	for _, client := range []struct{ value, raw string }{
		{testV1, testV1},
		{testNotJSON, `{"ts":"x"}`},
		{testV1, testNotJSON},
	} {
		if got := withSpelledTS([]byte(client.value), []byte(client.raw)); string(got) != client.value {
			t.Errorf("withSpelledTS(%s, %s) = %s, want the value untouched", client.value, client.raw, got)
		}
	}
}

const testV1 = "{\"v\":1}"

const testNotJSON = "not json"
