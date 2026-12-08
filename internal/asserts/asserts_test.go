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

func TestAsReturnsAValueOfTheAskedType(t *testing.T) {
	t.Parallel()
	if got := As[string](t, "x"); got != "x" {
		t.Fatalf("got %q", got)
	}
}

func TestAsFailsTheTestOnAnotherType(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	got := As[string](rec, 3)
	if rec.failed == "" || got != "" {
		t.Fatalf("failed = %q, got = %q", rec.failed, got)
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
