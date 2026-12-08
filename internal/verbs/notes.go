package verbs

import (
	"context"
	"fmt"
	"slices"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/tree"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (r *registry) createNote() {
	chaos := r.deps.Chaos
	r.add(createNote, typed(func(ctx context.Context, arg struct {
		Title  string   `json:"title"`
		Parent *string  `json:"parent"`
		Tags   []string `json:"tags"`
		Type   *string  `json:"type"`
	}) *mcp.CallToolResult {
		var minter notes.Minter
		if r.deps.Containers != nil && r.deps.Containers.Blobs != nil {
			minter = r.deps.Containers.Blobs
		}
		res, err := notes.CreateNote(ctx, chaos.Dial, chaos.Scope,
			notes.CreateNoteInput{Title: arg.Title, Parent: arg.Parent, Tags: arg.Tags, Type: arg.Type}, r.deps.Tags, minter)
		if err != nil {
			return noteFailure(err)
		}
		state := "existing"
		if res.Created {
			state = "created"
		}

		return answer(fmt.Sprintf("note %s (%s)", res.NodeID, state), res)
	}))
}

// noteHandle is a note verb's handle: the container id, else the source path,
// each counted only when non-empty.
func noteHandle(verb string, id, path *string) (string, string, *mcp.CallToolResult) {
	var idx, pool string
	if id != nil {
		idx = *id
	}
	if path != nil {
		pool = *path
	}
	if idx == "" && pool == "" {
		return "", "", refuse("bad_args", verb+" needs a container_id or a source_path")
	}

	return idx, pool, nil
}

func (r *registry) resolveNote(ctx context.Context, id, path string) (string, error) {
	if id != "" {
		return id, nil
	}
	hits, err := r.deps.Chaos.Dial.FindByName(ctx, "Note", path)
	if err != nil {
		return "", fmt.Errorf("chaosdial.Dial.FindByName: %w", err)
	}
	if len(hits) == 0 {
		return "", nil
	}

	return hits[0], nil
}

type handleArgs struct {
	ContainerID *string `json:"container_id"`
	SourcePath  *string `json:"source_path"`
}

func (r *registry) exportNote() {
	chaos := r.deps.Chaos
	bodies := tree.NewBodies(r.deps.Containers, "")
	r.add("export_note", typed(func(ctx context.Context, a handleArgs) *mcp.CallToolResult {
		id, path, bad := noteHandle("export_note", a.ContainerID, a.SourcePath)
		if bad != nil {
			return bad
		}
		node, err := r.resolveNote(ctx, id, path)
		if err != nil {
			return failure(err)
		}
		if node == "" {
			return refuse("not_found", path)
		}
		body, err := bodies.ReadBody(ctx, node)
		if err != nil {
			return failure(err)
		}
		if len(body) == 0 {
			return refuse("not_found", node)
		}
		edges, err := chaos.Dial.Edges(ctx, node)
		if err != nil {
			return failure(err)
		}
		texts := make([]string, len(body))
		for i, s := range body {
			texts[i] = s.Text
		}
		text := joinBlocks(texts)
		var yaml *string
		if fm, ok := notes.FrontmatterOf(edges); ok {
			yaml = &fm
		}
		markdown := notes.WithFrontmatter(text, yaml)

		return answer(fmt.Sprintf("%d block(s), %d chars.", len(body), jsLen(markdown)),
			map[string]any{"container_id": node, "markdown": markdown, "block_count": len(body)})
	}))
}

func provenanceKeys() []string {
	return []string{
		"source_path",
		"raw_hash",
		"source_kind",
		"mtime",
		"ctime",
		title2,
		"schema_type",
		"file_path",
		"dissolved_at",
	}
}

func (r *registry) materialize() {
	bodies := tree.NewBodies(r.deps.Containers, "")
	r.add("materialize_note", typed(func(ctx context.Context, a handleArgs) *mcp.CallToolResult {
		return r.materializeCall(ctx, bodies, a)
	}))
}

func (r *registry) nodeEdges(ctx context.Context, node string) ([]chaosdial.NodeEdge, error) {
	if node == "" {
		return nil, nil
	}
	found, err := r.deps.Chaos.Dial.Edges(ctx, node)
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
	}

	return found, nil
}

func tagsAndProvenance(edges []chaosdial.NodeEdge) ([]string, map[string]string) {
	tags := []string{}
	provenance := map[string]string{}
	for _, e := range edges {
		if e.Predicate == "hasTag" && !e.IsNode {
			tags = append(tags, e.Value)
		}
		if !e.IsNode && slices.Contains(provenanceKeys(), e.Predicate) {
			provenance[e.Predicate] = e.Value
		}
	}

	return tags, provenance
}

func (r *registry) materializeCall(ctx context.Context, bodies tree.NoteBodies, a handleArgs) *mcp.CallToolResult {
	ident, path, bad := noteHandle("materialize_note", a.ContainerID, a.SourcePath)
	if bad != nil {
		return bad
	}
	node, err := r.resolveNote(ctx, ident, path)
	if err != nil {
		return failure(err)
	}
	edges, err := r.nodeEdges(ctx, node)
	if err != nil {
		return failure(err)
	}
	if node == "" || len(edges) == 0 {
		missing := ident
		if missing == "" {
			missing = path
		}

		return refuse("not_found", missing)
	}
	body, err := bodies.ReadBody(ctx, node)
	if err != nil {
		return failure(err)
	}
	tags, provenance := tagsAndProvenance(edges)
	out := map[string]any{"container_id": node}
	if fm, ok := notes.FrontmatterOf(edges); ok {
		out["frontmatter"] = fm
	}
	blocks := make([]tree.Section, 0, len(body))
	blocks = append(blocks, body...)
	out["blocks"], out["tags"], out["provenance"] = blocks, tags, provenance

	return answer(fmt.Sprintf("%d block(s), %d tag(s).", len(blocks), len(tags)), out)
}

func (r *registry) dissolve() {
	chaos := r.deps.Chaos
	bodies := tree.NewBodies(r.deps.Containers, "")
	r.add("dissolve_note", typed(func(ctx context.Context, arg struct {
		SourcePath string `json:"source_path"`
		Blocks     []struct {
			Text string `json:"text"`
		} `json:"blocks"`
		Title      *string `json:"title"`
		SourceKind *string `json:"source_kind"`
		SchemaType *string `json:"schema_type"`
		FilePath   *string `json:"file_path"`
		Mtime      *string `json:"mtime"`
		Ctime      *string `json:"ctime"`
		RawHash    *string `json:"raw_hash"`
	}) *mcp.CallToolResult {
		blocks := make([]string, len(arg.Blocks))
		for i, b := range arg.Blocks {
			blocks[i] = b.Text
		}
		res, err := notes.DissolveContainer(ctx, bodies, chaos.Dial, chaos.Scope, r.deps.Tags, notes.DissolveContainerInput{
			SourcePath: arg.SourcePath, Blocks: blocks, Title: arg.Title, SchemaType: arg.SchemaType,
			SourceKind: arg.SourceKind, Mtime: arg.Mtime, Ctime: arg.Ctime, FilePath: arg.FilePath, RawHash: arg.RawHash,
		})
		if err != nil {
			return noteFailure(err)
		}
		if res.Generation != notes.GenerationNooped {
			r.publishNote(ctx, res.NodeID, "human")
		}

		return answer(fmt.Sprintf("Dissolved %s -> note %s (%s).", arg.SourcePath, res.NodeID, res.Generation), res)
	}))
}
