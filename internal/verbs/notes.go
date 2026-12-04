package verbs

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/tree"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (r *registry) createNote() {
	chaos := r.deps.Chaos
	r.add("create_note", func(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var a struct {
			Title  string   `json:"title"`
			Parent *string  `json:"parent"`
			Tags   []string `json:"tags"`
			Type   *string  `json:"type"`
		}
		if bad := decode(raw, &a); bad != nil {
			return bad
		}
		var minter notes.Minter
		if r.deps.Containers != nil && r.deps.Containers.Blobs != nil {
			minter = r.deps.Containers.Blobs
		}
		res, err := notes.CreateNote(ctx, chaos.Dial, chaos.Scope,
			notes.CreateNoteInput{Title: a.Title, Parent: a.Parent, Tags: a.Tags, Type: a.Type}, r.deps.Tags, minter)
		if err != nil {
			return noteFailure(err)
		}
		state := "existing"
		if res.Created {
			state = "created"
		}
		return answer(fmt.Sprintf("note %s (%s)", res.NodeID, state), res)
	})
}

// noteHandle is a note verb's handle: the container id, else the source path,
// each counted only when non-empty.
func noteHandle(verb string, id, path *string) (string, string, *mcp.CallToolResult) {
	var i, p string
	if id != nil {
		i = *id
	}
	if path != nil {
		p = *path
	}
	if i == "" && p == "" {
		return "", "", refuse("bad_args", verb+" needs a container_id or a source_path")
	}
	return i, p, nil
}

func (r *registry) resolveNote(ctx context.Context, id, path string) (string, error) {
	if id != "" {
		return id, nil
	}
	hits, err := r.deps.Chaos.Dial.FindByName(ctx, "Note", path)
	if err != nil || len(hits) == 0 {
		return "", err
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
	r.add("export_note", func(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var a handleArgs
		if bad := decode(raw, &a); bad != nil {
			return bad
		}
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
		text := ""
		for i, s := range body {
			if i > 0 {
				text += "\n\n"
			}
			text += s.Text
		}
		var yaml *string
		if fm, ok := notes.FrontmatterOf(edges); ok {
			yaml = &fm
		}
		markdown := notes.WithFrontmatter(text, yaml)
		return answer(fmt.Sprintf("%d block(s), %d chars.", len(body), jsLen(markdown)),
			map[string]any{"container_id": node, "markdown": markdown, "block_count": len(body)})
	})
}

var provenanceKeys = []string{"source_path", "raw_hash", "source_kind", "mtime", "ctime", "title", "schema_type", "file_path", "dissolved_at"}

func (r *registry) materialize() {
	chaos := r.deps.Chaos
	bodies := tree.NewBodies(r.deps.Containers, "")
	r.add("materialize_note", func(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var a handleArgs
		if bad := decode(raw, &a); bad != nil {
			return bad
		}
		id, path, bad := noteHandle("materialize_note", a.ContainerID, a.SourcePath)
		if bad != nil {
			return bad
		}
		node, err := r.resolveNote(ctx, id, path)
		if err != nil {
			return failure(err)
		}
		var edges []chaosdial.NodeEdge
		if node != "" {
			found, err := chaos.Dial.Edges(ctx, node)
			if err != nil {
				return failure(err)
			}
			edges = found
		}
		if node == "" || len(edges) == 0 {
			missing := id
			if missing == "" {
				missing = path
			}
			return refuse("not_found", missing)
		}
		body, err := bodies.ReadBody(ctx, node)
		if err != nil {
			return failure(err)
		}
		tags := []string{}
		provenance := map[string]string{}
		for _, e := range edges {
			if e.Predicate == "hasTag" && !e.IsNode {
				tags = append(tags, e.Value)
			}
			if !e.IsNode && slices.Contains(provenanceKeys, e.Predicate) {
				provenance[e.Predicate] = e.Value
			}
		}
		out := map[string]any{"container_id": node}
		if fm, ok := notes.FrontmatterOf(edges); ok {
			out["frontmatter"] = fm
		}
		blocks := make([]tree.Section, 0, len(body))
		blocks = append(blocks, body...)
		out["blocks"], out["tags"], out["provenance"] = blocks, tags, provenance
		return answer(fmt.Sprintf("%d block(s), %d tag(s).", len(blocks), len(tags)), out)
	})
}

func (r *registry) dissolve() {
	chaos := r.deps.Chaos
	bodies := tree.NewBodies(r.deps.Containers, "")
	r.add("dissolve_note", func(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var a struct {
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
		}
		if bad := decode(raw, &a); bad != nil {
			return bad
		}
		blocks := make([]string, len(a.Blocks))
		for i, b := range a.Blocks {
			blocks[i] = b.Text
		}
		res, err := notes.DissolveContainer(ctx, bodies, chaos.Dial, chaos.Scope, r.deps.Tags, notes.DissolveContainerInput{
			SourcePath: a.SourcePath, Blocks: blocks, Title: a.Title, SchemaType: a.SchemaType,
			SourceKind: a.SourceKind, Mtime: a.Mtime, Ctime: a.Ctime, FilePath: a.FilePath, RawHash: a.RawHash,
		})
		if err != nil {
			return noteFailure(err)
		}
		if res.Generation != notes.GenerationNooped {
			r.publishNote(ctx, res.NodeID, "human")
		}
		return answer(fmt.Sprintf("Dissolved %s -> note %s (%s).", a.SourcePath, res.NodeID, res.Generation), res)
	})
}
