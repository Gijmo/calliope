package ordkey

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func mustBetween(t *testing.T, a, b *string) string {
	t.Helper()
	key, err := Between(a, b)
	if err != nil {
		t.Fatalf("Between(%v, %v): %v", a, b, err)
	}

	return key
}

func TestCompareIsByteWise(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b string
		want int
	}{{"01", "02", -1}, {"02", "01", 1}, {"05", "05", 0}, {"10", "9", -1}} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestSequence(t *testing.T) {
	t.Parallel()
	keys := Sequence(5)
	if len(keys) != 5 {
		t.Fatalf("Sequence(5) = %v", keys)
	}
	sorted := slices.Clone(keys)
	slices.SortFunc(sorted, Compare)
	if !slices.Equal(sorted, keys) {
		t.Errorf("Sequence(5) is not ascending: %v", keys)
	}
	for _, k := range keys {
		if len(k) != len(keys[0]) {
			t.Errorf("Sequence(5) is not fixed width: %v", keys)
		}
	}
	if got := Sequence(0); got == nil || len(got) != 0 {
		t.Errorf("Sequence(0) = %v, want empty", got)
	}
}

func TestBetweenBounded(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]string{{"02", "04"}, {"2", "3"}} {
		mid := mustBetween(t, &c[0], &c[1])
		if Compare(c[0], mid) != -1 || Compare(mid, c[1]) != -1 {
			t.Errorf("Between(%q, %q) = %q is not strictly between", c[0], c[1], mid)
		}
	}
}

func TestBetweenUnbounded(t *testing.T) {
	t.Parallel()
	five := "5"
	if first := mustBetween(t, nil, &five); Compare(first, "5") != -1 {
		t.Errorf("Between(nil, 5) = %q", first)
	}
	if last := mustBetween(t, &five, nil); Compare("5", last) != -1 {
		t.Errorf("Between(5, nil) = %q", last)
	}
	if got := mustBetween(t, nil, nil); got != "5" {
		t.Errorf("Between(nil, nil) = %q, want 5", got)
	}
}

func TestBetweenMisordered(t *testing.T) {
	t.Parallel()
	five, three := "5", "3"
	_, err := Between(&five, &three)
	if !errors.Is(err, ErrOutOfOrder) {
		t.Errorf("Between(5, 3) err = %v", err)
	}
	_, err = Between(&five, &five)
	if !errors.Is(err, ErrOutOfOrder) {
		t.Errorf("Between(5, 5) err = %v", err)
	}
}

func TestBetweenBelowSequenceKeys(t *testing.T) {
	t.Parallel()
	for _, b := range []string{"01", "02", "001", "0100", "10"} {
		if k := mustBetween(t, nil, &b); Compare(k, b) != -1 {
			t.Errorf("Between(nil, %q) = %q", b, k)
		}
	}
	head := Sequence(3)[0]
	if k := mustBetween(t, nil, &head); Compare(k, head) != -1 {
		t.Errorf("Between(nil, %q) = %q", head, k)
	}
}

func TestBetweenFloor(t *testing.T) {
	t.Parallel()
	zeros, zero := "00", "0"
	if k := mustBetween(t, nil, &zeros); Compare(k, "00") != -1 {
		t.Errorf("Between(nil, 00) = %q", k)
	}
	_, err := Between(nil, &zero)
	if !errors.Is(err, ErrFloor) || !strings.Contains(err.Error(), "floor") {
		t.Errorf("Between(nil, 0) err = %v, want the floor", err)
	}
}

func TestKeyAboveStepsPastTheCeiling(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]string{{"9", "95"}, {"95", "96"}, {"99", "995"}} {
		if got := mustBetween(t, &c[0], nil); got != c[1] {
			t.Errorf("Between(%q, nil) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestMintRun(t *testing.T) {
	t.Parallel()
	nine9, zero, one := "9999", "0", "01"
	if got, ok := MintRun(&nine9, nil, 1); ok {
		t.Errorf("MintRun past the cap = %v", got)
	}
	if got, ok := MintRun(nil, &zero, 1); ok {
		t.Errorf("MintRun below the floor = %v", got)
	}
	got, ok := MintRun(&one, nil, 3)
	if !ok || !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Errorf("MintRun(01, nil, 3) = %v, %v", got, ok)
	}
}

func TestAppendKeepsKeysBoundedAndOrdered(t *testing.T) {
	t.Parallel()
	var prev *string
	longest := 0
	keys := []string{}
	for range 50 {
		next, ok := MintRun(prev, nil, 1)
		if !ok {
			keys = Sequence(len(keys) + 1)
			prev = &keys[len(keys)-1]

			continue
		}
		keys = append(keys, next[0])
		prev = &keys[len(keys)-1]
		longest = max(longest, len(next[0]))
		if len(keys) > 1 && Compare(keys[len(keys)-2], keys[len(keys)-1]) != -1 {
			t.Fatalf("keys out of order: %v", keys)
		}
	}
	if longest > MaxKeyLen {
		t.Errorf("longest key %d exceeds the cap", longest)
	}
}

func TestBetweenWhenTheLowerBoundIsAPrefixOfTheUpper(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]string{{"1", "11"}, {"1", "101"}, {"5", "501"}} {
		got := mustBetween(t, new(c[0]), new(c[1]))
		if Compare(c[0], got) != -1 || Compare(got, c[1]) != -1 {
			t.Errorf("Between(%q, %q) = %q is not strictly between", c[0], c[1], got)
		}
	}
	if got := mustBetween(t, new("1"), new("11")); got != "105" {
		t.Errorf("Between(1, 11) = %q, want 105", got)
	}
}

func TestBetweenBelowALongKeyWithANonZeroTail(t *testing.T) {
	t.Parallel()
	for _, b := range []string{"0001", "0010", "0501"} {
		if got := mustBetween(t, nil, new(b)); Compare(got, b) != -1 {
			t.Errorf("Between(nil, %q) = %q", b, got)
		}
	}
}

func TestKeyPointsAtACopy(t *testing.T) {
	t.Parallel()

	src := testAbc
	got := Key(src)
	if got == nil || *got != testAbc {
		t.Fatalf("Key(%q) = %v", src, got)
	}
	src = "changed"
	if *got != testAbc || *got == src {
		t.Fatalf("Key aliased its argument: %q", *got)
	}
}

const testAbc = "abc"
