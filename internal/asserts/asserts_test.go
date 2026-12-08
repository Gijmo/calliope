package asserts

import (
	"errors"
	"fmt"
	"testing"
)

type recorder struct {
	testing.TB

	failed string
}

func (r *recorder) Helper() {}

func (r *recorder) Fatalf(format string, _ ...any) { r.failed = format }

func (r *recorder) Fatal(args ...any) { r.failed = fmt.Sprint(args...) }

func TestAsStoresAValueOfTheAskedType(t *testing.T) {
	t.Parallel()
	var got string
	As(t, "x", &got)
	if got != "x" {
		t.Fatalf("got %q", got)
	}
}

func TestAsFailsTheTestOnAnotherTypeAndStoresNothing(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	got := "kept"
	As(rec, 3, &got)
	if rec.failed == "" || got != "kept" {
		t.Fatalf("failed = %q, got = %q", rec.failed, got)
	}
}

func TestTheTypedHelpersAnswerTheirTypeAndFailOnAnother(t *testing.T) {
	t.Parallel()
	if Map(t, map[string]any{"k": 1})["k"] != 1 || len(List(t, []any{1, 2})) != 2 || Str(t, "s") != "s" {
		t.Fatal("a typed helper lost its value")
	}
	if Float(t, 1.5) != 1.5 || Int(t, int64(4)) != 4 {
		t.Fatal("a numeric helper lost its value")
	}
}

func TestTheTypedHelpersAnswerNothingOnAnotherType(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	if Map(rec, 1) != nil || List(rec, 1) != nil || Str(rec, 1) != "" || Float(rec, "") != 0 || Int(rec, "") != 0 {
		t.Fatal("a failed assertion answered a value")
	}
	if rec.failed == "" {
		t.Fatal("a failed assertion did not fail the test")
	}
}

var errProbe = errors.New("probe")

func TestNoErrPassesNilAndFailsTheTestOnAnError(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	NoErr(rec, nil)
	if rec.failed != "" {
		t.Fatalf("nil failed the test: %q", rec.failed)
	}
	NoErr(rec, errProbe)
	if rec.failed != "probe" {
		t.Fatalf("failed = %q, want the error", rec.failed)
	}
}
