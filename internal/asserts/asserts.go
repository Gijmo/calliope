// Package asserts holds the test-side checked type assertion.
package asserts

import "testing"

// As returns v as a T and fails the test when v holds anything else.
func As[T any](t testing.TB, v any) T {
	t.Helper()
	got, ok := v.(T)
	if !ok {
		t.Fatalf("value is %T, want %T", v, got)
	}

	return got
}
