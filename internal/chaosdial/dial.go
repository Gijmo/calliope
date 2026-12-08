package chaosdial

import "context"

// Dial is the surface the verbs write and read the chaos graph through. Live
// implements it over the REST doors and Fixture in memory.
type Dial interface {
	// Admit lands a batch of ops in scope. expect, when not empty, makes the
	// batch conditional: any failed expectation refuses the whole batch with an
	// Error of code conflict (returned, nothing written), distinct from a gate
	// refusal, which answers Admitted false.
	Admit(ctx context.Context, ops []Op, scope string, expect []Expect) (AdmitResult, error)
	// RegisterGraph is the idempotent graph ensure (chaos register_graph).
	RegisterGraph(ctx context.Context, name string) error
	NodeDictionary
	QuadReader
}

// NodeDictionary is the node dictionary half of a Dial: names, refs and edges.
type NodeDictionary interface {
	// FindByName is the node tokens of (kind, label).
	FindByName(ctx context.Context, kind, label string) ([]string, error)
	// ResolveNodes maps node tokens to their labels; an unknown token is
	// omitted.
	ResolveNodes(ctx context.Context, tokens []string) (map[string]string, error)
	// ResolveNodeRefs is the node dictionary's rows for these refs, keyed by
	// the node's hex token; Ref echoes the ref as sent, so a caller joins on it.
	// An unknown token is omitted; an unknown styx address refuses the whole
	// call (chaos resolve_node_refs, the legacy default).
	ResolveNodeRefs(ctx context.Context, tokens []string) (map[string]NodeRefRow, error)
	// ResolveRefsEcho is the same dictionary with missing_ok: rows in input
	// order, each echoing the ref as sent and carrying no token; well-formed
	// refs naming no live node land in Missing. A malformed ref still refuses.
	ResolveRefsEcho(ctx context.Context, refs []string) (RefsEcho, error)
	// Edges is the node's outbound edges, the heal-on-reuse read.
	Edges(ctx context.Context, token string) ([]NodeEdge, error)
	// FindByValue is the indexed literal point lookup.
	FindByValue(ctx context.Context, scope, predicate, value string) ([]string, error)
}

// QuadReader is the quad read half of a Dial.
type QuadReader interface {
	// QuadsFrom answers rows in wire form: s, p and g 64-hex, o 64-hex (node
	// token or scalar content-hash by the row's predicate) or blob:<id>. A nil
	// predicateNames asks every predicate; an empty graph asks every graph.
	QuadsFrom(
		ctx context.Context,
		subjects []string,
		asOfTx *int64,
		predicateNames []string,
		graph string,
	) ([]QuadRow, error)
	// ResolveScalars maps scalar content-hashes back to their interned values.
	ResolveScalars(ctx context.Context, hashes []string) (map[string]string, error)
	// History is the distinct transactions touching subjects and the node
	// objects ever asserted under a follow predicate, ascending.
	History(ctx context.Context, subjects, follow []string, graph string) ([]HistoryEntry, error)
	// HeldBlobs is the blob census's reporting half: every blob id this graph's
	// facts log names. An empty list is a report, never silence; the caller
	// treats an error as an incomplete census.
	HeldBlobs(ctx context.Context, graph string) ([]string, error)
}

// PlacedReader is the optional half of a Dial that delete_note retracts by:
// every current fact of a node, each with its scope. A dial without it makes
// that verb refuse rather than half-delete.
type PlacedReader interface {
	// PlacedEdges is every current outbound fact of a node (materialize_edges
	// full).
	PlacedEdges(ctx context.Context, token string) ([]PlacedEdge, error)
	// Referrers is every current inbound node fact onto a node (quads_to full).
	Referrers(ctx context.Context, token string) ([]PlacedEdge, error)
}

// Placed is the PlacedReader a dial offers, held as a concrete value.
type Placed struct{ PlacedReader }

// AsPlaced finds the PlacedReader a dial offers, looking through Attributed
// wrappers.
func AsPlaced(dial Dial) (Placed, bool) {
	for dial != nil {
		if p, ok := dial.(PlacedReader); ok {
			return Placed{PlacedReader: p}, true
		}
		w, ok := dial.(*Attributed)
		if !ok {
			return Placed{}, false
		}
		dial = w.Dial
	}

	return Placed{}, false
}

// Facet is a dial bound to its notes scope.
type Facet struct {
	Dial  Dial
	Scope string
}
