package tree

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

// SlotFactPredicates is the closed predicate allow-list of a slot's metadata,
// in the order a read answers them.
var SlotFactPredicates = []string{
	"authoredBy",
	"writtenIn",
	"fromCheckpoint",
	"quotes",
	"links",
	"writtenAt",
	"authorKind",
	"contentHash",
	"signedAs",
	"inSeat",
	"authored",
	"legacyId",
	"spanFrom",
	"spanTo",
	"turnsDigest",
}

var (
	// nodeValued predicates take a node object, or its literal placeholder.
	nodeValued = []string{"authoredBy", "writtenIn", "fromCheckpoint", "quotes", "links", "authored"}
	// repeatable predicates may appear more than once on a slot.
	repeatable = []string{"quotes", "links", "authored"}
	// updatable is what an update may carry: a rewrite replaces the hash and may
	// add to the repeatable edges, and birth-only identity (who, where, when) is
	// never rewritten by an edit. A segment's turn window may be added by an
	// update, to backfill blocks written before one was stored.
	updatable = []string{"contentHash", "quotes", "links", "authored", "spanFrom", "spanTo", "turnsDigest"}
	// spanPredicates is a segment's turn window: one value each, replaced as a
	// whole.
	spanPredicates = []string{"spanFrom", "spanTo", "turnsDigest"}
)

var (
	hex64Re   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	digitsRe  = regexp.MustCompile(`^\d+$`)
	integerRe = regexp.MustCompile(`^-?\d+$`)
	digestRe  = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// SlotFact is one fact to write on a slot: exactly one of Node and Literal.
type SlotFact struct {
	// Predicate is one of SlotFactPredicates, checked at write time.
	Predicate string `json:"predicate"`
	// Node is an existing node's 64-hex token.
	Node *string `json:"node,omitempty"`
	// Literal is a literal: the placeholder form where the node does not exist
	// yet.
	Literal *string `json:"literal,omitempty"`
	// Dtype is writtenAt only: instant (the default) or wallclock.
	Dtype *string `json:"dtype,omitempty"`
}

// LiteralFact is a literal fact.
func LiteralFact(predicate, literal string) SlotFact {
	return SlotFact{Predicate: predicate, Literal: &literal}
}

// BlockFact is a fact as a read answers it.
type BlockFact struct {
	Predicate string `json:"predicate"`
	// Form is the object's domain: node or literal.
	Form  string `json:"form"`
	Value string `json:"value"`
}

// TextHash is the sha256 hex of a slot's text.
func TextHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func factErr(format string, args ...any) *SlotFactError {
	return &SlotFactError{Msg: fmt.Sprintf(format, args...)}
}

// ValidateSlotFacts checks one slot's facts against the allow-list and the
// slot's text; mode is the op kind, add or update. It answers the facts
// normalised: a contentHash without a node gets the computed hash, and a
// writtenAt without a dtype gets instant. Any violation is a *SlotFactError.
func ValidateSlotFacts(facts []SlotFact, text, mode string) ([]SlotFact, error) {
	seen := []string{}
	out := make([]SlotFact, 0, len(facts))
	for _, f := range facts {
		p := f.Predicate
		if !slices.Contains(SlotFactPredicates, p) {
			return nil, factErr("facts: predicate %s is not allowed (allowed: %s)", jsString(p), strings.Join(SlotFactPredicates, ", "))
		}
		if mode == KindUpdate && !slices.Contains(updatable, p) {
			return nil, factErr("facts: %s is set when the block is added; an update may carry only %s", p, strings.Join(updatable, ", "))
		}
		computed := p == "contentHash" && f.Node == nil
		if !computed && (f.Node == nil) == (f.Literal == nil) {
			return nil, factErr("facts: %s needs exactly one of node or literal", p)
		}
		if f.Node != nil {
			if !slices.Contains(nodeValued, p) {
				return nil, factErr("facts: %s takes a literal, not a node", p)
			}
			if !hex64Re.MatchString(*f.Node) {
				return nil, factErr("facts: %s node must be a 64-hex token", p)
			}
		}
		if f.Literal != nil && *f.Literal == "" {
			return nil, factErr("facts: %s literal is empty", p)
		}
		if f.Dtype != nil {
			if p != "writtenAt" {
				return nil, factErr("facts: dtype applies only to writtenAt")
			}
			if *f.Dtype != "instant" && *f.Dtype != "wallclock" {
				return nil, factErr("facts: writtenAt dtype must be instant or wallclock")
			}
		}
		if !slices.Contains(repeatable, p) {
			if slices.Contains(seen, p) {
				return nil, factErr("facts: %s appears more than once", p)
			}
			seen = append(seen, p)
		}
		lit := ""
		if f.Literal != nil {
			lit = *f.Literal
		}
		if err := checkShape(p, lit); err != nil {
			return nil, err
		}
		switch p {
		case "contentHash":
			want := TextHash(text)
			if f.Literal != nil && strings.ToLower(*f.Literal) != want {
				return nil, factErr("facts: contentHash %s does not match the text (sha256 %s); nothing written", *f.Literal, want)
			}
			out = append(out, LiteralFact("contentHash", want))
		case "writtenAt":
			if f.Dtype == nil {
				f.Dtype = Str("instant")
			}
			out = append(out, f)
		default:
			out = append(out, f)
		}
	}
	return out, nil
}

// checkShape holds the literal forms of the predicates that have one.
func checkShape(p, lit string) error {
	switch {
	case p == "legacyId" && !digitsRe.MatchString(lit):
		return factErr("facts: legacyId must be a non-negative integer")
	case (p == "spanFrom" || p == "spanTo") && !integerRe.MatchString(lit):
		return factErr("facts: %s must be an integer seq", p)
	case p == "turnsDigest" && !digestRe.MatchString(lit):
		return factErr("facts: turnsDigest must be 16 lower-case hex")
	case p == "quotes" && strings.HasPrefix(lit, "{"):
		return checkQuote(lit)
	}
	return nil
}

// checkQuote holds a JSON-object quote to the four members that identify a
// Moment.
func checkQuote(literal string) error {
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal([]byte(literal), &parsed); err != nil {
		return factErr("facts: quotes literal starts with { but is not JSON")
	}
	for _, k := range []string{"session_uuid", "seq", "ts", "sha"} {
		if _, ok := parsed[k]; !ok {
			return factErr("facts: a JSON quote needs session_uuid, seq, ts and sha (missing %s)", k)
		}
	}
	return nil
}

func factTarget(f SlotFact) chaosdial.Target {
	if f.Node != nil {
		return chaosdial.Node(*f.Node)
	}
	literal := ""
	if f.Literal != nil {
		literal = *f.Literal
	}
	if f.Dtype != nil {
		return chaosdial.TypedLiteral(literal, *f.Dtype)
	}
	return chaosdial.Literal(literal)
}

// SlotFactOps is the addEdge ops for validated facts on subject, a token or a
// batch-local label.
func SlotFactOps(subject string, facts []SlotFact) []chaosdial.Op {
	ops := make([]chaosdial.Op, 0, len(facts))
	for _, f := range facts {
		ops = append(ops, chaosdial.OpAdd(subject, f.Predicate, factTarget(f)))
	}
	return ops
}

// RetractContentHashOps retracts a slot's current contentHash literals (the
// edit replaces it), each in the graph it is held in when the edge carries
// one.
func RetractContentHashOps(slot string, edges []chaosdial.PlacedEdge) []chaosdial.Op {
	ops := []chaosdial.Op{}
	for _, e := range edges {
		if e.Predicate == "contentHash" && e.Domain == chaosdial.DomainScalar {
			ops = append(ops, chaosdial.OpRemove(slot, "contentHash", chaosdial.Literal(e.Value), e.Graph))
		}
	}
	return ops
}

func spanKey(predicate, value string) string { return predicate + "\x00" + value }

func literalOf(f SlotFact) string {
	if f.Literal == nil {
		return ""
	}
	return *f.Literal
}

// RetractSpanOps retracts a slot's held turn window when an update carries a
// new one (spanFrom or spanTo). The window is single-valued: without this a
// second write would leave two spanFrom literals standing and a reader would
// pick one by byte order. A held value of each span predicate the update
// carries is removed unless it is the value carried again (left in place rather
// than removed and re-added in one batch); a held digest goes with any new
// window, since a window's digest is over its old bounds.
func RetractSpanOps(slot string, edges []chaosdial.NodeEdge, facts []SlotFact) []chaosdial.Op {
	carriesBound := slices.ContainsFunc(facts, func(f SlotFact) bool { return f.Predicate == "spanFrom" || f.Predicate == "spanTo" })
	if !carriesBound {
		return []chaosdial.Op{}
	}
	replaced := []string{"turnsDigest"}
	carried := map[string]bool{}
	for _, f := range facts {
		if slices.Contains(spanPredicates, f.Predicate) {
			replaced = append(replaced, f.Predicate)
			carried[spanKey(f.Predicate, literalOf(f))] = true
		}
	}
	ops := []chaosdial.Op{}
	for _, e := range edges {
		if slices.Contains(replaced, e.Predicate) && e.Domain == chaosdial.DomainScalar && !carried[spanKey(e.Predicate, e.Value)] {
			ops = append(ops, chaosdial.OpRemove(slot, e.Predicate, chaosdial.Literal(e.Value), ""))
		}
	}
	return ops
}

// HeldSpanFacts is the carried span facts an update need not add: already held
// as sent.
func HeldSpanFacts(edges []chaosdial.NodeEdge, facts []SlotFact) []SlotFact {
	held := map[string]bool{}
	for _, e := range edges {
		if slices.Contains(spanPredicates, e.Predicate) && e.Domain == chaosdial.DomainScalar {
			held[spanKey(e.Predicate, e.Value)] = true
		}
	}
	out := []SlotFact{}
	for _, f := range facts {
		if slices.Contains(spanPredicates, f.Predicate) && held[spanKey(f.Predicate, literalOf(f))] {
			out = append(out, f)
		}
	}
	return out
}

func sortFacts(facts []BlockFact) []BlockFact {
	slices.SortStableFunc(facts, func(a, b BlockFact) int {
		if c := slices.Index(SlotFactPredicates, a.Predicate) - slices.Index(SlotFactPredicates, b.Predicate); c != 0 {
			return c
		}
		return strings.Compare(a.Value, b.Value)
	})
	return facts
}

// FactsFromEdges is the facts off a slot's head edges. Read-back order is
// deterministic, not the write order: predicate in allow-list order, then value
// bytewise. A caller that needs a list kept in order puts the ordinal in the
// literal.
func FactsFromEdges(edges []chaosdial.NodeEdge) []BlockFact {
	out := []BlockFact{}
	for _, e := range edges {
		if !slices.Contains(SlotFactPredicates, e.Predicate) || e.Domain == chaosdial.DomainBlob {
			continue
		}
		form := "literal"
		if e.Domain == chaosdial.DomainNode {
			form = "node"
		}
		out = append(out, BlockFact{Predicate: e.Predicate, Form: form, Value: e.Value})
	}
	return sortFacts(out)
}

// FactsFromQuads is the facts off raw quads (an as-of or batch read). A scalar
// object is its content hash and resolves through values; an object that does
// not resolve is a node token.
func FactsFromQuads(rows []chaosdial.QuadRow, values map[string]string) map[string][]BlockFact {
	byHash := make(map[string]string, len(SlotFactPredicates))
	for _, p := range SlotFactPredicates {
		byHash[chaosdial.ScopeHash(p)] = p
	}
	out := map[string][]BlockFact{}
	for _, r := range rows {
		predicate, ok := byHash[r.P]
		if !ok || strings.HasPrefix(r.O, "blob:") {
			continue
		}
		fact := BlockFact{Predicate: predicate, Form: "node", Value: r.O}
		if literal, ok := values[r.O]; ok {
			fact = BlockFact{Predicate: predicate, Form: "literal", Value: literal}
		}
		out[r.S] = append(out[r.S], fact)
	}
	for s, list := range out {
		out[s] = sortFacts(list)
	}
	return out
}

// FactScalarHashes is the scalar hashes of the fact objects among rows, to
// resolve in one call.
func FactScalarHashes(rows []chaosdial.QuadRow) []string {
	preds := make(map[string]bool, len(SlotFactPredicates))
	for _, p := range SlotFactPredicates {
		preds[chaosdial.ScopeHash(p)] = true
	}
	out := []string{}
	for _, r := range rows {
		if preds[r.P] && !strings.HasPrefix(r.O, "blob:") {
			out = append(out, r.O)
		}
	}
	return out
}
