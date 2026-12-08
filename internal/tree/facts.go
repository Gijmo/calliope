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
func SlotFactPredicates() []string {
	return []string{
		authoredby,
		"writtenIn",
		"fromCheckpoint",
		quotes,
		links,
		writtenat,
		authorkind,
		contenthash,
		"signedAs",
		"inSeat",
		authored,
		"legacyId",
		spanfrom,
		spanto,
		turnsdigest,
	}
}

// nodeValued predicates take a node object, or its literal placeholder.
func nodeValued() []string {
	return []string{authoredby, "writtenIn", "fromCheckpoint", quotes, links, authored}
}

// repeatable predicates may appear more than once on a slot.
func repeatable() []string { return []string{quotes, links, authored} }

// updatable is what an update may carry: a rewrite replaces the hash and may
// add to the repeatable edges, and birth-only identity (who, where, when) is
// never rewritten by an edit. A segment's turn window may be added by an
// update, to backfill blocks written before one was stored.
func updatable() []string {
	return []string{contenthash, quotes, links, authored, spanfrom, spanto, turnsdigest}
}

// spanPredicates is a segment's turn window: one value each, replaced as a
// whole.
func spanPredicates() []string { return []string{spanfrom, spanto, turnsdigest} }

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
	for _, slotFact := range facts {
		pool := slotFact.Predicate
		err := checkFactForm(slotFact, mode)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(repeatable(), pool) {
			if slices.Contains(seen, pool) {
				return nil, factErr("facts: %s appears more than once", pool)
			}
			seen = append(seen, pool)
		}
		lit := ""
		if slotFact.Literal != nil {
			lit = *slotFact.Literal
		}
		err = checkShape(pool, lit)
		if err != nil {
			return nil, err
		}
		normal, err := normalizeFact(slotFact, text)
		if err != nil {
			return nil, err
		}
		out = append(out, normal)
	}

	return out, nil
}

func checkFactPredicate(pool, mode string) error {
	if !slices.Contains(SlotFactPredicates(), pool) {
		return factErr(
			"facts: predicate %s is not allowed (allowed: %s)",
			jsString(pool),
			strings.Join(SlotFactPredicates(), ", "),
		)
	}
	if mode == KindUpdate && !slices.Contains(updatable(), pool) {
		return factErr(
			"facts: %s is set when the block is added; an update may carry only %s",
			pool,
			strings.Join(updatable(), ", "),
		)
	}

	return nil
}

func checkFactForm(slotFact SlotFact, mode string) error {
	pool := slotFact.Predicate
	err := checkFactPredicate(pool, mode)
	if err != nil {
		return err
	}
	computed := pool == contenthash && slotFact.Node == nil
	if !computed && (slotFact.Node == nil) == (slotFact.Literal == nil) {
		return factErr("facts: %s needs exactly one of node or literal", pool)
	}
	if slotFact.Node != nil {
		err = checkFactNode(pool, *slotFact.Node)
		if err != nil {
			return err
		}
	}
	if slotFact.Literal != nil && *slotFact.Literal == "" {
		return factErr("facts: %s literal is empty", pool)
	}

	return checkFactDtype(pool, slotFact.Dtype)
}

func checkFactNode(pool, node string) error {
	if !slices.Contains(nodeValued(), pool) {
		return factErr("facts: %s takes a literal, not a node", pool)
	}
	if !hex64Re.MatchString(node) {
		return factErr("facts: %s node must be a 64-hex token", pool)
	}

	return nil
}

func checkFactDtype(pool string, dtype *string) error {
	if dtype == nil {
		return nil
	}
	if pool != writtenat {
		return factErr("facts: dtype applies only to writtenAt")
	}
	if *dtype != "instant" && *dtype != "wallclock" {
		return factErr("facts: writtenAt dtype must be instant or wallclock")
	}

	return nil
}

func normalizeFact(slotFact SlotFact, text string) (SlotFact, error) {
	switch slotFact.Predicate {
	case contenthash:
		want := TextHash(text)
		if slotFact.Literal != nil && strings.ToLower(*slotFact.Literal) != want {
			return SlotFact{}, factErr(
				"facts: contentHash %s does not match the text (sha256 %s); nothing written",
				*slotFact.Literal,
				want,
			)
		}

		return LiteralFact(contenthash, want), nil
	case writtenat:
		if slotFact.Dtype == nil {
			instantDtype := "instant"
			slotFact.Dtype = &instantDtype
		}
	}

	return slotFact, nil
}

// checkShape holds the literal forms of the predicates that have one.
func checkShape(pool, lit string) error {
	switch {
	case pool == "legacyId" && !digitsRe.MatchString(lit):
		return factErr("facts: legacyId must be a non-negative integer")
	case (pool == spanfrom || pool == spanto) && !integerRe.MatchString(lit):
		return factErr("facts: %s must be an integer seq", pool)
	case pool == turnsdigest && !digestRe.MatchString(lit):
		return factErr("facts: turnsDigest must be 16 lower-case hex")
	case pool == quotes && strings.HasPrefix(lit, "{"):
		return checkQuote(lit)
	}

	return nil
}

// checkQuote holds a JSON-object quote to the four members that identify a
// Moment.
func checkQuote(literal string) error {
	var parsed map[string]json.RawMessage
	err := json.Unmarshal([]byte(literal), &parsed)
	if err != nil {
		return factErr("facts: quotes literal starts with { but is not JSON")
	}
	for _, k := range []string{"session_uuid", "seq", "ts", "sha"} {
		if _, ok := parsed[k]; !ok {
			return factErr("facts: a JSON quote needs session_uuid, seq, ts and sha (missing %s)", k)
		}
	}

	return nil
}

func factTarget(slotFact SlotFact) chaosdial.Target {
	if slotFact.Node != nil {
		return chaosdial.Node(*slotFact.Node)
	}
	literal := ""
	if slotFact.Literal != nil {
		literal = *slotFact.Literal
	}
	if slotFact.Dtype != nil {
		return chaosdial.TypedLiteral(literal, *slotFact.Dtype)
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
		if e.Predicate == contenthash && e.Domain == chaosdial.DomainScalar {
			ops = append(ops, chaosdial.OpRemove(slot, contenthash, chaosdial.Literal(e.Value), e.Graph))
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
	carriesBound := slices.ContainsFunc(facts, func(f SlotFact) bool {
		return f.Predicate == spanfrom ||
			f.Predicate == spanto
	})
	if !carriesBound {
		return []chaosdial.Op{}
	}
	replaced := []string{turnsdigest}
	carried := map[string]bool{}
	for _, f := range facts {
		if slices.Contains(spanPredicates(), f.Predicate) {
			replaced = append(replaced, f.Predicate)
			carried[spanKey(f.Predicate, literalOf(f))] = true
		}
	}
	ops := []chaosdial.Op{}
	for _, e := range edges {
		if slices.Contains(replaced, e.Predicate) && e.Domain == chaosdial.DomainScalar &&
			!carried[spanKey(e.Predicate, e.Value)] {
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
		if slices.Contains(spanPredicates(), e.Predicate) && e.Domain == chaosdial.DomainScalar {
			held[spanKey(e.Predicate, e.Value)] = true
		}
	}
	out := []SlotFact{}
	for _, f := range facts {
		if slices.Contains(spanPredicates(), f.Predicate) && held[spanKey(f.Predicate, literalOf(f))] {
			out = append(out, f)
		}
	}

	return out
}

func sortFacts(facts []BlockFact) []BlockFact {
	slices.SortStableFunc(facts, func(a, b BlockFact) int {
		if c := slices.Index(SlotFactPredicates(), a.Predicate) - slices.Index(SlotFactPredicates(), b.Predicate); c != 0 {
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
	for _, nodeEdge := range edges {
		if !slices.Contains(SlotFactPredicates(), nodeEdge.Predicate) || nodeEdge.Domain == chaosdial.DomainBlob {
			continue
		}
		form := literal2
		if nodeEdge.Domain == chaosdial.DomainNode {
			form = "node"
		}
		out = append(out, BlockFact{Predicate: nodeEdge.Predicate, Form: form, Value: nodeEdge.Value})
	}

	return sortFacts(out)
}

// FactsFromQuads is the facts off raw quads (an as-of or batch read). A scalar
// object is its content hash and resolves through values; an object that does
// not resolve is a node token.
func FactsFromQuads(rows []chaosdial.QuadRow, values map[string]string) map[string][]BlockFact {
	byHash := make(map[string]string, len(SlotFactPredicates()))
	for _, p := range SlotFactPredicates() {
		byHash[chaosdial.ScopeHash(p)] = p
	}
	out := map[string][]BlockFact{}
	for _, quadRow := range rows {
		predicate, ok := byHash[quadRow.P]
		if !ok || strings.HasPrefix(quadRow.O, "blob:") {
			continue
		}
		fact := BlockFact{Predicate: predicate, Form: "node", Value: quadRow.O}
		if literal, ok := values[quadRow.O]; ok {
			fact = BlockFact{Predicate: predicate, Form: literal2, Value: literal}
		}
		out[quadRow.S] = append(out[quadRow.S], fact)
	}
	for s, list := range out {
		out[s] = sortFacts(list)
	}

	return out
}

// FactScalarHashes is the scalar hashes of the fact objects among rows, to
// resolve in one call.
func FactScalarHashes(rows []chaosdial.QuadRow) []string {
	preds := make(map[string]bool, len(SlotFactPredicates()))
	for _, p := range SlotFactPredicates() {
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
