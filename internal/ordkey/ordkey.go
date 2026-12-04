// Package ordkey mints the fractional sort keys that order a container's
// blocks: short digit strings compared as raw bytes (COLLATE "C"), with a key
// always available strictly between two existing keys, below the first or
// above the last.
//
// Keys are plain digit strings (01, 5, 95), not the length-headed keys of
// aiws-lib id/fracindex (a0, a1, Zz), which refuse a key ending in zero and
// would not reproduce Between(nil, nil) = "5" or Between("9", nil) = "95".
package ordkey

import (
	"errors"
	"fmt"
	"strings"
)

const (
	first = '1'
	last  = '9'
	mid   = "5"
)

// MaxKeyLen is the longest key a write may mint before the container is
// re-laid.
const MaxKeyLen = 4

// ErrFloor marks a bound below which no key exists.
var ErrFloor = errors.New("ordkey: no key below the floor key")

// ErrOutOfOrder marks bounds that are not strictly ascending.
var ErrOutOfOrder = errors.New("ordkey: keys not strictly ordered")

// Compare is the byte-wise order of two keys: -1, 0 or 1.
func Compare(a, b string) int { return strings.Compare(a, b) }

// Key returns a pointer to key, for the bounds of Between and MintRun.
func Key(key string) *string { return &key }

// Between is a key strictly between a and b in byte order. A nil bound is
// unbounded: Between(nil, b) is a key below b, Between(a, nil) a key above a,
// Between(nil, nil) the canonical first key. It fails with ErrOutOfOrder when
// both bounds are set and a >= b, and with ErrFloor when nothing sorts below
// b.
func Between(a, b *string) (string, error) {
	switch {
	case a == nil && b == nil:
		return mid, nil
	case a == nil:
		return keyBelow(*b)
	case b == nil:
		return keyAbove(*a), nil
	}
	if Compare(*a, *b) >= 0 {
		return "", fmt.Errorf("%w: %s >= %s", ErrOutOfOrder, *a, *b)
	}
	return midpoint(*a, *b), nil
}

func keyBelow(b string) (string, error) {
	head := byte(last)
	if b != "" {
		head = b[0]
	}
	if head > '0' {
		return string(head - 1), nil
	}
	tail := b[1:]
	if tail == "" || strings.Trim(tail, "0") == "" {
		if len(b) <= 1 {
			return "", fmt.Errorf("%w %q", ErrFloor, b)
		}
		return b[:len(b)-1], nil
	}
	below, err := keyBelow(tail)
	if err != nil {
		return "", err
	}
	return "0" + below, nil
}

func keyAbove(a string) string {
	if a == "" {
		return mid
	}
	head := a[0]
	if head < last {
		return string(head + 1)
	}
	return string(rune(last)) + keyAbove(a[1:])
}

// midpoint is a key strictly between two ordered keys, by digit-wise descent.
func midpoint(a, b string) string {
	var prefix strings.Builder
	for i := 0; ; i++ {
		lo, hi := int(first)-1, int(last)+1
		if i < len(a) {
			lo = int(a[i])
		}
		if i < len(b) {
			hi = int(b[i])
		}
		if hi-lo > 1 {
			prefix.WriteByte(byte((lo + hi) / 2))
			return prefix.String()
		}
		if i < len(a) {
			prefix.WriteByte(a[i])
		} else {
			prefix.WriteByte(first)
		}
	}
}

// Sequence is n evenly spaced ascending keys, zero-padded to a fixed width so
// they stay byte-sortable as the count grows. A coarse save, which rewrites the
// whole body, lays its keys with it.
func Sequence(n int) []string {
	if n <= 0 {
		return []string{}
	}
	width := max(2, len(fmt.Sprint(n+1)))
	keys := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		keys = append(keys, fmt.Sprintf("%0*d", width, i))
	}
	return keys
}

// MintRun is n ascending keys strictly inside (lo, hi), or false when they do
// not fit under MaxKeyLen or no key exists at all (below the floor key). A
// false answer is the caller's cue to re-lay the whole container with Sequence
// in the same write.
func MintRun(lo, hi *string, n int) ([]string, bool) {
	keys := make([]string, 0, max(n, 0))
	prev := lo
	for range n {
		key, err := Between(prev, hi)
		if err != nil || len(key) > MaxKeyLen {
			return nil, false
		}
		keys = append(keys, key)
		prev = &key
	}
	return keys, true
}
