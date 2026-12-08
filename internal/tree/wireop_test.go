package tree

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestWireOpReadsSnakeCaseAndLegacyKeys(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
		want WireOp
	}{
		{"snake_case", `{"op":"update","slot":"s","old_blob_id":"b","text":"t"}`,
			WireOp{Op: "update", Slot: "s", OldBlobID: "b", Text: new("t")}},
		{"legacy camelCase", `{"op":"update","slot":"s","oldBlobId":"b","text":"t"}`,
			WireOp{Op: "update", Slot: "s", OldBlobID: "b", Text: new("t")}},
		{"legacy reorder", `{"op":"reorder","slot":"s","oldPosition":"a","position":"b"}`,
			WireOp{Op: "reorder", Slot: "s", OldPosition: "a", Position: "b"}},
		{"snake_case reorder", `{"op":"reorder","slot":"s","old_position":"a","position":"b"}`,
			WireOp{Op: "reorder", Slot: "s", OldPosition: "a", Position: "b"}},
		{"legacy remove", `{"op":"remove","slot":"s","position":"a","blobId":"b"}`,
			WireOp{Op: KindRemove, Slot: "s", Position: "a", BlobID: "b"}},
		{"snake_case remove", `{"op":"remove","slot":"s","position":"a","blob_id":"b"}`,
			WireOp{Op: KindRemove, Slot: "s", Position: "a", BlobID: "b"}},
		{"both spellings: snake_case wins", `{"op":"remove","slot":"s","position":"a","blob_id":"new","blobId":"old"}`,
			WireOp{Op: KindRemove, Slot: "s", Position: "a", BlobID: "new"}},
	}
	for _, tcase := range cases {
		t.Run(tcase.name, func(t *testing.T) {
			t.Parallel()
			var got WireOp
			err := json.Unmarshal([]byte(tcase.raw), &got)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tcase.want) {
				t.Errorf("decoded %+v, want %+v", got, tcase.want)
			}
		})
	}
}

func TestWireOpRefusesWhatIsNotAnOp(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`[1]`, `{"op":7}`, `{"op":"remove","blobId":7}`} {
		var got WireOp
		err := json.Unmarshal([]byte(raw), &got)
		if err == nil {
			t.Errorf("%s decoded", raw)
		}
	}
}
