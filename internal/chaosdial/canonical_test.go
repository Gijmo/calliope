package chaosdial

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestCanonicalOpsRespellsATypedLiteralAndLeavesTheRestAlone(t *testing.T) {
	t.Parallel()
	z := CanonicalOps([]Op{OpAdd("a", "mtime", TypedLiteral("2026-10-17T22:11:45.188Z", testInstant))})
	eastern := CanonicalOps([]Op{OpAdd("a", "mtime", TypedLiteral("2026-10-17T18:11:45.188000-04:00", testInstant))})
	if z[0][toLiteral] != eastern[0][toLiteral] {
		t.Fatalf("two spellings of one instant: %v and %v", z[0][toLiteral], eastern[0][toLiteral])
	}
	plain := CanonicalOps([]Op{OpCreate(testNote, "n")})
	if !reflect.DeepEqual(plain[0], map[string]any{"op": createnode, kind2: testNote, label2: "n"}) {
		t.Fatalf("plain op = %v", plain[0])
	}
}

func TestExpectMapsIsNilForNoExpectationsAndOneMapPerExpectation(t *testing.T) {
	t.Parallel()
	if got := ExpectMaps(nil); got != nil {
		t.Fatalf("maps = %v", got)
	}
	got := ExpectMaps([]Expect{ExpectHeldBlob("s", "p", "7")})
	if len(got) != 1 || got[0]["s"] != "s" || got[0][predicate2] != "p" {
		t.Fatalf("maps = %v", got)
	}
}

func TestExpectMapsReadsAsTheWireFormOfEveryHeldKind(t *testing.T) {
	t.Parallel()
	graph, literal, node, blob := "g", "v", "n", "b"
	expect := []Expect{
		{S: "s", Predicate: "p", Held: nil},
		{S: "s", Predicate: "p", G: &graph, Held: []Held{
			{Literal: &literal, Dtype: testInstant, Lang: "en"}, {Node: &node}, {Blob: &blob},
		}},
	}
	raw, err := json.Marshal(expect)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var want []map[string]any
	err = json.Unmarshal(raw, &want)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := ExpectMaps(expect); !reflect.DeepEqual(got, want) {
		t.Fatalf("maps = %v, want the wire form %v", got, want)
	}
}

const testInstant = "instant"
