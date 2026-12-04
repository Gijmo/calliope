package chaosdial

import (
	"reflect"
	"testing"
)

func TestCanonicalOpsRespellsATypedLiteralAndLeavesTheRestAlone(t *testing.T) {
	z := CanonicalOps([]Op{OpAdd("a", "mtime", TypedLiteral("2026-10-17T22:11:45.188Z", "instant"))})
	eastern := CanonicalOps([]Op{OpAdd("a", "mtime", TypedLiteral("2026-10-17T18:11:45.188000-04:00", "instant"))})
	if z[0]["to_literal"] != eastern[0]["to_literal"] {
		t.Fatalf("two spellings of one instant: %v and %v", z[0]["to_literal"], eastern[0]["to_literal"])
	}
	plain := CanonicalOps([]Op{OpCreate("Note", "n")})
	if !reflect.DeepEqual(map[string]any(plain[0]), map[string]any{"op": "createNode", "kind": "Note", "label": "n"}) {
		t.Fatalf("plain op = %v", plain[0])
	}
}

func TestExpectMapsIsNilForNoExpectationsAndOneMapPerExpectation(t *testing.T) {
	if got := ExpectMaps(nil); got != nil {
		t.Fatalf("maps = %v", got)
	}
	got := ExpectMaps([]Expect{ExpectHeldBlob("s", "p", "7")})
	if len(got) != 1 || got[0]["s"] != "s" || got[0]["predicate"] != "p" {
		t.Fatalf("maps = %v", got)
	}
}
