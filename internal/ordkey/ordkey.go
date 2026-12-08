// Package ordkey mints the fractional sort keys that order a container's
// blocks: short digit strings compared as raw bytes (COLLATE "C"), with a key
// always available strictly between two existing keys, below the first or
// above the last.
package ordkey

import (
	"errors"
	"fmt"
	"strconv"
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
//
//go:fix inline
func Key(key string) *string { return new(key) }

// Between is a key strictly between a and b in byte order. A nil bound is
// unbounded: Between(nil, b) is a key below b, Between(a, nil) a key above a,
// Between(nil, nil) the canonical first key. It fails with ErrOutOfOrder when
// both bounds are set and a >= b, and with ErrFloor when nothing sorts below
// b.
func Between(arg, buf *string) (string, error) {
	switch {
	case arg == nil && buf == nil:
		return mid, nil
	case arg == nil:
		return keyBelow(*buf)
	case buf == nil:
		return keyAbove(*arg), nil
	}
	if Compare(*arg, *buf) >= 0 {
		return "", fmt.Errorf("%w: %s >= %s", ErrOutOfOrder, *arg, *buf)
	}

	return midpoint(*arg, *buf), nil
}

func keyBelow(buf string) (string, error) {
	head := byte(last)
	if buf != "" {
		head = buf[0]
	}
	if head > '0' {
		return string(head - 1), nil
	}
	tail := buf[1:]
	if tail == "" || strings.Trim(tail, "0") == "" {
		if len(buf) <= 1 {
			return "", fmt.Errorf("%w %q", ErrFloor, buf)
		}

		return buf[:len(buf)-1], nil
	}
	below, _ := keyBelow(tail)

	return "0" + below, nil
}

func keyAbove(arg string) string {
	if arg == "" {
		return mid
	}
	head := arg[0]
	if head < last {
		return string(head + 1)
	}

	return string(rune(last)) + keyAbove(arg[1:])
}

// midpoint is a key strictly between two ordered keys, by digit-wise descent.
func midpoint(a, buf string) string {
	var prefix strings.Builder
	for idx := 0; ; idx++ {
		lo, hi := int(first)-1, int(last)+1
		if idx < len(a) {
			lo = int(a[idx])
		}
		if idx < len(buf) {
			hi = int(buf[idx])
		}
		if hi-lo > 1 {
			prefix.WriteByte(byte((lo + hi) / 2))

			return prefix.String()
		}
		prefix.WriteByte(byte(lo))
	}
}

// Sequence is n evenly spaced ascending keys, zero-padded to a fixed width so
// they stay byte-sortable as the count grows. A coarse save, which rewrites the
// whole body, lays its keys with it.
func Sequence(count int) []string {
	if count <= 0 {
		return []string{}
	}
	width := max(2, len(strconv.Itoa(count+1)))
	keys := make([]string, 0, count)
	for i := 1; i <= count; i++ {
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
