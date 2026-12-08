package notes

import (
	"errors"
	"strings"
	"testing"
	"time"

	"git.notusmi.com/rob/aiws-lib/container/expiring"
)

func TestActRefusalCarriesItsStatusCodeAndDetail(t *testing.T) {
	t.Parallel()
	var err error = &ActRefusalError{Status: 401, Code: CodeActInvalid, Detail: "no assertion"}
	var refusal *ActRefusalError
	if !errors.As(err, &refusal) || refusal.Status != 401 || refusal.Code != "act_assertion_invalid" {
		t.Errorf("refusal = %+v", refusal)
	}
	bEq(t, "message", err.Error(), "no assertion")
	bEq(t, "codes", [4]string{CodeActInvalid, CodeActForbidden, CodeActReplayed, CodeActUnavailable}, [4]string{
		"act_assertion_invalid", "act_assertion_forbidden", "act_assertion_replayed", "act_assertion_unavailable",
	})
}

func TestWriteVerbPathsAreTheSixBodyWritersAndDeleteNotesLiveFace(t *testing.T) {
	t.Parallel()
	bEq(t, "paths", WriteVerbPaths(), IDSet{
		"/v1/write_container": {}, "/v1/create_note": {}, "/v1/set_properties": {}, "/v1/delete_note": {},
		"/v1/delete_note/live": {}, "/v1/restore_note": {}, "/v1/move_blocks": {},
	})
	if WriteVerbPaths().Has("/v1/read_container") {
		t.Error("a read verb may carry an assertion")
	}
}

func TestHandleRE(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"rob", "a", "0day", "a.b_c-d", "a" + strings.Repeat("b", 62)} {
		if !HandleRE.MatchString(ok) {
			t.Errorf("%q is a handle", ok)
		}
	}
	for _, bad := range []string{"", "-x", ".x", "Rob", "a b", "a" + strings.Repeat("b", 63), "a/b"} {
		if HandleRE.MatchString(bad) {
			t.Errorf("%q is not a handle", bad)
		}
	}
}

func TestActConfigFromEnv(t *testing.T) {
	t.Parallel()
	env := func(val string) func(string) string {
		return func(name string) string {
			if name != "CALLIOPE_ACT_TRUST_DOMAIN" {
				t.Errorf("read %s", name)
			}

			return val
		}
	}
	bEq(t, "default", ActConfigFromEnv(env("")), ActConfig{TrustDomain: DefaultTrustDomain})
	bEq(t, "blank", ActConfigFromEnv(env("  \t")), ActConfig{TrustDomain: "notusmi.com"})
	bEq(t, "set", ActConfigFromEnv(env(" example.org ")), ActConfig{TrustDomain: "example.org"})
}

func bClock(start time.Time) (func() time.Time, func(time.Time)) {
	now := start

	return func() time.Time { return now }, func(to time.Time) { now = to }
}

func bJtis(t *testing.T, now time.Time, maxEntries int) (*MemoryJtiStore, func(time.Time)) {
	t.Helper()
	clock, set := bClock(now)
	s, err := NewMemoryJtiStore(clock, maxEntries)
	bMust(t, err)

	return s, set
}

func bClaim(t *testing.T, s *MemoryJtiStore, jti string, exp int64) bool {
	t.Helper()
	ok, err := s.ClaimJti(bg(), jti, exp)
	bMust(t, err)

	return ok
}

func TestMemoryJtiStoreSpendsAJtiOnce(t *testing.T) {
	t.Parallel()
	s, _ := bJtis(t, time.Unix(1000, 0), 0)
	bEq(t, "first", bClaim(t, s, "j", 2000), true)
	bEq(t, "replay", bClaim(t, s, "j", 2000), false)
	bEq(t, "another", bClaim(t, s, "k", 2000), true)
}

func TestMemoryJtiStoreKeepsAClaimUntilItsExpPlusTheLeewayHasPassed(t *testing.T) {
	t.Parallel()
	memoryJtiStore, set := bJtis(t, time.Unix(1000, 900_000_000), 0)
	bEq(
		t,
		"inside the leeway",
		[2]bool{bClaim(t, memoryJtiStore, "a", 995), bClaim(t, memoryJtiStore, "a", 995)},
		[2]bool{true, false},
	)
	bEq(
		t,
		"past the leeway",
		[2]bool{bClaim(t, memoryJtiStore, "b", 994), bClaim(t, memoryJtiStore, "b", 994)},
		[2]bool{true, true},
	)

	set(time.Unix(1000, 999_999_999))
	bEq(t, "still held in the same second", bClaim(t, memoryJtiStore, "a", 995), false)
	set(time.Unix(1001, 0))
	bEq(t, "forgotten the second after", bClaim(t, memoryJtiStore, "a", 995), true)
}

func TestMemoryJtiStoreRefusesAClaimWhenFullOfLiveOnes(t *testing.T) {
	t.Parallel()
	memoryJtiStore, set := bJtis(t, time.Unix(1000, 0), 1)
	bEq(t, "first", bClaim(t, memoryJtiStore, "a", 2000), true)
	_, err := memoryJtiStore.ClaimJti(bg(), "b", 2000)
	if !errors.Is(err, expiring.ErrFull) {
		t.Errorf("error = %v, want ErrFull", err)
	}
	set(time.Unix(2006, 0))
	bEq(t, "after the first expired", bClaim(t, memoryJtiStore, "b", 3000), true)
}

func TestNewMemoryJtiStoreRefusesAnOutOfRangeCapacityAndDefaultsItsClock(t *testing.T) {
	t.Parallel()
	_, err := NewMemoryJtiStore(nil, -1)
	if !errors.Is(err, expiring.ErrInvalidInput) {
		t.Errorf("error = %v, want ErrInvalidInput", err)
	}
	s, err := NewMemoryJtiStore(nil, 0)
	bMust(t, err)
	exp := time.Now().Unix() + 60
	bEq(t, "wall clock", [2]bool{bClaim(t, s, "j", exp), bClaim(t, s, "j", exp)}, [2]bool{true, false})
}
