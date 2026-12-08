package notes

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"git.notusmi.com/rob/aiws-lib/container/expiring"
)

// LeewayS is the clock skew tolerated at either edge of a spent jti's lifetime.
const LeewayS = 5

// WriteVerbPaths are the REST paths an assertion may ride: the six body-write
// verbs, plus delete_note's live face. The adapter spells dry_run:false as the
// /live path suffix; calliope's other verbs have no dry_run, force or confirm,
// so they have no suffixed path.
func WriteVerbPaths() IDSet {
	return IDSet{
		"/v1/write_container":  {},
		"/v1/create_note":      {},
		"/v1/set_properties":   {},
		"/v1/delete_note":      {},
		"/v1/delete_note/live": {},
		"/v1/restore_note":     {},
		"/v1/move_blocks":      {},
	}
}

// The stable codes of an ActRefusalError.
const (
	CodeActInvalid     = "act_assertion_invalid"
	CodeActForbidden   = "act_assertion_forbidden"
	CodeActReplayed    = "act_assertion_replayed"
	CodeActUnavailable = "act_assertion_unavailable"
)

// ActRefusalError is why an assertion was not honoured: the HTTP status (401, 403,
// 413 or 503) and a stable code.
type ActRefusalError struct {
	Status int
	Code   string
	Detail string
}

func (e *ActRefusalError) Error() string { return e.Detail }

// ActConfig is what the gate needs: the SPIFFE trust domain a caller's identity
// lives in.
type ActConfig struct {
	TrustDomain string
}

// DefaultTrustDomain is the trust domain Kairos issues identities in.
const DefaultTrustDomain = "notusmi.com"

// ActConfigFromEnv is the config from the environment:
// CALLIOPE_ACT_TRUST_DOMAIN, else the default.
func ActConfigFromEnv(getenv func(string) string) ActConfig {
	if td := strings.TrimSpace(getenv("CALLIOPE_ACT_TRUST_DOMAIN")); td != "" {
		return ActConfig{TrustDomain: td}
	}

	return ActConfig{TrustDomain: DefaultTrustDomain}
}

// HandleRE is the shape of a human handle.
var HandleRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// JtiStore spends a jti once.
type JtiStore interface {
	// ClaimJti is true when this call spent the jti, false when it was already
	// spent. expUnix is the assertion's exp, in Unix seconds.
	ClaimJti(ctx context.Context, jti string, expUnix int64) (bool, error)
}

// MemoryJtiStore is the in-memory JtiStore (tests, fixture backend): a claim
// lives until its exp plus the leeway has passed, on aiws-lib's expiring map.
type MemoryJtiStore struct {
	mu   sync.Mutex
	seen *expiring.Map[string, struct{}]
	now  func() time.Time
}

// NewMemoryJtiStore is a MemoryJtiStore reading now as its clock (nil reads the
// wall clock) and holding at most maxEntries live claims (0 is the map's own
// ceiling); a full store refuses a new claim rather than forgetting one.
func NewMemoryJtiStore(now func() time.Time, maxEntries int) (*MemoryJtiStore, error) {
	seen, err := expiring.New[string, struct{}](expiring.Options{MaxEntries: maxEntries})
	if err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}

	return &MemoryJtiStore{seen: seen, now: now}, nil
}

// ClaimJti implements JtiStore. A claim already past its lifetime is spent and
// forgotten at once, as an entry past its exp is swept before the next claim.
func (s *MemoryJtiStore) ClaimJti(_ context.Context, jti string, expUnix int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if _, held := s.seen.Get(jti, now); held {
		return false, nil
	}
	ttl := time.Unix(expUnix+LeewayS+1, 0).Sub(now)
	if ttl > 0 {
		err := s.seen.Put(jti, struct{}{}, ttl, now)
		if err != nil {
			return false, fmt.Errorf("expiring.Map.Put: %w", err)
		}
	}

	return true, nil
}
