// Package asserts holds the test-side checked type assertion.
package asserts

import "testing"

// As returns v as a T and fails the test when v holds anything else.
func As[T any](tb testing.TB, v any) T {
	tb.Helper()
	got, ok := v.(T)
	if !ok {
		tb.Fatalf("value is %T, want %T", v, got)
	}

	return got
}

// NoErr fails the test when err is not nil.
func NoErr(tb testing.TB, err error) {
	tb.Helper()
	if err != nil {
		tb.Fatal(err)
	}
}
