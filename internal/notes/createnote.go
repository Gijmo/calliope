package notes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
)

// The predicates and kind a note carries.
const (
	// NoteKind is the kind and type label a minted note carries.
	NoteKind = "Note"
	// HasTag is the graph predicate a note's tags ride.
	HasTag = "hasTag"
	// IsArchived is the predicate marking a note archived.
	IsArchived = "isArchived"
	// BornBlockPosition is where a new note's one block sits.
	BornBlockPosition = "a0"

	bornBlockLabel = "b:a0"
)

// Attr is one literal attribute edge: a predicate and its value.
type Attr struct {
	Predicate string
	Value     string
}

// Minter is the prose store's write half.
type Minter interface {
	// Mint stores text and answers its blob id.
	Mint(ctx context.Context, text string) (string, error)
}

// CreateNoteInput is create_note's call.
type CreateNoteInput struct {
	Title string
	// Parent is the parent node token; nil parents under the notes root.
	Parent *string
	// Tags are the explicit tags; nil asserts none.
	Tags []string
	// Type is the note's hasType; nil is Note.
	Type *string
	// Attrs are the attribute literals the new note is born with: they ride the
	// mint batch, so a refusal leaves no note without them. Applied on a mint
	// only.
	Attrs []Attr
}

// CreateNoteResult is create_note's success: the note's identity and whether
// this call minted it.
type CreateNoteResult struct {
	NodeID  string `json:"node_id"`
	Created bool   `json:"created"`
	// AttrOps is the attribute ops put on the mint batch (empty on reuse), so
	// the converge witness compares what was sent. Internal: the verb answers
	// node_id and created alone.
	AttrOps []chaosdial.Op `json:"-"`
}

// CreateNoteError is create_note's structured miss.
type CreateNoteError struct {
	// Code is bad_args, admit_refused or suppressed_exists.
	Code       string `json:"code"`
	Detail     string `json:"detail"`
	Violations []any  `json:"violations,omitempty"`
	// NodeID is, on suppressed_exists, the hidden note holding the title: the id
	// restore_note takes.
	NodeID string `json:"node_id,omitempty"`
}

func (e *CreateNoteError) Error() string { return e.Code + ": " + e.Detail }

func admitRefusal(err error) (*chaosdial.Error, bool) {
	var ce *chaosdial.Error
	if errors.As(err, &ce) && ce.Code == chaosdial.CodeAdmitRefused {
		return ce, true
	}

	return nil, false
}

func edgeBatch(token, title, hasType, parent string) []chaosdial.Op {
	return []chaosdial.Op{
		chaosdial.OpAdd(token, hasname, chaosdial.Literal(title)),
		chaosdial.OpAdd(token, hastype, chaosdial.Literal(hasType)),
		chaosdial.OpAdd(token, parent2, chaosdial.Node(parent)),
	}
}

func resolveParent(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	parent *string,
) (string, *CreateNoteError, error) {
	if parent == nil {
		root, err := chaosdial.EnsureNotesRoot(ctx, dial, scope, nil)
		if ce, ok := admitRefusal(err); ok {
			return "", &CreateNoteError{Code: admitRefused, Detail: ce.Msg, Violations: ce.Violations}, nil
		}

		if err != nil {
			return root, nil, fmt.Errorf("chaosdial.EnsureNotesRoot: %w", err)
		}

		return root, nil, nil
	}
	if !chaosdial.IsNodeToken(*parent) {
		return "", &CreateNoteError{Code: badArgs, Detail: "parent must be a 64-hex node token"}, nil
	}
	known, err := dial.ResolveNodes(ctx, []string{*parent})
	if err != nil {
		return "", nil, fmt.Errorf("chaosdial.Dial.ResolveNodes: %w", err)
	}
	if _, ok := known[*parent]; !ok {
		return "", &CreateNoteError{Code: badArgs, Detail: fmt.Sprintf(
			"parent %s is not on the node dictionary",
			*parent,
		)}, nil
	}

	return *parent, nil, nil
}

// CreateNote is create_note(title, parent?, tags?, type?): the mint. A title
// already held answers the standing note (healing a nameless one); a title held
// only by suppressed notes is refused. blobs, when given, gives the new note its
// one empty born block.
func CreateNote(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	input CreateNoteInput,
	tags TagStore,
	blobs Minter,
) (CreateNoteResult, error) {
	title := strings.TrimSpace(input.Title)
	hasType := noteTypeOf(input)
	invalid := checkCreateInput(title, input.Tags)
	if invalid != nil {
		return CreateNoteResult{}, invalid
	}

	standing, err := dial.FindByName(ctx, NoteKind, title)
	if err != nil {
		return CreateNoteResult{}, fmt.Errorf("chaosdial.Dial.FindByName: %w", err)
	}
	if len(standing) > 0 {
		return reuseNote(ctx, dial, scope, title, hasType, input, standing, tags)
	}

	parent, miss, err := resolveParent(ctx, dial, scope, input.Parent)
	if err != nil {
		return CreateNoteResult{}, err
	}
	if miss != nil {
		return CreateNoteResult{}, miss
	}

	attrOps := attrOpsOf(title, input.Attrs)
	token, err := mintNoteNode(ctx, dial, scope, blobs, title, edgeBatch(title, title, hasType, parent), attrOps)
	if err != nil {
		return CreateNoteResult{}, err
	}

	if tags != nil && input.Tags != nil {
		_, err := ReconcileNoteTags(ctx, dial, scope, tags, token, TagNext{Explicit: input.Tags})
		if err != nil {
			return CreateNoteResult{}, err
		}
	}

	return CreateNoteResult{NodeID: token, Created: true, AttrOps: attrOps}, nil
}

func noteTypeOf(input CreateNoteInput) string {
	if input.Type != nil {
		return *input.Type
	}

	return NoteKind
}

func attrOpsOf(title string, attrs []Attr) []chaosdial.Op {
	attrOps := make([]chaosdial.Op, 0, len(attrs))
	for _, a := range attrs {
		attrOps = append(attrOps, chaosdial.OpAdd(title, a.Predicate, chaosdial.LiteralTarget(a.Predicate, a.Value)))
	}

	return attrOps
}

func checkCreateInput(title string, tags []string) *CreateNoteError {
	if title == "" {
		return &CreateNoteError{Code: badArgs, Detail: "title must be non-empty"}
	}
	if slices.ContainsFunc(tags, func(t string) bool { return strings.TrimSpace(t) == "" }) {
		return &CreateNoteError{Code: badArgs, Detail: "tags must be non-empty strings"}
	}
	for _, t := range tags {
		if IsJunkTag(NormalizeTag(t)) {
			return &CreateNoteError{
				Code:   badArgs,
				Detail: fmt.Sprintf("tag %s is hex-color-shaped (rejected by the F11 hygiene rule)", t),
			}
		}
	}

	return nil
}

func mintNoteNode(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	blobs Minter,
	title string,
	edges, attrOps []chaosdial.Op,
) (string, error) {
	var block []chaosdial.Op
	wantMinted := 1
	if blobs != nil {
		blobID, mintErr := blobs.Mint(ctx, "")
		if mintErr != nil {
			return "", fmt.Errorf("notes.Minter.Mint: %w", mintErr)
		}
		block = tree.BirthOps(title, bornBlockLabel, BornBlockPosition, tree.ContentFact(blobID))
		wantMinted = 2
	}
	ops := slices.Concat(
		[]chaosdial.Op{chaosdial.OpCreate(NoteKind, title)},
		edges,
		attrOps,
		block,
	)
	mint, err := dial.Admit(ctx, ops, scope, nil)
	if err != nil {
		return "", fmt.Errorf("%w", err)
	}
	if !mint.Admitted || len(mint.Minted) != wantMinted {
		return "", &CreateNoteError{
			Code:       admitRefused,
			Detail:     "the gate refused the mint",
			Violations: mint.Violations,
		}
	}

	return mint.Minted[0], nil
}

func reuseNote(
	ctx context.Context,
	dial chaosdial.Dial,
	scope, title, hasType string,
	input CreateNoteInput,
	standing []string,
	tags TagStore,
) (CreateNoteResult, error) {
	hidden, err := SuppressedNotes(ctx, dial, scope)
	if err != nil {
		return CreateNoteResult{}, err
	}
	sorted := slices.Sorted(slices.Values(standing))
	idx := slices.IndexFunc(sorted, func(t string) bool { return !hidden.Has(t) })
	if idx < 0 {
		return CreateNoteResult{}, &CreateNoteError{
			Code: "suppressed_exists",
			Detail: fmt.Sprintf("a suppressed note already holds the title (%s); "+
				"restore_note brings it back — create_note will not mint a twin", sorted[0]),
			NodeID: sorted[0],
		}
	}
	node := sorted[idx]
	existing, err := dial.Edges(ctx, node)
	if err != nil {
		return CreateNoteResult{}, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
	}
	if !slices.ContainsFunc(existing, func(e chaosdial.NodeEdge) bool { return e.Predicate == hasname }) {
		err = healNote(ctx, dial, scope, node, title, hasType, input.Parent)
		if err != nil {
			return CreateNoteResult{}, err
		}
	}
	if tags != nil && input.Tags != nil {
		_, err := ReconcileNoteTags(ctx, dial, scope, tags, node, TagNext{Explicit: input.Tags})
		if err != nil {
			return CreateNoteResult{}, err
		}
	}

	return CreateNoteResult{NodeID: node, Created: false, AttrOps: []chaosdial.Op{}}, nil
}

func healNote(
	ctx context.Context,
	dial chaosdial.Dial,
	scope, node, title, hasType string,
	parentArg *string,
) error {
	parent, miss, err := resolveParent(ctx, dial, scope, parentArg)
	if err != nil {
		return err
	}
	if miss != nil {
		return miss
	}
	healed, err := dial.Admit(ctx, edgeBatch(node, title, hasType, parent), scope, nil)
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	if !healed.Admitted {
		return &CreateNoteError{
			Code:       admitRefused,
			Detail:     "the gate refused the healing edge batch for " + node,
			Violations: healed.Violations,
		}
	}

	return nil
}

// TagReconcile is what a reconcile added and removed.
type TagReconcile struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
}

// ReconcileNoteTags reconciles a note's hasTag edges and mirror rows against the
// given sets. The graph writes first (it is the truth); the mirror follows.
// Explicit rows survive every inline reconcile.
func ReconcileNoteTags(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	store TagStore,
	nodeID string,
	next TagNext,
) (TagReconcile, error) {
	standing, err := store.ByNode(ctx, nodeID)
	if err != nil {
		return TagReconcile{}, fmt.Errorf("notes.TagStore.ByNode: %w", err)
	}
	delta := ComputeTagDelta(standing, next)
	if len(delta.ToAdd) == 0 && len(delta.ToRemove) == 0 {
		return TagReconcile{Added: []string{}, Removed: []string{}}, nil
	}
	ops := make([]chaosdial.Op, 0, len(delta.ToAdd)+len(delta.ToRemove))
	for _, r := range delta.ToAdd {
		ops = append(ops, chaosdial.OpAdd(nodeID, HasTag, chaosdial.Literal(r.Tag)))
	}
	for _, tag := range delta.ToRemove {
		ops = append(ops, chaosdial.OpRemove(nodeID, HasTag, chaosdial.Literal(tag), ""))
	}
	res, err := dial.Admit(ctx, ops, scope, nil)
	if err != nil {
		return TagReconcile{}, fmt.Errorf("%w", err)
	}
	if !res.Admitted {
		return TagReconcile{}, &chaosdial.Error{
			Code:       chaosdial.CodeAdmitRefused,
			Msg:        "reconcileNoteTags: the gate refused the tag batch for " + nodeID,
			Violations: res.Violations,
		}
	}
	added, err := mirrorTagDelta(ctx, store, nodeID, delta)
	if err != nil {
		return TagReconcile{}, err
	}

	return TagReconcile{Added: added, Removed: delta.ToRemove}, nil
}

func mirrorTagDelta(ctx context.Context, store TagStore, nodeID string, delta TagDelta) ([]string, error) {
	added := make([]string, 0, len(delta.ToAdd))
	for _, r := range delta.ToAdd {
		err := store.Upsert(ctx, nodeID, r.Tag, r.Source)
		if err != nil {
			return nil, fmt.Errorf("notes.TagStore.Upsert: %w", err)
		}
		added = append(added, r.Tag)
	}
	for _, tag := range delta.ToRemove {
		err := store.Remove(ctx, nodeID, tag)
		if err != nil {
			return nil, fmt.Errorf("notes.TagStore.Remove: %w", err)
		}
	}

	return added, nil
}

// MaybeReconcileInlineTags is the body-write hook: for a live Note-kind node
// (kind-gated by its hasType edge, so work-node prose never enters the tag
// path) it extracts the body's inline tags and reconciles. It reads the current
// body so every write shape feeds one path. The answer is nil when the node is
// not a live note and the tag path never ran: the bool is false then.
func MaybeReconcileInlineTags(
	ctx context.Context,
	bodies tree.NoteBodies,
	dial chaosdial.Dial,
	scope string,
	store TagStore,
	nodeID string,
) (TagReconcile, bool, error) {
	edges, err := dial.Edges(ctx, nodeID)
	if err != nil {
		return TagReconcile{}, false, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
	}
	if !slices.ContainsFunc(edges, func(e chaosdial.NodeEdge) bool {
		return e.Predicate == hastype &&
			e.Value == NoteKind
	}) {
		return TagReconcile{}, false, nil
	}
	if ArchivedEdges(edges) {
		return TagReconcile{}, false, nil
	}
	sections, err := bodies.ReadBody(ctx, nodeID)
	if err != nil {
		return TagReconcile{}, false, fmt.Errorf("%w", err)
	}
	texts := make([]string, 0, len(sections))
	for _, s := range sections {
		texts = append(texts, s.Text)
	}
	tagReconcile, err := ReconcileNoteTags(
		ctx,
		dial,
		scope,
		store,
		nodeID,
		TagNext{Inline: ExtractInlineTags(strings.Join(texts, "\n"))},
	)
	if err != nil {
		return TagReconcile{}, false, err
	}

	return tagReconcile, true, nil
}

// ArchivedEdges is true when the node's edges carry isArchived = "true" as a
// literal.
func ArchivedEdges(edges []chaosdial.NodeEdge) bool {
	return slices.ContainsFunc(edges, func(e chaosdial.NodeEdge) bool {
		return e.Predicate == IsArchived && !e.IsNode && e.Value == "true"
	})
}

// TaggedNotes is list_by_tag's answer.
type TaggedNotes struct {
	Tag     string   `json:"tag"`
	NodeIDs []string `json:"node_ids"`
}

// ListByTag is list_by_tag(tag): the graph's indexed point lookup, minus the
// suppressed notes unless includeSuppressed (a tag rename must still reach a
// hidden note, so its tags are right when it is restored).
func ListByTag(
	ctx context.Context,
	dial chaosdial.Dial,
	scope, tag string,
	includeSuppressed bool,
) (TaggedNotes, error) {
	norm := NormalizeTag(tag)
	ids, err := dial.FindByValue(ctx, scope, HasTag, norm)
	if err != nil {
		return TaggedNotes{}, fmt.Errorf("chaosdial.Dial.FindByValue: %w", err)
	}
	hidden := IDSet{}
	if !includeSuppressed {
		hidden, err = SuppressedNotes(ctx, dial, scope)
		if err != nil {
			return TaggedNotes{}, err
		}
	}

	return TaggedNotes{Tag: norm, NodeIDs: Visible(ids, hidden, func(id string) string { return id })}, nil
}

// TagList is list_tags's answer.
type TagList struct {
	Tags []TagCount `json:"tags"`
}

// ListTags is list_tags(): the distinct set with counts, not counting the
// hidden (suppressed) notes.
func ListTags(ctx context.Context, store TagStore, hidden IDSet) (TagList, error) {
	tags, err := store.Distinct(ctx, hidden)

	if err != nil {
		return TagList{Tags: tags}, fmt.Errorf("notes.TagStore.Distinct: %w", err)
	}

	return TagList{Tags: tags}, nil
}
