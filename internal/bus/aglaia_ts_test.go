package bus

import (
	"errors"
	"testing"
)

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

func TestSpellTSLeavesTheValueWhenItCannotBeMarshalled(t *testing.T) {
	t.Parallel()
	value := []byte(`{"ts":"2026-09-16T00:00:00Z","v":1}`)
	failing := func(any) ([]byte, error) { return nil, errMarshalFailed }
	got := spellTS(value, []byte(`{"ts":"2026-09-16T00:00:00.000Z"}`), failing)
	if string(got) != string(value) {
		t.Errorf("spellTS = %s, want the value untouched", got)
	}
}

var errMarshalFailed = errors.New("marshal failed")

const testV1 = "{\"v\":1}"

const testNotJSON = "not json"
