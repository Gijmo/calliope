package bus

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBodyPointerReadsSnakeCaseAndEditorKeys(t *testing.T) {
	t.Parallel()
	const head = `{"kind":"body","node":"n","section":"s","text":"t","ts":"2026-08-13T00:00:00.000Z",`
	cases := []struct {
		name     string
		keys     string
		wantFrom int
		wantTo   int
	}{
		{"snake_case", `"offset_from":1,"offset_to":2}`, 1, 2},
		{"editor spelling", `"offsetFrom":3,"offsetTo":4}`, 3, 4},
		{"both spellings: snake_case wins", `"offset_from":1,"offsetFrom":9,"offset_to":2,"offsetTo":8}`, 1, 2},
	}
	for _, tcase := range cases {
		t.Run(tcase.name, func(t *testing.T) {
			t.Parallel()
			var got BodyPointer
			err := json.Unmarshal([]byte(head+tcase.keys), &got)
			if err != nil {
				t.Fatal(err)
			}
			if got.OffsetFrom != tcase.wantFrom || got.OffsetTo != tcase.wantTo {
				t.Errorf("offsets %d..%d, want %d..%d", got.OffsetFrom, got.OffsetTo, tcase.wantFrom, tcase.wantTo)
			}
		})
	}
}

func TestBodyPointerRefusesWhatIsNotAPointer(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`[1]`, `{"offset_from":"x"}`, `{"offsetFrom":"x"}`, `"s"`} {
		var got BodyPointer
		err := json.Unmarshal([]byte(raw), &got)
		if err == nil {
			t.Errorf("%s decoded as %+v", raw, got)
		}
	}
}

func TestBodyPointerMarshalsSnakeCase(t *testing.T) {
	t.Parallel()
	raw := string(mustJSON(t, pointerOf(nil)))
	for _, key := range []string{`"offset_from":0`, `"offset_to":6`} {
		if !strings.Contains(raw, key) {
			t.Errorf("%s lacks %s", raw, key)
		}
	}
	if strings.Contains(raw, "offsetFrom") || strings.Contains(raw, "offsetTo") {
		t.Errorf("%s still carries the editor spelling", raw)
	}
}

func TestWritingDeltaReadsSnakeCaseAndEditorPinID(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"snake_case", `{"type":"pointer-pin","pin_id":"a"}`, "a"},
		{"editor spelling", `{"type":"pointer-pin","pinId":"b"}`, "b"},
		{"both spellings: snake_case wins", `{"type":"pointer-pin","pin_id":"a","pinId":"b"}`, "a"},
	}
	for _, tcase := range cases {
		t.Run(tcase.name, func(t *testing.T) {
			t.Parallel()
			var got writingDelta
			err := json.Unmarshal([]byte(tcase.raw), &got)
			if err != nil {
				t.Fatal(err)
			}
			if got.PinID == nil || *got.PinID != tcase.want {
				t.Errorf("pin id %v, want %q", got.PinID, tcase.want)
			}
		})
	}
}

func TestWritingDeltaRefusesWhatIsNotADelta(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`[1]`, `{"pinId":7}`, `{"pin_id":7}`, `{"pointer":[1]}`} {
		var got writingDelta
		err := json.Unmarshal([]byte(raw), &got)
		if err == nil {
			t.Errorf("%s decoded as %+v", raw, got)
		}
	}
}
