package verbs

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"sort"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/tree"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// typed is a handler over arguments read into an A; a call that does not
// decode is a bad_args refusal.
func typed[A any](h func(ctx context.Context, a A) *mcp.CallToolResult) handler {
	return func(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var a A
		if err := json.Unmarshal(raw, &a); err != nil {
			return refuse("bad_args", "decoding arguments: "+err.Error())
		}
		return h(ctx, a)
	}
}

// hidden is the suppressed notes: none when no notes graph is wired.
func (r *registry) hidden(ctx context.Context) (notes.IDSet, error) {
	if r.deps.Chaos == nil {
		return notes.IDSet{}, nil
	}
	return notes.SuppressedNotes(ctx, r.deps.Chaos.Dial, r.deps.Chaos.Scope)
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
	var projection *bus.NoteProjection
	if err == nil {
		projection, err = projectNote(ctx, r.deps.Containers, node, authorKind)
	}
	if err != nil {
		slog.Warn("calliope-consciousness: could not project note", "node", node[:min(16, len(node))], "err", err.Error())
		return
	}
	if projection != nil {
		pub.Publish(ctx, *projection)
	}
}

// retract tombstones a note's row in the index.
func (r *registry) retract(ctx context.Context, node string) {
	if r.deps.Consciousness != nil {
		r.deps.Consciousness.Retract(ctx, node)
	}
}

var attributeKeys = []string{"title", "source_path", "mtime", "ctime", "schema_type", "isArchived"}

// projectNote assembles the projection of node, or nil when its container holds
// no prose.
func projectNote(ctx context.Context, facet *tree.Facet, node, authorKind string) (*bus.NoteProjection, error) {
	read, err := tree.ReadContainer(ctx, facet, node, tree.ReadOpts{})
	if err != nil {
		return nil, err
	}
	var texts []string
	for _, b := range read.Blocks {
		if !b.Dangling && b.Text != nil {
			texts = append(texts, *b.Text)
		}
	}
	body := joinBlocks(texts)
	if trimmed(body) == "" {
		return nil, nil
	}
	edges, err := facet.Dial.Edges(ctx, node)
	if err != nil {
		return nil, err
	}
	attrs := map[string]string{}
	tags := map[string]struct{}{}
	name := ""
	for _, e := range edges {
		if e.IsNode {
			continue
		}
		switch {
		case e.Predicate == "hasTag":
			tags[e.Value] = struct{}{}
		case e.Predicate == "hasName":
			name = e.Value
		case slices.Contains(attributeKeys, e.Predicate):
			attrs[e.Predicate] = e.Value
		}
	}
	history, err := tree.ContainerHistory(ctx, facet, node)
	if err != nil {
		return nil, err
	}
	p := &bus.NoteProjection{Node: node, Body: body, Lifecycle: "active", AuthorKind: authorKind}
	if attrs["isArchived"] == "true" {
		p.Lifecycle = "archived"
	}
	p.Title = attrs["title"]
	if p.Title == "" {
		p.Title = name
	}
	p.SourcePath = attrs["source_path"]
	p.SchemaType = attrs["schema_type"]
	for t := range tags {
		p.Tags = append(p.Tags, t)
	}
	sort.Strings(p.Tags)
	if len(history) > 0 {
		n := len(history)
		p.Revision = &n
	}
	p.CreatedAt = attrs["ctime"]
	if p.CreatedAt == "" && len(history) > 0 && history[0].At != nil {
		p.CreatedAt = *history[0].At
	}
	p.UpdatedAt = attrs["mtime"]
	if p.UpdatedAt == "" && len(history) > 0 && history[len(history)-1].At != nil {
		p.UpdatedAt = *history[len(history)-1].At
	}
	return p, nil
}

func joinBlocks(texts []string) string {
	out := ""
	for i, t := range texts {
		if i > 0 {
			out += "\n\n"
		}
		out += t
	}
	return out
}

func trimmed(s string) string {
	start, end := 0, len(s)
	for start < end && isSpace(s[start]) {
		start++
	}
	for end > start && isSpace(s[end-1]) {
		end--
	}
	return s[start:end]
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
	delta, err := notes.MaybeReconcileInlineTags(ctx, tree.NewBodies(r.deps.Containers, ""), r.deps.Chaos.Dial, r.deps.Chaos.Scope, r.deps.Tags, container)
	if err != nil {
		slog.Error("calliope-mcp: inline-tag reconcile failed", "container", container, "err", err.Error())
		return map[string]any{"tags_error": "Error: " + err.Error()}
	}
	if delta == nil {
		return nil
	}
	return map[string]any{"tags": delta}
}
