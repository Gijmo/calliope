package notes

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/instant"
)

// Frontmatter is the literal that carries the source YAML.
const Frontmatter = "frontmatter"

// ReservedPredicates are the predicates another writer owns: identity and
// structure (create_note, the tree), the tag path, the dissolve sink's
// provenance attributes and the migration plumbing.
func ReservedPredicates() map[string]struct{} {
	return map[string]struct{}{
		hasname: {}, hastype: {}, parent2: {}, "kind": {}, HasTag: {}, Frontmatter: {},
		treeMember: {}, "tree_position": {}, "tree_content": {}, "anchorsRole": {},
		sourcePath: {}, rawHash: {}, sourceKind: {}, mtime: {}, ctime: {},
		title: {}, schemaType: {}, "file_path": {}, "dissolved_at": {}, documentID: {},
		"sections_migrated": {}, "migration_provenance": {}, "migrated_from_section": {},
		"migrated_container_id": {}, "comments_on": {}, IsArchived: {}, ownedby: {}, SuppressedPredicate: {},
	}
}

// PropertyValue is one value: a literal string or a node token (a resolved
// wikilink). Exactly one field is set.
type PropertyValue struct {
	Literal *string `json:"literal,omitempty"`
	Node    *string `json:"node,omitempty"`
}

// Property is a predicate with the values it should hold.
type Property struct {
	Predicate string          `json:"predicate"`
	Values    []PropertyValue `json:"values"`
}

// SetPropertiesInput is set_properties's call.
type SetPropertiesInput struct {
	ContainerID string
	Properties  []Property
	Tags        []string
	// Frontmatter is the source YAML to hold; nil leaves it.
	Frontmatter *string
	Retract     bool
}

// SetPropertiesResult is set_properties's success.
type SetPropertiesResult struct {
	NodeID string `json:"node_id"`
	// Added is the edges asserted, as predicate=value (node values are tokens).
	Added []string `json:"added"`
	// Removed is the edges retracted, same spelling.
	Removed     []string `json:"removed"`
	TagsAdded   []string `json:"tags_added"`
	TagsRemoved []string `json:"tags_removed"`
	// TagsSkipped is the tags not landed: the F11 junk rule, or a node whose
	// hasType is not Note (tags are a Note-type side effect).
	TagsSkipped []string `json:"tags_skipped"`
	// Tx is the graph transaction the edge batch landed as, when one did.
	Tx *int64 `json:"tx,omitempty"`
}

// SetPropertiesError is set_properties's structured miss.
type SetPropertiesError struct {
	// Code is not_a_note, bad_args or admit_refused.
	Code       string `json:"code"`
	Detail     string `json:"detail"`
	Violations []any  `json:"violations,omitempty"`
}

func (e *SetPropertiesError) Error() string { return e.Code + ": " + e.Detail }

// edgeKey is one edge's identity for set arithmetic: domain-tagged so a literal
// that looks like a token never equals a node edge.
func edgeKey(predicate string, isNode bool, value string) string {
	if !isNode && instant.IsTimePredicate(predicate) {
		if micros, ok := instant.ParseMicros(value); ok {
			return "i\x00" + strconv.FormatInt(micros, 10)
		}
	}
	if isNode {
		return "n\x00" + value
	}

	return "l\x00" + value
}

func heldTargets(predicate string, e chaosdial.NodeEdge) []chaosdial.Target {
	if e.IsNode {
		return []chaosdial.Target{chaosdial.Node(e.Value)}
	}

	return chaosdial.RetractTargets(predicate, e.Value)
}

func spell(predicate, value string) string { return predicate + "=" + value }

func valueOf(v PropertyValue) string {
	if v.Node != nil {
		return *v.Node
	}

	return *v.Literal
}

func validateProperties(input SetPropertiesInput) *SetPropertiesError {
	for _, property := range input.Properties {
		name := strings.TrimSpace(property.Predicate)
		if name == "" || name != property.Predicate {
			return &SetPropertiesError{Code: badArgs, Detail: fmt.Sprintf(
				"predicate %s must be non-empty and untrimmed",
				chaosdial.JSONText(property.Predicate),
			)}
		}
		if _, reserved := ReservedPredicates()[name]; reserved {
			return &SetPropertiesError{Code: badArgs, Detail: name + " is reserved — another writer owns it"}
		}
		for _, propertyValue := range property.Values {
			switch {
			case propertyValue.Node != nil:
				if !chaosdial.IsNodeToken(*propertyValue.Node) {
					return &SetPropertiesError{Code: badArgs, Detail: fmt.Sprintf(
						"%s: %s is not a 64-hex node token",
						name,
						*propertyValue.Node,
					)}
				}
			case propertyValue.Literal == nil || *propertyValue.Literal == "":
				return &SetPropertiesError{Code: badArgs, Detail: name + ": empty literal"}
			}
		}
	}

	return nil
}

// desire is a predicate with every value wanted under it, in first-seen order.
type desire struct {
	predicate string
	values    []PropertyValue
}

func desiredOf(input SetPropertiesInput) []desire {
	var out []desire
	add := func(predicate string, values ...PropertyValue) {
		for i := range out {
			if out[i].predicate == predicate {
				out[i].values = append(out[i].values, values...)

				return
			}
		}
		out = append(out, desire{predicate: predicate, values: values})
	}
	for _, p := range input.Properties {
		add(p.Predicate, p.Values...)
	}
	if input.Frontmatter != nil {
		out = append(out, desire{predicate: Frontmatter, values: []PropertyValue{{Literal: input.Frontmatter}}})
	}

	return out
}

// keyed is an insertion-ordered map: a repeated key keeps its first position
// and takes the last value.
type keyed[V any] struct {
	keys []string
	vals map[string]V
}

func newKeyed[V any]() *keyed[V] { return &keyed[V]{vals: map[string]V{}} }

func (m *keyed[V]) put(k string, v V) {
	if _, ok := m.vals[k]; !ok {
		m.keys = append(m.keys, k)
	}
	m.vals[k] = v
}

func edgeOps(
	nodeID string,
	current []chaosdial.NodeEdge,
	desired []desire,
	retract bool,
) ([]chaosdial.Op, []string, []string) {
	ops, added, removed := []chaosdial.Op{}, []string{}, []string{}
	for _, desire := range desired {
		have := newKeyed[chaosdial.NodeEdge]()
		for _, e := range current {
			if e.Predicate == desire.predicate {
				have.put(edgeKey(desire.predicate, e.IsNode, e.Value), e)
			}
		}
		want := newKeyed[PropertyValue]()
		for _, v := range desire.values {
			want.put(edgeKey(desire.predicate, v.Node != nil, valueOf(v)), v)
		}
		if retract {
			o, r := retractEdgeOps(nodeID, desire.predicate, have, want)
			ops = append(ops, o...)
			removed = append(removed, r...)

			continue
		}
		o, a, r := replaceEdgeOps(nodeID, desire.predicate, have, want)
		ops = append(ops, o...)
		added = append(added, a...)
		removed = append(removed, r...)
	}

	return ops, added, removed
}

func retractEdgeOps(
	nodeID, predicate string,
	have *keyed[chaosdial.NodeEdge],
	want *keyed[PropertyValue],
) ([]chaosdial.Op, []string) {
	ops, removed := []chaosdial.Op{}, []string{}
	for _, key := range want.keys {
		held, ok := have.vals[key]
		if !ok {
			continue
		}
		for _, target := range heldTargets(predicate, held) {
			ops = append(ops, chaosdial.OpRemove(nodeID, predicate, target, ""))
		}
		removed = append(removed, spell(predicate, valueOf(want.vals[key])))
	}

	return ops, removed
}

func replaceEdgeOps(
	nodeID, predicate string,
	have *keyed[chaosdial.NodeEdge],
	want *keyed[PropertyValue],
) ([]chaosdial.Op, []string, []string) {
	ops, added, removed := []chaosdial.Op{}, []string{}, []string{}
	for _, k := range have.keys {
		if _, wanted := want.vals[k]; wanted {
			continue
		}
		e := have.vals[k]
		for _, target := range heldTargets(predicate, e) {
			ops = append(ops, chaosdial.OpRemove(nodeID, predicate, target, ""))
		}
		removed = append(removed, spell(predicate, e.Value))
	}
	for _, k := range want.keys {
		if _, held := have.vals[k]; held {
			continue
		}
		propertyValue := want.vals[k]
		var target chaosdial.Target
		if propertyValue.Node != nil {
			target = chaosdial.Node(*propertyValue.Node)
		} else {
			target = chaosdial.LiteralTarget(predicate, *propertyValue.Literal)
		}
		ops = append(ops, chaosdial.OpAdd(nodeID, predicate, target))
		added = append(added, spell(predicate, valueOf(propertyValue)))
	}

	return ops, added, removed
}

// retractTags removes the explicit-sourced tags (the revert form). Inline rows
// are the body's, and never this verb's to take.
func retractTags(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	store TagStore,
	nodeID string,
	tags []string,
) ([]string, error) {
	standing, err := store.ByNode(ctx, nodeID)
	if err != nil {
		return nil, fmt.Errorf("notes.TagStore.ByNode: %w", err)
	}
	gone := explicitTagsAmong(standing, tags)
	if len(gone) == 0 {
		return []string{}, nil
	}
	ops := make([]chaosdial.Op, 0, len(gone))
	for _, t := range gone {
		ops = append(ops, chaosdial.OpRemove(nodeID, HasTag, chaosdial.Literal(t), ""))
	}
	res, err := dial.Admit(ctx, ops, scope, nil)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	if !res.Admitted {
		return nil, &chaosdial.Error{
			Code:       chaosdial.CodeAdmitRefused,
			Msg:        "set_properties: the gate refused the tag retraction for " + nodeID,
			Violations: res.Violations,
		}
	}
	for _, t := range gone {
		err := store.Remove(ctx, nodeID, t)
		if err != nil {
			return nil, fmt.Errorf("notes.TagStore.Remove: %w", err)
		}
	}

	return gone, nil
}

func explicitTagsAmong(standing []TagRow, tags []string) []string {
	explicit := map[string]struct{}{}
	for _, r := range standing {
		if r.Source == SourceExplicit {
			explicit[r.Tag] = struct{}{}
		}
	}
	gone := []string{}
	for _, t := range tags {
		if _, ok := explicit[t]; ok && !slices.Contains(gone, t) {
			gone = append(gone, t)
		}
	}
	slices.Sort(gone)

	return gone
}

// SetProperties is the set_properties verb body. A structured miss is a
// *SetPropertiesError; a wire fault is any other error.
func SetProperties(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	tags TagStore,
	input SetPropertiesInput,
) (SetPropertiesResult, error) {
	invalid := validateProperties(input)
	if invalid != nil {
		return SetPropertiesResult{}, invalid
	}
	nodeID := input.ContainerID
	current, isNoteType, err := loadPropertyTarget(ctx, dial, input)
	if err != nil {
		return SetPropertiesResult{}, err
	}

	ops, added, removed := edgeOps(nodeID, current, desiredOf(input), input.Retract)
	txn, err := admitProperties(ctx, dial, scope, nodeID, ops)
	if err != nil {
		return SetPropertiesResult{}, err
	}

	normalized, skipped := normalizeTagInput(input.Tags, isNoteType)
	tagsAdded, tagsRemoved := []string{}, []string{}
	if isNoteType && tags != nil && len(normalized) > 0 {
		tagsAdded, tagsRemoved, err = settleTags(ctx, dial, scope, tags, nodeID, normalized, input.Retract)
		if err != nil {
			return SetPropertiesResult{}, err
		}
	}

	return SetPropertiesResult{
		NodeID:      nodeID,
		Added:       added,
		Removed:     removed,
		TagsAdded:   tagsAdded,
		TagsRemoved: tagsRemoved,
		TagsSkipped: skipped,
		Tx:          txn,
	}, nil
}

func loadPropertyTarget(
	ctx context.Context,
	dial chaosdial.Dial,
	input SetPropertiesInput,
) ([]chaosdial.NodeEdge, bool, error) {
	nodeID := input.ContainerID
	current, err := dial.Edges(ctx, nodeID)
	if err != nil {
		return nil, false, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
	}
	err = requireNoteNode(ctx, dial, nodeID)
	if err != nil {
		return nil, false, err
	}
	isNoteType := slices.ContainsFunc(current, func(e chaosdial.NodeEdge) bool {
		return e.Predicate == hastype && e.Value == NoteKind
	})
	if !input.Retract {
		err = requireKnownTargets(ctx, dial, input)
		if err != nil {
			return nil, false, err
		}
	}

	return current, isNoteType, nil
}

func admitProperties(
	ctx context.Context,
	dial chaosdial.Dial,
	scope, nodeID string,
	ops []chaosdial.Op,
) (*int64, error) {
	var txn *int64
	if len(ops) == 0 {
		return txn, nil
	}
	res, err := dial.Admit(ctx, ops, scope, nil)
	if err != nil {
		return txn, fmt.Errorf("%w", err)
	}
	if !res.Admitted {
		return txn, &SetPropertiesError{
			Code:       admitRefused,
			Detail:     "the gate refused the property batch for " + nodeID,
			Violations: res.Violations,
		}
	}

	return res.Tx, nil
}

func normalizeTagInput(raw []string, isNoteType bool) ([]string, []string) {
	normalized := []string{}
	for _, t := range raw {
		if strings.TrimSpace(t) != "" {
			normalized = append(normalized, NormalizeTag(t))
		}
	}
	skipped := []string{}
	for _, t := range normalized {
		if IsJunkTag(t) || !isNoteType {
			skipped = append(skipped, t)
		}
	}
	slices.Sort(skipped)

	return normalized, slices.Compact(skipped)
}

func requireNoteNode(ctx context.Context, dial chaosdial.Dial, nodeID string) error {
	refs, err := dial.ResolveNodeRefs(ctx, []string{nodeID})
	if err != nil {
		return fmt.Errorf("chaosdial.Dial.ResolveNodeRefs: %w", err)
	}
	row, found := refs[nodeID]
	for _, r := range refs {
		if r.Ref == nodeID {
			row, found = r, true

			break
		}
	}
	if !found || row.Kind != NoteKind {
		return &SetPropertiesError{Code: notANote, Detail: fmt.Sprintf(
			"%s is not a node of kind %s",
			nodeID,
			NoteKind,
		)}
	}

	return nil
}

func requireKnownTargets(ctx context.Context, dial chaosdial.Dial, input SetPropertiesInput) error {
	targets := []string{}
	for _, p := range input.Properties {
		for _, v := range p.Values {
			if v.Node != nil && !slices.Contains(targets, *v.Node) {
				targets = append(targets, *v.Node)
			}
		}
	}
	if len(targets) == 0 {
		return nil
	}
	known, err := dial.ResolveNodes(ctx, targets)
	if err != nil {
		return fmt.Errorf("chaosdial.Dial.ResolveNodes: %w", err)
	}
	for _, t := range targets {
		if _, ok := known[t]; !ok {
			return &SetPropertiesError{Code: badArgs, Detail: t + " is not on the node dictionary"}
		}
	}

	return nil
}

func settleTags(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	tags TagStore,
	nodeID string,
	normalized []string,
	retract bool,
) ([]string, []string, error) {
	if retract {
		removed, err := retractTags(ctx, dial, scope, tags, nodeID, normalized)

		return []string{}, removed, err
	}
	r, err := ReconcileNoteTags(ctx, dial, scope, tags, nodeID, TagNext{Explicit: normalized})
	if err != nil {
		return nil, nil, err
	}

	return r.Added, []string{}, nil
}

// FrontmatterOf is the frontmatter literal on a note's edges, or false.
func FrontmatterOf(edges []chaosdial.NodeEdge) (string, bool) {
	for _, e := range edges {
		if e.Predicate == Frontmatter && !e.IsNode {
			return e.Value, true
		}
	}

	return "", false
}

// WithFrontmatter re-attaches the source YAML to an exported body: ---\n{yaml}\n---
// as the leading block, unless the body already opens with a fence (a note whose
// import kept its frontmatter in the prose).
func WithFrontmatter(markdown string, yaml *string) string {
	if yaml == nil || strings.HasPrefix(markdown, "---\n") || markdown == "---" {
		return markdown
	}
	fence := "---\n" + *yaml + "\n---"
	if markdown == "" {
		return fence
	}

	return fence + "\n\n" + markdown
}
