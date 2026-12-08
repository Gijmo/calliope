package chaosdial

import (
	"encoding/json"
	"fmt"
	"strconv"

	"git.notusmi.com/rob/stellar-core-go/chaosid"
)

// Op is one admit op: the friendly wire dict themis parses (createNode,
// addEdge, removeEdge, relabel).
type Op map[string]any

// Name is the op's kind, or "".
func (o Op) Name() string { return asStr(o["op"]) }

// OpCreate builds a mint op; the token returns in AdmitResult.Minted.
func OpCreate(kind, label string) Op {
	return Op{"op": createnode, kind2: kind, label2: label}
}

// Target is an edge's object: exactly one of the three domains. A literal
// (scalar), a node token or batch-local label, or a blob id (decimal string,
// bigint-safe).
type Target struct {
	ToLiteral *string
	// Dtype is the literal's dtype (instant or wallclock); the gate normalises
	// it.
	Dtype  string
	ToNode *string
	ToBlob *string
}

// Literal is a scalar target.
func Literal(value string) Target { return Target{ToLiteral: &value} }

// TypedLiteral is a scalar target under a dtype.
func TypedLiteral(value, dtype string) Target { return Target{ToLiteral: &value, Dtype: dtype} }

// Node is a node target: a token or a batch label.
func Node(ref string) Target { return Target{ToNode: &ref} }

// Blob is a blob target by its decimal id.
func Blob(id string) Target { return Target{ToBlob: &id} }

func ptrAny(p *string) any {
	if p == nil {
		return nil
	}

	return *p
}

func (t Target) fields() Op {
	file := Op{toLiteral: ptrAny(t.ToLiteral), toNode: ptrAny(t.ToNode)}
	if t.ToBlob != nil {
		file["to_blob"] = *t.ToBlob
	}
	if t.Dtype != "" {
		file[dtype] = t.Dtype
	}

	return file
}

// OpAdd asserts one edge.
func OpAdd(fromID, predicate string, target Target) Op {
	op := target.fields()
	op["op"] = addedge
	op[fromID2] = fromID
	op[predicate2] = predicate

	return op
}

// OpRemove retracts one edge. graph, when not empty, is the 64-hex scope the
// fact actually lives in; empty, the retraction lands in the batch's scope.
func OpRemove(fromID, predicate string, target Target, graph string) Op {
	operation := target.fields()
	operation["op"] = removeedge
	operation[fromID2] = fromID
	operation[predicate2] = predicate
	if graph != "" {
		operation[graph2] = graph
	}

	return operation
}

// Held is one held value of an Expect: the tagged form themis admit accepts.
// Exactly one of Literal, Node, Blob is set.
type Held struct {
	Literal *string `json:"literal,omitempty"`
	Dtype   string  `json:"dtype,omitempty"`
	Lang    string  `json:"lang,omitempty"`
	Node    *string `json:"node,omitempty"`
	Blob    *string `json:"$blob,omitempty"`
}

// HeldLiteral is a literal held value.
func HeldLiteral(value string) Held { return Held{Literal: &value} }

// HeldNode is a node held value.
func HeldNode(token string) Held { return Held{Node: &token} }

// HeldBlob is a blob held value by its decimal id.
func HeldBlob(id string) Held { return Held{Blob: &id} }

// Expect is one slot precondition on an admit batch: the batch commits only if
// every expectation holds, else it is refused with a conflict and nothing is
// written. Held states the slot's current object set exactly (value-CAS:
// order-free, blind to A-B-A). G nil means every graph.
type Expect struct {
	S         string  `json:"s"`
	Predicate string  `json:"predicate"`
	G         *string `json:"g,omitempty"`
	Held      []Held  `json:"held"`
}

// ExpectHeldBlob expects the (slot, tree-style predicate) to hold exactly one
// blob.
func ExpectHeldBlob(s, predicate, blobID string) Expect {
	return Expect{S: s, Predicate: predicate, Held: []Held{HeldBlob(blobID)}}
}

// AdmitResult is the gate's answer: admitted, or refused with violations.
type AdmitResult struct {
	Admitted   bool
	Minted     []string
	Violations []any
	// Tx is the graph transaction the batch landed as; nil when the gate
	// answered none.
	Tx *int64
}

// QuadRow is one raw quad off the graph in wire form.
type QuadRow struct {
	S string `json:"s"`
	P string `json:"p"`
	O string `json:"o"`
	G string `json:"g"`
}

// HistoryEntry is one transaction in a history listing.
type HistoryEntry struct {
	Tx     int64   `json:"tx"`
	At     *string `json:"at"`
	Author string  `json:"author"`
	Note   string  `json:"note"`
}

// The domains of an edge's object.
const (
	DomainNode   = "node"
	DomainScalar = "scalar"
	DomainBlob   = "blob"
)

// NodeEdge is one outbound edge as materialize_edges answers it. Domain is the
// object's recorded domain; for a blob edge Value is the decimal blob id.
type NodeEdge struct {
	Predicate string `json:"predicate"`
	Value     string `json:"value"`
	IsNode    bool   `json:"is_node"`
	Domain    string `json:"domain"`
}

// PlacedEdge is one current fact touching a node, with the scope it was
// asserted in: what a retraction must pin to. Outbound, Subject is the node
// itself; inbound, Subject is the referrer and Value the node. Graph is 64-hex,
// or "" when the door named no scope for the fact, and then a retraction rides
// the batch's own scope.
type PlacedEdge struct {
	Subject   string `json:"subject"`
	Predicate string `json:"predicate"`
	Value     string `json:"value"`
	IsNode    bool   `json:"is_node"`
	Domain    string `json:"domain"`
	Graph     string `json:"graph"`
}

// NodeRefRow is one node-dictionary row off resolve_node_refs. Location and
// Owner are empty when the wire row carried none. Ref is the ref as the caller
// sent it (the first one sent, when two name one node); a chaos that predates
// the echo sends none and Ref is empty.
type NodeRefRow struct {
	Ref      string `json:"ref,omitempty"`
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	Location string `json:"location,omitempty"`
	Owner    string `json:"owner,omitempty"`
}

// RefsEcho is resolve_node_refs with missing_ok: rows in input order, each
// echoing the ref as sent and carrying no token; well-formed refs naming no
// live node land in Missing.
type RefsEcho struct {
	Refs    []NodeRefRow
	Missing []string
}

// ScopeHash is the SHA-256 name-hash of a bare graph or scope name: the chaos
// identity form.
func ScopeHash(name string) string { return chaosid.NameHashHex(name) }

// IsNodeToken reports whether token is a well-formed node token: 64 lowercase
// hex characters.
func IsNodeToken(token string) bool { return chaosid.IsHash(token) }

// GraphToken is a scope the wire answered by name or by token, as the 64-hex
// token.
func GraphToken(graph string) string {
	if IsNodeToken(graph) {
		return graph
	}

	return ScopeHash(graph)
}

// PlacedGraph is the scope a placed read answered, as a token, or "" when it
// answered none, so the retraction falls back to the batch's scope.
func PlacedGraph(graph string) string {
	if graph == "" {
		return ""
	}

	return GraphToken(graph)
}

// ChaosRows is the rows of a chaos list read. chaos answered a bare array until
// every MCP answer became object-rooted ({items: [...]}); a reader takes both.
// It answers false when the reply is neither: an error body, a scalar.
func ChaosRows(raw any) ([]any, bool) {
	switch v := raw.(type) {
	case []any:
		return v, true
	case map[string]any:
		if items, ok := v[items].([]any); ok && len(v) == 1 {
			return items, true
		}
	}

	return nil, false
}

// asStr is the one scalar-to-string of the wire: a string as itself, a number
// or boolean spelled, everything else empty.
func asStr(v any) string {
	switch value := v.(type) {
	case string:
		return value
	case bool:
		return strconv.FormatBool(value)
	case json.Number:
		return numberText(value.String())
	case float64:
		return numberText(strconv.FormatFloat(value, 'g', -1, 64))
	case float32:
		return numberText(strconv.FormatFloat(float64(value), 'g', -1, 32))
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprint(value)
	}

	return ""
}

// numberText spells a JSON number the way a JavaScript String(n) does for the
// values the wire carries: an integral value without a fraction or exponent.
func numberText(text string) string {
	_, err := strconv.ParseInt(text, 10, 64)
	if err == nil {
		return text
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return text
	}

	return strconv.FormatFloat(f, 'f', -1, 64)
}
