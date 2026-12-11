package notes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/instant"
	"git.notusmi.com/rob/calliope/internal/tree"
)

// The generations a sink's body write can produce.
const (
	GenerationMinted     = "minted"
	GenerationSuperseded = "superseded"
	GenerationNooped     = "nooped"
)

// SinkResult is the sink's answer: the note and what this call did to its body.
type SinkResult struct {
	NodeID string `json:"node_id"`
	// Created is whether this call minted the note's graph identity.
	Created bool `json:"created"`
	// Generation is what the body write did: minted the first generation,
	// superseded the active one, or no-oped on an identical body.
	Generation string `json:"generation"`
}

// NotesSinkError is a structured sink failure (admit refusals surface verbatim).
type NotesSinkError struct {
	Msg        string
	Violations []any
}

func (e *NotesSinkError) Error() string { return e.Msg }

// WriteDocumentInput is the dissolve write payload: the phdb /write/document
// wire contract, verbatim.
type WriteDocumentInput struct {
	// SourcePath is the dissolved note's vault-relative source path (the dedup
	// anchor).
	SourcePath string `json:"source_path"`
	// BodyText is the note body, stored verbatim.
	BodyText string `json:"body_text"`
	// SchemaType is the schema.org @type; the dissolve default.
	SchemaType *string `json:"schema_type,omitempty"`
	// Subject is the note's display title.
	Subject *string `json:"subject,omitempty"`
	// FilePath is the absolute file path at dissolve time (provenance).
	FilePath *string `json:"file_path,omitempty"`
	// Mtime is the source note's frontmatter updated (ISO-8601).
	Mtime *string `json:"mtime,omitempty"`
	// Ctime is the source note's frontmatter created (ISO-8601).
	Ctime *string `json:"ctime,omitempty"`
	// SourceKind is the capture-kind provenance tag.
	SourceKind *string `json:"source_kind,omitempty"`
	// RawHash is the dedup hash override; defaults to sha256(BodyText).
	RawHash *string `json:"raw_hash,omitempty"`
}

func orString(p *string, def string) string {
	if p == nil {
		return def
	}

	return *p
}

// provenanceAttrs is the provenance attributes as (predicate, value) pairs;
// absent is unset.
func provenanceAttrs(input WriteDocumentInput, dissolvedAt *string) *Attrs {
	attrs := &Attrs{}
	attrs.Set(sourcePath, input.SourcePath)
	attrs.Set(rawHash, orString(input.RawHash, tree.TextHash(input.BodyText)))
	attrs.Set(sourceKind, orString(input.SourceKind, "vault-note"))
	for _, kv := range []struct {
		predicate string
		value     *string
	}{{mtime, input.Mtime}, {ctime, input.Ctime}, {title, input.Subject}} {
		if kv.value != nil {
			attrs.Set(kv.predicate, *kv.value)
		}
	}
	attrs.Set(schemaType, orString(input.SchemaType, "DigitalDocument"))
	if input.FilePath != nil {
		attrs.Set("file_path", *input.FilePath)
	}
	if dissolvedAt != nil {
		attrs.Set("dissolved_at", *dissolvedAt)
	}

	return attrs
}

// heldAttr is an outbound edge as the reconcile reads it (placed when the dial
// can).
type heldAttr struct {
	predicate string
	value     string
	isNode    bool
	graph     string
}

func readHeld(ctx context.Context, dial chaosdial.Dial, nodeID string) ([]heldAttr, error) {
	if placed, ok := chaosdial.AsPlaced(dial); ok {
		edges, err := placed.PlacedEdges(ctx, nodeID)
		out := make([]heldAttr, 0, len(edges))
		for _, e := range edges {
			out = append(out, heldAttr{e.Predicate, e.Value, e.IsNode, e.Graph})
		}

		if err != nil {
			return out, fmt.Errorf("chaosdial.PlacedReader.PlacedEdges: %w", err)
		}

		return out, nil
	}
	edges, err := dial.Edges(ctx, nodeID)
	out := make([]heldAttr, 0, len(edges))
	for _, e := range edges {
		out = append(out, heldAttr{e.Predicate, e.Value, e.IsNode, ""})
	}

	if err != nil {
		return out, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
	}

	return out, nil
}

func supersededTargets(held heldAttr, predicate string, keptTwin bool) []chaosdial.Target {
	switch {
	case held.isNode:
		return []chaosdial.Target{chaosdial.Node(held.value)}
	case keptTwin:
		return []chaosdial.Target{chaosdial.Literal(held.value)}
	}

	return chaosdial.RetractTargets(predicate, held.value)
}

// reconcileOps are the ops that bring the note's provenance attribute edges to
// next: assert missing values, retract superseded ones.
func reconcileOps(nodeID string, current []heldAttr, next *Attrs) []chaosdial.Op {
	ops := []chaosdial.Op{}
	for _, want := range next.Pairs() {
		kept := false
		for _, held := range current {
			if held.predicate != want.Predicate {
				continue
			}
			same := instant.SameValue(want.Predicate, held.value, want.Value)
			if !kept && !held.isNode && same {
				kept = true

				continue
			}
			for _, target := range supersededTargets(held, want.Predicate, kept && same) {
				ops = append(ops, chaosdial.OpRemove(nodeID, want.Predicate, target, held.graph))
			}
		}
		if !kept {
			ops = append(ops, chaosdial.OpAdd(nodeID, want.Predicate, chaosdial.LiteralTarget(want.Predicate, want.Value)))
		}
	}

	return ops
}

// additiveOps are the ops asserting additive pairs not already standing (never a
// retract).
func additiveOps(nodeID string, current []heldAttr, pairs []Attr) []chaosdial.Op {
	ops := []chaosdial.Op{}
	seen := IDSet{}
	for _, attr := range pairs {
		k := attr.Predicate + "\x00" + attr.Value
		standing := slices.ContainsFunc(current, func(e heldAttr) bool {
			return e.predicate == attr.Predicate && !e.isNode && instant.SameValue(attr.Predicate, e.value, attr.Value)
		})
		if !standing && !seen.Has(k) {
			seen[k] = struct{}{}
			ops = append(ops, chaosdial.OpAdd(nodeID, attr.Predicate, chaosdial.LiteralTarget(attr.Predicate, attr.Value)))
		}
	}

	return ops
}

// ReconcileAttrs reconciles the note's provenance attribute edges to next:
// assert missing values, retract superseded ones. One admit batch; zero ops is
// zero calls.
func ReconcileAttrs(ctx context.Context, dial chaosdial.Dial, scope, nodeID string, next *Attrs) error {
	held, err := readHeld(ctx, dial, nodeID)
	if err != nil {
		return err
	}
	ops := reconcileOps(nodeID, held, next)
	if len(ops) == 0 {
		return nil
	}
	res, err := dial.Admit(ctx, ops, scope, nil)
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	if !res.Admitted {
		return &NotesSinkError{
			Msg:        "notes-sink: the gate refused the provenance batch for " + nodeID,
			Violations: res.Violations,
		}
	}

	return nil
}

func heldEdges(held []heldAttr) []HeldEdge {
	out := make([]HeldEdge, 0, len(held))
	for _, h := range held {
		out = append(out, HeldEdge{Predicate: h.predicate, Value: h.value, IsNode: h.isNode, Graph: h.graph})
	}

	return out
}

// landAttrs is the attribute half of a land. A minted note already carries them
// (born whole, minted.AttrOps is what the mint batch sent); an existing note's
// reconcile and additive assert are one admit. The converge core is asked the
// same question, beside, never acting.
func landAttrs(
	ctx context.Context,
	dial chaosdial.Dial,
	scope, name string,
	minted CreateNoteResult,
	attrs *Attrs,
	opts SinkOptions,
) error {
	additive := opts.AdditiveAttrs
	witness := opts.Converge
	observation := Observation{Name: name, Scope: scope, One: attrs, Additive: additive}
	if minted.Created {
		observation.Holders = []string{}
		observation.Held = []HeldEdge{}
		observation.LegacyOutcome = "created"
		observation.LegacyOps = FactOps(minted.AttrOps)
		witness.Observe(ctx, observation, os.Getenv)

		return nil
	}
	held, err := readHeld(ctx, dial, minted.NodeID)
	if err != nil {
		return err
	}
	ops := slices.Concat(reconcileOps(minted.NodeID, held, attrs), additiveOps(minted.NodeID, held, additive))
	if len(ops) > 0 {
		res, err := dial.Admit(ctx, ops, scope, nil)
		if err != nil {
			return fmt.Errorf("%w", err)
		}
		if !res.Admitted {
			return &NotesSinkError{
				Msg:        "notes-sink: the gate refused the attribute batch for " + minted.NodeID,
				Violations: res.Violations,
			}
		}
	}
	observation.Holders = []string{minted.NodeID}
	observation.Held = heldEdges(held)
	observation.LegacyOutcome = updated2
	if len(ops) == 0 {
		observation.LegacyOutcome = unchanged2
	}
	observation.LegacyOps = FactOps(ops)
	witness.Observe(ctx, observation, os.Getenv)

	return nil
}

// landContainer is the shared sink core: mint or reuse the note (identity is
// the source path), land blocks as one generation unless the active body is
// elementwise identical, reconcile the provenance attributes, materialise inline
// tags. Both dissolve grains (a one-block document version, a multi-block
// container) ride this one path.
func landContainer(
	ctx context.Context,
	bodies tree.NoteBodies,
	dial chaosdial.Dial,
	scope string,
	tags TagStore,
	sourcePath string,
	blocks []string,
	attrs *Attrs,
	opts SinkOptions,
) (SinkResult, error) {
	minted, err := CreateNote(
		ctx,
		dial,
		scope,
		CreateNoteInput{Title: sourcePath, Attrs: slices.Concat(attrs.Pairs(), opts.AdditiveAttrs)},
		nil,
		nil,
	)
	if miss, ok := errors.AsType[*CreateNoteError](err); ok {
		return SinkResult{}, &NotesSinkError{Msg: fmt.Sprintf(
			"notes-sink: %s: %s",
			miss.Code,
			miss.Detail,
		), Violations: miss.Violations}
	}
	if err != nil {
		return SinkResult{}, err
	}

	generation, err := landBody(ctx, bodies, minted.NodeID, blocks)
	if err != nil {
		return SinkResult{}, err
	}

	err = landAttrs(ctx, dial, scope, sourcePath, minted, attrs, opts)
	if err != nil {
		return SinkResult{}, err
	}

	if tags != nil {
		_, _, err := MaybeReconcileInlineTags(ctx, bodies, dial, scope, tags, minted.NodeID)
		if err != nil {
			slog.Error("notes-sink: inline-tag reconcile failed", "node", minted.NodeID, "err", err)
		}
	}

	return SinkResult{NodeID: minted.NodeID, Created: minted.Created, Generation: generation}, nil
}

func landBody(ctx context.Context, bodies tree.NoteBodies, nodeID string, blocks []string) (string, error) {
	active, err := bodies.ReadBody(ctx, nodeID)
	if err != nil {
		return "", fmt.Errorf("%w", err)
	}
	same := len(active) == len(blocks)
	for i := 0; same && i < len(active); i++ {
		same = active[i].Text == blocks[i]
	}
	if same && len(active) > 0 {
		return GenerationNooped, nil
	}
	sections := make([]tree.SectionInput, 0, len(blocks))
	for _, text := range blocks {
		sections = append(sections, tree.SectionInput{Text: text})
	}
	err = bodies.SaveBody(ctx, nodeID, sections)
	if err != nil {
		return "", fmt.Errorf("%w", err)
	}
	if len(active) == 0 {
		return GenerationMinted, nil
	}

	return GenerationSuperseded, nil
}

// SinkOptions are the per-call sink options (the F7-prelude archive seam).
type SinkOptions struct {
	// Identity overrides the note's graph name (identity).
	Identity *string
	// ExtraAttrs are extra single-valued attributes, reconciled like provenance
	// (isArchived: "true" is the archive-exclusion predicate).
	ExtraAttrs *Attrs
	// AdditiveAttrs are additive attribute edges, asserted if missing and never
	// retracted: the document_id handles that outlive the table (multi-valued).
	AdditiveAttrs []Attr
	// Converge is the witness counting what the converge core says about the
	// land; nil asks no core.
	Converge *Converger
}

// AssertAdditiveAttrs asserts additive attribute edges: missing pairs only,
// never a retract.
func AssertAdditiveAttrs(ctx context.Context, dial chaosdial.Dial, scope, nodeID string, pairs []Attr) error {
	if len(pairs) == 0 {
		return nil
	}
	edges, err := dial.Edges(ctx, nodeID)
	if err != nil {
		return fmt.Errorf("chaosdial.Dial.Edges: %w", err)
	}
	held := make([]heldAttr, 0, len(edges))
	for _, e := range edges {
		held = append(held, heldAttr{predicate: e.Predicate, value: e.Value, isNode: e.IsNode})
	}
	ops := additiveOps(nodeID, held, pairs)
	if len(ops) == 0 {
		return nil
	}
	res, err := dial.Admit(ctx, ops, scope, nil)
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	if !res.Admitted {
		return &NotesSinkError{
			Msg:        "notes-sink: the gate refused the additive attr batch for " + nodeID,
			Violations: res.Violations,
		}
	}

	return nil
}

// SinkNoteVersion lands one dissolved document version as its note: mint or
// reuse the identity, write the body as the next one-block generation (or
// no-op), reconcile the provenance attributes and the inline tags.
func SinkNoteVersion(
	ctx context.Context,
	bodies tree.NoteBodies,
	dial chaosdial.Dial,
	scope string,
	tags TagStore,
	input WriteDocumentInput,
	dissolvedAt *string,
	opts SinkOptions,
) (SinkResult, error) {
	attrs := provenanceAttrs(input, dissolvedAt)
	if opts.ExtraAttrs != nil {
		for _, a := range opts.ExtraAttrs.Pairs() {
			attrs.Set(a.Predicate, a.Value)
		}
	}
	identity := orString(opts.Identity, input.SourcePath)

	return landContainer(ctx, bodies, dial, scope, tags, identity, []string{input.BodyText}, attrs, opts)
}

// DissolveContainerInput is dissolve_note's input: a whole container,
// block-grain (F9).
type DissolveContainerInput struct {
	SourcePath string
	// Blocks is the container's blocks, in display order.
	Blocks     []string
	Title      *string
	SchemaType *string
	SourceKind *string
	Mtime      *string
	Ctime      *string
	FilePath   *string
	// RawHash is the local file's own content hash; it defaults to sha256 of the
	// blocks joined with a blank line (the markdown projection separator).
	RawHash *string
	// Converge is the witness the dissolve asks the converge core through; nil
	// asks no core.
	Converge *Converger
}

// DissolveContainer is F9 Dissolve: it promotes one container (its blocks,
// provenance and tags) into the graph tenant. Per-note, human-chosen: the
// inversion that retires C6's bulk sweep. Conflict semantics are last-write-wins
// as a CoW generation (history keeps the old); identical content no-ops.
func DissolveContainer(
	ctx context.Context,
	bodies tree.NoteBodies,
	dial chaosdial.Dial,
	scope string,
	tags TagStore,
	input DissolveContainerInput,
) (SinkResult, error) {
	attrs := provenanceAttrs(WriteDocumentInput{
		SourcePath: input.SourcePath,
		BodyText:   strings.Join(input.Blocks, "\n\n"),
		RawHash:    input.RawHash,
		Subject:    input.Title,
		SchemaType: input.SchemaType,
		SourceKind: input.SourceKind,
		Mtime:      input.Mtime,
		Ctime:      input.Ctime,
		FilePath:   input.FilePath,
	}, nil)

	return landContainer(
		ctx, bodies, dial, scope, tags, input.SourcePath, input.Blocks, attrs, SinkOptions{Converge: input.Converge},
	)
}
