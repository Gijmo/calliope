package chaosdial

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"git.notusmi.com/rob/calliope/internal/instant"
)

// FixtureAuthor is the transaction author of every Fixture history entry (the
// door's are themis-resolved).
const FixtureAuthor = "fixture"

// AdmitCall is one batch a Fixture was asked to admit.
type AdmitCall struct {
	Ops   []Op
	Scope string
}

// FactEntry is one line of a Fixture's append-only edge log: every applied edge
// op stamped with its admit's transaction, so as-of reads and history answer the
// questions the door does.
type FactEntry struct {
	Tx        int64
	S         string
	Predicate string
	Value     string
	Domain    string
	Added     bool
	// Graph is the scope token the fact was asserted or retracted in.
	Graph string
}

// typedLiteral is the stored form of a typed scalar, as chaos holds it: the
// edge's Value is what a read answers (an instant's Eastern rendering), while
// the identity a retract must hit is dtype and canonical value.
type typedLiteral struct {
	dtype  string
	stored string
}

type fixtureEdge struct {
	NodeEdge

	typed *typedLiteral
	graph string
}

// ordered is a map that keeps first-insertion order the way a JavaScript Map
// does: setting an existing key keeps its place, deleting removes it.
type ordered[V any] struct {
	keys []string
	vals map[string]V
}

func newOrdered[V any]() *ordered[V] { return &ordered[V]{vals: map[string]V{}} }

func (o *ordered[V]) set(key string, v V) {
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = v
}

func (o *ordered[V]) del(key string) {
	delete(o.vals, key)
	o.keys = slices.DeleteFunc(o.keys, func(k string) bool { return k == key })
}

func (o *ordered[V]) values() []V {
	out := make([]V, 0, len(o.keys))
	for _, k := range o.keys {
		out = append(out, o.vals[k])
	}

	return out
}

// Fixture is the in-memory, deterministic Dial. Node tokens are minted as 64-hex
// counters (1, 2, ... zero-padded) and transactions count from 1, which is what
// the contract tape was recorded against. The zero value is not ready; use
// NewFixture.
type Fixture struct {
	mu sync.Mutex

	// Admits records every Admit call, refused or not.
	Admits []AdmitCall
	// Graphs are the names RegisterGraph was given.
	Graphs map[string]struct{}
	// FactLog is the append-only edge log.
	FactLog []FactEntry
	// GraphScoped makes a removeEdge retract only a fact held in its own graph
	// (the op's graph, else the batch scope), as chaos does.
	GraphScoped bool
	// FailHeldBlobs makes HeldBlobs fail: an incomplete census.
	FailHeldBlobs bool

	refuse     bool
	refuseWith []any
	txSeq      int64
	seq        int64
	byName     map[string]string
	labels     map[string]string
	kinds      map[string]string
	nodeEdges  map[string][]*fixtureEdge
	styxOf     map[string]string
	styxOrder  []string
}

// NewFixture is an empty Fixture.
func NewFixture() *Fixture {
	return &Fixture{
		Graphs:    map[string]struct{}{},
		byName:    map[string]string{},
		labels:    map[string]string{},
		kinds:     map[string]string{},
		nodeEdges: map[string][]*fixtureEdge{},
		styxOf:    map[string]string{},
	}
}

// RefuseAll makes every following Admit refuse with these violations.
func (f *Fixture) RefuseAll(violations []any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refuse, f.refuseWith = true, violations
}

// AcceptAll lifts RefuseAll.
func (f *Fixture) AcceptAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refuse, f.refuseWith = false, nil
}

func nameKey(kind, label string) string {
	return kind + "\x1f" + strings.ToLower(strings.TrimSpace(label))
}

// JSONText is JSON.stringify of a string: the quoted form a detail line spells a
// value in, with no markup escaping.
func JSONText(s string) string {
	var out strings.Builder
	out.WriteByte('"')
	for i := 0; i < len(s); {
		char, size := utf8.DecodeRuneInString(s[i:])
		i += size
		out.WriteString(escapeJSONRune(char))
	}
	out.WriteByte('"')

	return out.String()
}

func escapeJSONRune(char rune) string {
	switch {
	case char == '"':
		return `\"`
	case char == '\\':
		return `\\`
	case char < ' ' || char == '\u2028' || char == '\u2029':
		return controlEscape(char)
	}

	return string(char)
}

func controlEscape(char rune) string {
	switch char {
	case '\n':
		return `\n`
	case '\r':
		return `\r`
	case '\t':
		return `\t`
	case '\b':
		return `\b`
	case '\f':
		return `\f`
	}

	return fmt.Sprintf(`\u%04x`, char)
}

// storedLiteral is what chaos stores for a typed literal (the fixture's
// normaliser).
func storedLiteral(value, dtype string) (string, error) {
	var canonical string
	var found bool
	switch dtype {
	case instant.DtypeInstant:
		canonical, found = instant.CanonicalInstant(value)
	case instant.DtypeWallclock:
		canonical, found = instant.CanonicalWallclock(value)
	}
	if !found {
		return "", newError(CodeBadResult, fmt.Sprintf("fixture: %s is not a valid %s literal", JSONText(value), dtype))
	}

	return canonical, nil
}

// Admit applies the batch: it mints a node per createNode, then applies each
// addEdge and removeEdge in order under one transaction. A batch that fails
// partway keeps what it applied, as the fixture has always done.
func (f *Fixture) Admit(_ context.Context, ops []Op, scope string, expect []Expect) (AdmitResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Admits = append(f.Admits, AdmitCall{Ops: ops, Scope: scope})
	for i, x := range expect {
		if failure := f.expectFailure(i, x); failure != "" {
			return AdmitResult{}, newError(CodeConflict, "admit: conflict: "+failure)
		}
	}
	if f.refuse {
		return AdmitResult{Admitted: false, Minted: []string{}, Violations: f.refuseWith}, nil
	}
	minted, batchLabels := f.mintBatch(ops)
	resolveRef := func(v any) string {
		raw := asStr(v)
		if token, ok := batchLabels[raw]; ok {
			return token
		}

		return raw
	}
	f.txSeq++
	txn := f.txSeq
	graph := ScopeHash(scope)
	for _, operation := range ops {
		var err error
		switch operation.Name() {
		case addedge:
			err = f.applyAdd(operation, graph, txn, resolveRef)
		case removeedge:
			err = f.applyRemove(operation, graph, txn, resolveRef)
		}
		if err != nil {
			return AdmitResult{}, err
		}
	}

	return AdmitResult{Admitted: true, Minted: minted, Violations: []any{}, Tx: &txn}, nil
}

// FindByName is the node minted (or seeded) under (kind, label), ignoring case
// and surrounding space in the label.
func (f *Fixture) FindByName(_ context.Context, kind, label string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if hit, ok := f.byName[nameKey(kind, label)]; ok {
		return []string{hit}, nil
	}

	return []string{}, nil
}

// ResolveNodes maps minted tokens to their labels.
func (f *Fixture) ResolveNodes(_ context.Context, tokens []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, t := range tokens {
		if label, ok := f.labels[t]; ok {
			out[t] = label
		}
	}

	return out, nil
}

// AssignStyx gives a fixture node a styx address (bare body): what chaos mints
// and the dial resolves.
func (f *Fixture) AssignStyx(token, styx string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.styxOf[token]; !ok {
		f.styxOrder = append(f.styxOrder, token)
	}
	f.styxOf[token] = styx
}

// ResolveNodeRefs answers the dictionary row of each ref that names a node: an
// unknown hex token is omitted, an unknown address refuses the call.
func (f *Fixture) ResolveNodeRefs(_ context.Context, tokens []string) (map[string]NodeRefRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]NodeRefRow{}
	for _, tester := range tokens {
		token := f.tokenOf(tester)
		if token == "" {
			if !IsNodeToken(tester) {
				return nil, newError(CodeWireError, fmt.Sprintf("resolve_node_refs: bad_args: %s resolves to no live node", tester))
			}

			continue
		}
		if kind, ok := f.kinds[token]; ok {
			if _, dup := out[token]; !dup {
				out[token] = NodeRefRow{Ref: tester, Label: f.labels[token], Kind: kind}
			}
		}
	}

	return out, nil
}

// ResolveRefsEcho answers rows in input order, each echoing its ref; refs
// naming no node land in Missing.
func (f *Fixture) ResolveRefsEcho(_ context.Context, refs []string) (RefsEcho, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := RefsEcho{Refs: []NodeRefRow{}, Missing: []string{}}
	for _, ref := range refs {
		token := f.tokenOf(ref)
		kind, ok := f.kinds[token]
		if token == "" || !ok {
			out.Missing = append(out.Missing, ref)

			continue
		}
		out.Refs = append(out.Refs, NodeRefRow{Ref: ref, Label: f.labels[token], Kind: kind})
	}

	return out, nil
}

// Edges is the node's current outbound edges.
func (f *Fixture) Edges(_ context.Context, token string) ([]NodeEdge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]NodeEdge, 0, len(f.nodeEdges[token]))
	for _, e := range f.nodeEdges[token] {
		out = append(out, e.NodeEdge)
	}

	return out, nil
}

// RegisterGraph records the graph name.
func (f *Fixture) RegisterGraph(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Graphs[name] = struct{}{}

	return nil
}

// PlacedEdges is every current outbound fact of a node with its scope.
func (f *Fixture) PlacedEdges(_ context.Context, token string) ([]PlacedEdge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.placed(func(p PlacedEdge) bool { return p.Subject == token }), nil
}

// Referrers is every current inbound node fact onto a node with its scope.
func (f *Fixture) Referrers(_ context.Context, token string) ([]PlacedEdge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.placed(func(p PlacedEdge) bool { return p.IsNode && p.Value == token }), nil
}

func quadObject(entry FactEntry) string {
	switch entry.Domain {
	case DomainBlob:
		return "blob:" + entry.Value
	case DomainNode:
		return entry.Value
	}

	return ScopeHash(entry.Value)
}

// QuadsFrom answers the facts of subjects in wire form, as of tx when asOfTx is
// set. It ignores graph: the fixture is single-graph.
func (f *Fixture) QuadsFrom(
	_ context.Context,
	subjects []string,
	asOfTx *int64,
	predicateNames []string,
	_ string,
) ([]QuadRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	live := newOrdered[FactEntry]()
	for _, factEntry := range f.FactLog {
		if asOfTx != nil && factEntry.Tx > *asOfTx {
			continue
		}
		key := factEntry.S + "\x1f" + factEntry.Predicate + "\x1f" + factEntry.Value
		if factEntry.Added {
			live.set(key, factEntry)
		} else {
			live.del(key)
		}
	}
	out := []QuadRow{}
	for _, entry := range live.values() {
		if !slices.Contains(subjects, entry.S) {
			continue
		}
		if predicateNames != nil && !slices.Contains(predicateNames, entry.Predicate) {
			continue
		}
		out = append(out, QuadRow{S: entry.S, P: ScopeHash(entry.Predicate), O: quadObject(entry), G: "00"})
	}

	return out, nil
}

// ResolveScalars inverts only the requested scalar hashes.
func (f *Fixture) ResolveScalars(_ context.Context, hashes []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, e := range f.FactLog {
		if e.Domain != DomainScalar {
			continue
		}
		if h := ScopeHash(e.Value); slices.Contains(hashes, h) {
			out[h] = e.Value
		}
	}

	return out, nil
}

// HeldBlobs lists every blob id the fact log names, in numeric order; it fails
// when FailHeldBlobs is set.
func (f *Fixture) HeldBlobs(_ context.Context, _ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailHeldBlobs {
		return nil, newError(CodeWireError, "held_blobs: fixture refuses")
	}
	held := map[string]struct{}{}
	for _, e := range f.FactLog {
		if e.Domain == DomainBlob {
			held[e.Value] = struct{}{}
		}
	}
	out := make([]string, 0, len(held))
	for id := range held {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) < len(out[j])
		}

		return out[i] < out[j]
	})

	return out, nil
}

// History is the distinct transactions touching subjects and the node objects
// ever asserted under a follow predicate, ascending, with no timestamp.
func (f *Fixture) History(_ context.Context, subjects, follow []string, _ string) ([]HistoryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	closure := map[string]struct{}{}
	for _, s := range subjects {
		closure[s] = struct{}{}
	}
	for _, e := range f.FactLog {
		if _, in := closure[e.S]; in && e.Added && e.Domain == DomainNode && slices.Contains(follow, e.Predicate) {
			closure[e.Value] = struct{}{}
		}
	}
	seen := map[int64]struct{}{}
	out := []HistoryEntry{}
	for _, factEntry := range f.FactLog {
		if _, in := closure[factEntry.S]; !in {
			continue
		}
		if _, dup := seen[factEntry.Tx]; dup {
			continue
		}
		seen[factEntry.Tx] = struct{}{}
		out = append(out, HistoryEntry{Tx: factEntry.Tx, Author: FixtureAuthor})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Tx < out[j].Tx })

	return out, nil
}

// FindByValue is the scoped literal point lookup as the door answers it: only
// literal facts asserted in scope (by name or by token) match.
func (f *Fixture) FindByValue(_ context.Context, scope, predicate, value string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	scopes := []string{ScopeHash(scope), GraphToken(scope)}
	hits := f.placed(func(p PlacedEdge) bool {
		return !p.IsNode && p.Predicate == predicate && p.Value == value && slices.Contains(scopes, p.Graph)
	})
	out := make([]string, 0, len(hits))
	for _, p := range hits {
		out = append(out, p.Subject)
	}
	sort.Strings(out)

	return out, nil
}

// Seed pre-registers a node as if it existed on the dictionary.
func (f *Fixture) Seed(kind, label, token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byName[nameKey(kind, label)] = token
	f.labels[token] = label
	f.kinds[token] = kind
}

// mintBatch mints a node per createNode op and answers the tokens and the
// batch's label-to-token map.
func (f *Fixture) mintBatch(ops []Op) ([]string, map[string]string) {
	batchLabels := map[string]string{}
	minted := []string{}
	for _, operation := range ops {
		if operation.Name() != createnode {
			continue
		}
		f.seq++
		token := fmt.Sprintf("%064x", f.seq)
		kind, label := asStr(operation[kind2]), asStr(operation[label2])
		f.byName[nameKey(kind, label)] = token
		f.labels[token] = label
		f.kinds[token] = kind
		if _, taken := batchLabels[label]; label != "" && !taken {
			batchLabels[label] = token
		}
		minted = append(minted, token)
	}

	return minted, batchLabels
}

// expectFailure answers "" when the slot holds exactly expect.held (themis's set
// semantics: order-free, duplicates collapse; the fixture is single-graph, so g
// is not consulted), else the failure detail in chaos's pinned shape.
func (f *Fixture) expectFailure(idx int, expect Expect) string {
	want := map[string]struct{}{}
	for _, held := range expect.Held {
		want[heldKey(held)] = struct{}{}
	}
	have := map[string]struct{}{}
	for _, e := range f.nodeEdges[expect.S] {
		if e.Predicate == expect.Predicate {
			have[domainKey(e.Domain, e.Value)] = struct{}{}
		}
	}
	if sameKeys(want, have) {
		return ""
	}
	rev := 0
	for _, e := range f.FactLog {
		if e.S == expect.S && e.Predicate == expect.Predicate {
			rev++
		}
	}
	g := "*"
	if expect.G != nil {
		g = *expect.G
	}

	return fmt.Sprintf("expect[%d] s=%s predicate=%s g=%s want=held have=rev:%d", idx, expect.S, expect.Predicate, g, rev)
}

func sameKeys(want, have map[string]struct{}) bool {
	if len(want) != len(have) {
		return false
	}
	for k := range want {
		if _, ok := have[k]; !ok {
			return false
		}
	}

	return true
}

func domainKey(domain, value string) string { return domain + "\x00" + value }

func heldKey(held Held) string {
	switch {
	case held.Blob != nil:
		return domainKey(DomainBlob, *held.Blob)
	case held.Node != nil:
		return domainKey(DomainNode, *held.Node)
	}
	value := ""
	if held.Literal != nil {
		value = *held.Literal
	}

	return domainKey(DomainScalar, value)
}

func (f *Fixture) applyAdd(opn Op, graph string, txID int64, resolveRef func(any) string) error {
	from := resolveRef(opn[fromID2])
	toNode, toBlob := opn[toNode], opn["to_blob"]
	hasBlob := toBlob != nil
	isNode := !hasBlob && toNode != nil
	edge := &fixtureEdge{graph: graph}
	edge.Predicate = asStr(opn[predicate2])
	edge.IsNode = isNode
	switch {
	case hasBlob:
		edge.Value, edge.Domain = asStr(toBlob), DomainBlob
	case isNode:
		edge.Value, edge.Domain = resolveRef(toNode), DomainNode
	default:
		edge.Value, edge.Domain = asStr(opn[toLiteral]), DomainScalar
	}
	dtype, _ := opn[dtype].(string)
	if !isNode && !hasBlob && dtype != "" {
		err := typeEdge(edge, asStr(opn[toLiteral]), dtype)
		if err != nil {
			return err
		}
	}
	f.nodeEdges[from] = append(f.nodeEdges[from], edge)
	f.FactLog = append(f.FactLog, FactEntry{
		Tx: txID, S: from, Predicate: edge.Predicate, Value: edge.Value,
		Domain: edge.Domain, Added: true, Graph: graph,
	})

	return nil
}

// typeEdge stores a typed literal on the edge: the canonical text for a
// wallclock, the Eastern rendering of the microseconds for an instant.
func typeEdge(edge *fixtureEdge, literal, dtype string) error {
	stored, err := storedLiteral(literal, dtype)
	if err != nil {
		return err
	}
	edge.typed = &typedLiteral{dtype: dtype, stored: stored}
	edge.Value = stored
	if dtype == instant.DtypeInstant {
		micros, perr := strconv.ParseInt(stored, 10, 64)
		if perr == nil {
			edge.Value, perr = instant.RenderEastern(micros)
		}
		if perr != nil {
			return newError(CodeBadResult, fmt.Sprintf("fixture: %s is not a valid %s literal", JSONText(stored), dtype))
		}
	}

	return nil
}

func removeValue(operation Op, resolveRef func(any) string) string {
	if toBlob := operation["to_blob"]; toBlob != nil {
		return asStr(toBlob)
	}
	if value := resolveRef(operation[toNode]); value != "" {
		return value
	}

	return asStr(operation[toLiteral])
}

func (f *Fixture) applyRemove(operation Op, graph string, txn int64, resolveRef func(any) string) error {
	from := resolveRef(operation[fromID2])
	hasBlob := operation["to_blob"] != nil
	value := removeValue(operation, resolveRef)
	rdtype, _ := operation[dtype].(string)
	rstored := ""
	if rdtype != "" && !hasBlob {
		var err error
		rstored, err = storedLiteral(value, rdtype)
		if err != nil {
			return err
		}
	}
	inGraph := graph
	if pin, ok := operation[graph2].(string); ok {
		inGraph = pin
	}
	target := removeTarget{
		predicate: asStr(operation[predicate2]), graph: inGraph, value: value, dtype: rdtype, stored: rstored,
	}
	var removed *fixtureEdge
	kept := []*fixtureEdge{}
	for _, fixtureEdge := range f.nodeEdges[from] {
		if f.removeHits(fixtureEdge, target) {
			if removed == nil {
				removed = fixtureEdge
			}

			continue
		}
		kept = append(kept, fixtureEdge)
	}
	f.nodeEdges[from] = kept
	if removed != nil {
		f.FactLog = append(f.FactLog, FactEntry{
			Tx: txn, S: from, Predicate: removed.Predicate, Value: removed.Value,
			Domain: removed.Domain, Added: false, Graph: removed.graph,
		})
	}

	return nil
}

// removeTarget is the edge a removeEdge op names.
type removeTarget struct {
	predicate, graph, value, dtype, stored string
}

func (f *Fixture) removeHits(entry *fixtureEdge, target removeTarget) bool {
	if entry.Predicate != target.predicate {
		return false
	}
	if f.GraphScoped && entry.graph != target.graph {
		return false
	}
	if target.dtype == "" {
		return entry.typed == nil && entry.Value == target.value
	}

	return entry.typed != nil && entry.typed.dtype == target.dtype && entry.typed.stored == target.stored
}

// tokenOf is a ref as sent (hex, bare styx or styx://) to the token it names, or
// "" when it names no node.
func (f *Fixture) tokenOf(ref string) string {
	body := strings.TrimPrefix(ref, "styx://")
	if IsNodeToken(body) {
		if _, ok := f.kinds[body]; ok {
			return body
		}

		return ""
	}
	for _, token := range f.styxOrder {
		if f.styxOf[token] == body {
			return token
		}
	}

	return ""
}

// placed replays the log into the current facts, each with its scope, in
// first-assertion order.
func (f *Fixture) placed(keep func(PlacedEdge) bool) []PlacedEdge {
	live := newOrdered[PlacedEdge]()
	for _, factEntry := range f.FactLog {
		key := fmt.Sprintf("%q|%q|%q", factEntry.S, factEntry.Predicate, factEntry.Value)
		if !factEntry.Added {
			live.del(key)

			continue
		}
		live.set(key, PlacedEdge{
			Subject: factEntry.S, Predicate: factEntry.Predicate, Value: factEntry.Value,
			IsNode: factEntry.Domain == DomainNode, Domain: factEntry.Domain, Graph: factEntry.Graph,
		})
	}
	out := []PlacedEdge{}
	for _, p := range live.values() {
		if keep(p) {
			out = append(out, p)
		}
	}

	return out
}

var (
	_ Dial         = (*Fixture)(nil)
	_ PlacedReader = (*Fixture)(nil)
)
