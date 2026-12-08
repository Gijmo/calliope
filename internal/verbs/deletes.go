package verbs

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"git.notusmi.com/rob/calliope/internal/notes"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// hideable are the types a suppress or restore takes: a Note, a document or a
// Governance note. Purge stays Note-only.
func hideable() notes.NoteTypeSet {
	return notes.NoteTypeSet{notes.NoteKind, "DigitalDocument", "Governance"}
}

type idsArgs struct {
	IDs        []string `json:"ids"`
	DryRun     *bool    `json:"dry_run"`
	Purge      *bool    `json:"purge"`
	Placements string   `json:"placements"`
}

func (r *registry) deleteVerbs() {
	r.add("delete_note", typed(r.deleteNoteCall))
	r.add("restore_note", typed(r.restoreNoteCall))
}

func (r *registry) deleteNoteCall(ctx context.Context, arg idsArgs) *mcp.CallToolResult {
	if arg.Purge == nil || !*arg.Purge {
		return r.suppressCall(ctx, arg)
	}

	return r.purgeCall(ctx, arg)
}

func (r *registry) suppressCall(ctx context.Context, arg idsArgs) *mcp.CallToolResult {
	chaos := r.deps.Chaos
	res, err := notes.SuppressNotes(
		ctx,
		chaos.Dial,
		chaos.Scope,
		notes.SuppressInput{IDs: arg.IDs, DryRun: arg.DryRun},
		hideable(),
	)
	if err != nil {
		return noteFailure(err)
	}
	if !res.DryRun {
		for _, n := range res.Notes {
			if slices.Contains([]string{"suppressed", "already_suppressed", "not_found"}, n.Status) {
				r.retract(ctx, n.NodeID)
			}
		}
	}
	verb := "suppressed"
	if res.DryRun {
		verb = "would suppress"
	}
	suppressTotals := res.Totals

	return answer(
		fmt.Sprintf(
			"%s %d note(s), %d already suppressed, %d not found.",
			verb,
			suppressTotals.Suppressed,
			suppressTotals.AlreadySuppressed,
			suppressTotals.NotFound,
		),
		res,
	)
}

func (r *registry) purgeCall(ctx context.Context, arg idsArgs) *mcp.CallToolResult {
	chaos := r.deps.Chaos
	res, err := notes.DeleteNotes(
		ctx,
		chaos.Dial,
		chaos.Scope,
		r.deps.Tags,
		notes.DeleteNotesInput{IDs: arg.IDs, DryRun: arg.DryRun, Placements: arg.Placements},
	)
	if err != nil {
		return noteFailure(err)
	}
	if !res.DryRun {
		for _, n := range res.Notes {
			if n.Status == "deleted" || n.Status == "not_found" {
				r.retract(ctx, n.NodeID)
			}
		}
	}
	verb := "purged"
	if res.DryRun {
		verb = "would purge"
	}
	deleteTotals := res.Totals
	body := purgeBody{DeleteNotesResult: res, Mode: "purge"}

	return answer(
		fmt.Sprintf(
			"%s %d note(s), %d not found, %d block(s), %d tag row(s).",
			verb,
			deleteTotals.Deleted,
			deleteTotals.NotFound,
			deleteTotals.Blocks,
			deleteTotals.TagRows,
		),
		body,
	)
}

type purgeBody struct {
	notes.DeleteNotesResult

	Mode string `json:"mode"`
}

func (r *registry) restoreNoteCall(ctx context.Context, arg idsArgs) *mcp.CallToolResult {
	chaos := r.deps.Chaos
	res, err := notes.RestoreNotes(ctx, chaos.Dial, chaos.Scope, arg.IDs, hideable())
	if err != nil {
		return noteFailure(err)
	}
	for _, n := range res.Notes {
		if n.Status == "restored" {
			r.publishNote(ctx, n.NodeID, "")
		}
	}
	t := res.Totals

	return answer(
		fmt.Sprintf("restored %d note(s), %d not suppressed, %d not found.", t.Restored, t.NotSuppressed, t.NotFound),
		res,
	)
}

func (r *registry) tagVerbs() {
	chaos, tags := r.deps.Chaos, r.deps.Tags
	r.add("list_by_tag", typed(func(ctx context.Context, a struct {
		Tag               string `json:"tag"`
		IncludeSuppressed *bool  `json:"include_suppressed"`
	}) *mcp.CallToolResult {
		res, err := notes.ListByTag(ctx, chaos.Dial, chaos.Scope, a.Tag, a.IncludeSuppressed != nil && *a.IncludeSuppressed)
		if err != nil {
			return failure(err)
		}

		return answer(fmt.Sprintf("%d note(s) carry %s.", len(res.NodeIDs), res.Tag), res)
	}))
	r.add("list_tags", func(ctx context.Context, _ json.RawMessage) *mcp.CallToolResult {
		hidden, err := r.hidden(ctx)
		if err != nil {
			return failure(err)
		}
		res, err := notes.ListTags(ctx, tags, hidden)
		if err != nil {
			return failure(err)
		}
		if res.Tags == nil {
			res.Tags = []notes.TagCount{}
		}

		return answer(fmt.Sprintf("%d tag(s).", len(res.Tags)), res)
	})
}

func (r *registry) setProperties() {
	chaos := r.deps.Chaos
	r.add("set_properties", typed(func(ctx context.Context, arg struct {
		ContainerID string `json:"container_id"`
		Properties  []struct {
			Predicate string `json:"predicate"`
			Values    []struct {
				Literal *string `json:"literal"`
				Node    *string `json:"node"`
			} `json:"values"`
		} `json:"properties"`
		Tags        []string `json:"tags"`
		Frontmatter *string  `json:"frontmatter"`
		Retract     bool     `json:"retract"`
	}) *mcp.CallToolResult {
		setPropertiesInput := notes.SetPropertiesInput{
			ContainerID: arg.ContainerID,
			Tags:        arg.Tags,
			Frontmatter: arg.Frontmatter,
			Retract:     arg.Retract,
		}
		for i, p := range arg.Properties {
			prop := notes.Property{Predicate: p.Predicate, Values: []notes.PropertyValue{}}
			for j, v := range p.Values {
				if (v.Literal == nil) == (v.Node == nil) {
					return refuse("bad_args", fmt.Sprintf("send exactly one of literal or node at properties[%d].values[%d]", i, j))
				}
				prop.Values = append(prop.Values, notes.PropertyValue{Literal: v.Literal, Node: v.Node})
			}
			setPropertiesInput.Properties = append(setPropertiesInput.Properties, prop)
		}
		res, err := notes.SetProperties(ctx, chaos.Dial, chaos.Scope, r.deps.Tags, setPropertiesInput)
		if err != nil {
			return noteFailure(err)
		}

		return answer(
			fmt.Sprintf(
				"+%d -%d edge(s), +%d -%d tag(s).",
				len(res.Added),
				len(res.Removed),
				len(res.TagsAdded),
				len(res.TagsRemoved),
			),
			res,
		)
	}))
}
