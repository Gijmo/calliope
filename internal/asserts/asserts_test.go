package asserts

import "testing"

type recorder struct {
	testing.TB
	failed string
}

func (r *recorder) Helper() {}

func (r *recorder) Fatalf(format string, _ ...any) { r.failed = format }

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
