// Package asserts holds the test-side checked type assertion.
package asserts

import "testing"

// As stores v in out and fails the test when v holds anything else than a T.
func As[T any](tb testing.TB, v any, out *T) {
	tb.Helper()
	got, ok := v.(T)
	if !ok {
		tb.Fatalf("value is %T, want %T", v, got)

		return
	}
	*out = got
}

// Map is v as a JSON object.
func Map(tb testing.TB, v any) map[string]any {
	tb.Helper()
	var got map[string]any
	As(tb, v, &got)

	return got
}

// List is v as a JSON array.
func List(tb testing.TB, v any) []any {
	tb.Helper()
	var got []any
	As(tb, v, &got)

	return got
}

// Str is v as a string.
func Str(tb testing.TB, v any) string {
	tb.Helper()
	var got string
	As(tb, v, &got)

	return got
}

// Float is v as a JSON number.
func Float(tb testing.TB, v any) float64 {
	tb.Helper()
	var got float64
	As(tb, v, &got)

	return got
}

// Int is v as an int64.
func Int(tb testing.TB, v any) int64 {
	tb.Helper()
	var got int64
	As(tb, v, &got)

	return got
}

// NoErr fails the test when err is not nil.
func NoErr(tb testing.TB, err error) {
	tb.Helper()
	if err != nil {
		tb.Fatal(err)
	}
}
