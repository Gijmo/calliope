package chaosdial

import (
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
	if !reflect.DeepEqual(map[string]any(plain[0]), map[string]any{"op": createnode, kind2: testNote, label2: "n"}) {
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

const testInstant = "instant"
