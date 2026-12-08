package verbs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/tree"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// typed is a handler over arguments read into an A; a call that does not
// decode is a bad_args refusal.
func typed[A any](handle func(ctx context.Context, a A) *mcp.CallToolResult) handler {
	return func(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var arg A
		err := json.Unmarshal(raw, &arg)
		if err != nil {
			return refuse("bad_args", "decoding arguments: "+err.Error())
		}

		return handle(ctx, arg)
	}
}

// hidden is the suppressed notes: none when no notes graph is wired.
func (r *registry) hidden(ctx context.Context) (notes.IDSet, error) {
	if r.deps.Chaos == nil {
		return notes.IDSet{}, nil
	}

	set, err := notes.SuppressedNotes(ctx, r.deps.Chaos.Dial, r.deps.Chaos.Scope)
	if err != nil {
		return set, fmt.Errorf("suppressed notes: %w", err)
	}

	return set, nil
}

// publishNote projects a note and publishes it, or retracts it when it is
// hidden. It never fails the verb that wrote the note.
func (r *registry) publishNote(ctx context.Context, node, authorKind string) {
	pub := r.deps.Consciousness
	if pub == nil || r.deps.Containers == nil {
		return
	}
	hidden, err := r.hidden(ctx)
	if err == nil && hidden.Has(node) {
		pub.Retract(ctx, node)

		return
	}
	var projection bus.NoteProjection
	projected := false
	if err == nil {
		projection, projected, err = projectNote(ctx, r.deps.Containers, node, authorKind)
	}
	if err != nil {
		slog.Warn(
			"calliope-consciousness: could not project note",
			"node",
			node[:min(nodeLogWidth, len(node))],
			"err",
			err.Error(),
		)

		return
	}
	if projected {
		pub.Publish(ctx, projection)
	}
}

// retract tombstones a note's row in the index.
func (r *registry) retract(ctx context.Context, node string) {
	if r.deps.Consciousness != nil {
		r.deps.Consciousness.Retract(ctx, node)
	}
}

func attributeKeys() []string {
	return []string{title2, "source_path", "mtime", "ctime", "schema_type", "isArchived"}
}

// projectNote assembles the projection of node; the bool is false when its
// container holds no prose.
func projectNote(
	ctx context.Context,
	facet *tree.Facet,
	node, authorKind string,
) (bus.NoteProjection, bool, error) {
	read, err := tree.ReadContainer(ctx, facet, node, tree.ReadOpts{})
	if err != nil {
		return bus.NoteProjection{}, false, fmt.Errorf("tree.ReadContainer: %w", err)
	}
	var texts []string
	for _, b := range read.Blocks {
		if !b.Dangling && b.Text != nil {
			texts = append(texts, *b.Text)
		}
	}
	body := joinBlocks(texts)
	if trimmed(body) == "" {
		return bus.NoteProjection{}, false, nil
	}
	edges, err := facet.Dial.Edges(ctx, node)
	if err != nil {
		return bus.NoteProjection{}, false, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
	}
	history, err := tree.ContainerHistory(ctx, facet, node)
	if err != nil {
		return bus.NoteProjection{}, false, fmt.Errorf("tree.ContainerHistory: %w", err)
	}

	base := bus.NoteProjection{Node: node, Body: body, Lifecycle: "active", AuthorKind: authorKind}

	return projectionFrom(base, edges, history), true, nil
}

func projectionFrom(
	noteProjection bus.NoteProjection,
	edges []chaosdial.NodeEdge,
	history []chaosdial.HistoryEntry,
) bus.NoteProjection {
	attrs, tags, name := noteFacts(edges)
	if attrs["isArchived"] == true2 {
		noteProjection.Lifecycle = "archived"
	}
	noteProjection.Title = attrs[title2]
	if noteProjection.Title == "" {
		noteProjection.Title = name
	}
	noteProjection.SourcePath = attrs["source_path"]
	noteProjection.SchemaType = attrs["schema_type"]
	for t := range tags {
		noteProjection.Tags = append(noteProjection.Tags, t)
	}
	sort.Strings(noteProjection.Tags)
	if len(history) > 0 {
		n := len(history)
		noteProjection.Revision = &n
	}
	noteProjection.CreatedAt, noteProjection.UpdatedAt = noteTimes(attrs, history)

	return noteProjection
}

func noteFacts(edges []chaosdial.NodeEdge) (map[string]string, map[string]struct{}, string) {
	attrs := map[string]string{}
	tags := map[string]struct{}{}
	name := ""
	for _, nodeEdge := range edges {
		if nodeEdge.IsNode {
			continue
		}
		switch {
		case nodeEdge.Predicate == "hasTag":
			tags[nodeEdge.Value] = struct{}{}
		case nodeEdge.Predicate == "hasName":
			name = nodeEdge.Value
		case slices.Contains(attributeKeys(), nodeEdge.Predicate):
			attrs[nodeEdge.Predicate] = nodeEdge.Value
		}
	}

	return attrs, tags, name
}

func noteTimes(attrs map[string]string, history []chaosdial.HistoryEntry) (string, string) {
	created := attrs["ctime"]
	if created == "" && len(history) > 0 && history[0].At != nil {
		created = *history[0].At
	}
	updated := attrs["mtime"]
	if updated == "" && len(history) > 0 && history[len(history)-1].At != nil {
		updated = *history[len(history)-1].At
	}

	return created, updated
}

func joinBlocks(texts []string) string {
	return strings.Join(texts, "\n\n")
}

func trimmed(text string) string {
	start, end := 0, len(text)
	for start < end && isSpace(text[start]) {
		start++
	}
	for end > start && isSpace(text[end-1]) {
		end--
	}

	return text[start:end]
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\n' || b == '\t' || b == '\r' || b == '\f' || b == '\v'
}

// afterContainerWrite reconciles a container's inline tags; the outcome rides the
// write's answer.
func (r *registry) afterContainerWrite(ctx context.Context, container string) map[string]any {
	if r.deps.Chaos == nil || r.deps.Tags == nil || r.deps.Containers == nil {
		return nil
	}
	delta, ran, err := notes.MaybeReconcileInlineTags(
		ctx,
		tree.NewBodies(r.deps.Containers, ""),
		r.deps.Chaos.Dial,
		r.deps.Chaos.Scope,
		r.deps.Tags,
		container,
	)
	if err != nil {
		slog.Error("calliope-mcp: inline-tag reconcile failed", container2, container, "err", err.Error())

		return map[string]any{"tags_error": "Error: " + err.Error()}
	}
	if !ran {
		return nil
	}

	return map[string]any{"tags": delta}
}

const nodeLogWidth = 16
