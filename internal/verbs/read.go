package verbs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/instant"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/search"
	"git.notusmi.com/rob/calliope/internal/tree"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (r *registry) search() {
	r.add(search2, typed(func(ctx context.Context, arg struct {
		Query string  `json:"query"`
		Scope *string `json:"scope"`
		K     *int    `json:"k"`
	}) *mcp.CallToolResult {
		res := search.SearchResponse{
			Hits:        []search.SearchHit{},
			ArmsQueried: []search.SearchArm{},
			ArmsDark:    []search.SearchArm{search.ArmFTS, search.ArmSemantic},
		}
		if r.deps.Search != nil {
			scope, key := "", 0
			if arg.Scope != nil {
				scope = *arg.Scope
			}
			if arg.K != nil {
				key = *arg.K
			}
			found, err := r.deps.Search.Search(ctx, arg.Query, scope, key)
			if err != nil {
				return failure(err)
			}
			res = found
		}
		hidden, err := r.hidden(ctx)
		if err != nil {
			return failure(err)
		}
		res.Hits = notes.Visible(res.Hits, hidden, func(h search.SearchHit) string { return h.ID })
		if res.ArmsQueried == nil {
			res.ArmsQueried = []search.SearchArm{}
		}
		if res.ArmsDark == nil {
			res.ArmsDark = []search.SearchArm{}
		}
		dark := ""
		if len(res.ArmsDark) > 0 {
			words := make([]string, len(res.ArmsDark))
			for i, arm := range res.ArmsDark {
				words[i] = string(arm)
			}
			dark = " (dark: " + strings.Join(words, ", ") + ")"
		}

		return answer(fmt.Sprintf("%d hit(s)%s.", len(res.Hits), dark), res)
	}))
}

func (r *registry) revisions() {
	store := r.deps.Revisions
	r.add("file_revisions", typed(func(ctx context.Context, arg struct {
		ID       *int64  `json:"id"`
		FilePath *string `json:"file_path"`
		Repo     *string `json:"repo"`
		Limit    *int    `json:"limit"`
	}) *mcp.CallToolResult {
		rows, err := store.Revisions(
			ctx,
			notes.RevisionQuery{ID: arg.ID, FilePath: arg.FilePath, Repo: arg.Repo, Limit: arg.Limit},
		)
		if err != nil {
			return failure(err)
		}
		out := make([]notes.RevisionRow, 0, len(rows))
		for _, row := range rows {
			row.SummaryGeneratedAt = dateTime(row.SummaryGeneratedAt)
			row.CapturedAt = dateTime(row.CapturedAt)
			out = append(out, row)
		}

		return answer(fmt.Sprintf("%d revision(s).", len(out)), map[string]any{"revisions": out})
	}))
	r.add("revision_deltas", typed(func(ctx context.Context, a struct {
		RevisionID int64 `json:"revision_id"`
	}) *mcp.CallToolResult {
		rows, err := store.DeltasFor(ctx, a.RevisionID)
		if err != nil {
			return failure(err)
		}
		if rows == nil {
			rows = []notes.RevisionDeltaRow{}
		}

		return answer(fmt.Sprintf("%d delta(s).", len(rows)), map[string]any{"deltas": rows})
	}))
}

func dateTime(v *string) *string {
	if v == nil {
		return nil
	}
	if s, ok := instant.AsDateTime(*v); ok {
		return &s
	}

	return nil
}

type resolvedPointer struct {
	Pointer     bus.BodyPointer `json:"pointer"`
	ReceivedAt  string          `json:"received_at"`
	Drift       string          `json:"drift"`
	CurrentText *string         `json:"current_text,omitempty"`
}

type resolvedPin struct {
	resolvedPointer

	PinID string `json:"pin_id"`
}

// utf16Slice is JavaScript's text.slice(from, to) over UTF-16 code units.
func utf16Slice(text string, from, dest int) string {
	units := utf16.Encode([]rune(text))
	clamp := func(i int) int {
		if i < 0 {
			i += len(units)
		}

		return max(0, min(i, len(units)))
	}
	f, t := clamp(from), clamp(dest)
	if f >= t {
		return ""
	}

	return string(utf16.Decode(units[f:t]))
}

func (r *registry) resolve(
	ctx context.Context,
	bodies tree.NoteBodies,
	bodyPointer bus.BodyPointer,
	receivedAt string,
) (resolvedPointer, error) {
	sections, err := bodies.ReadBody(ctx, bodyPointer.Node)
	if err != nil {
		return resolvedPointer{}, fmt.Errorf("%w", err)
	}
	for _, section := range sections {
		if section.ID != bodyPointer.Section {
			continue
		}
		out := resolvedPointer{Pointer: bodyPointer, ReceivedAt: receivedAt, Drift: "none"}
		if utf16Slice(section.Text, bodyPointer.OffsetFrom, bodyPointer.OffsetTo) != bodyPointer.Text &&
			!strings.Contains(section.Text, bodyPointer.Text) {
			text := section.Text
			out.Drift, out.CurrentText = "drifted", &text
		}

		return out, nil
	}

	return resolvedPointer{Pointer: bodyPointer, ReceivedAt: receivedAt, Drift: "gone"}, nil
}

func (r *registry) look() {
	bodies := tree.NewBodies(r.deps.Containers, "")
	r.add("look", func(ctx context.Context, _ json.RawMessage) *mcp.CallToolResult {
		hidden, err := r.hidden(ctx)
		if err != nil {
			return failure(err)
		}
		var focus *resolvedPointer
		if entry := r.deps.Focus.Current(); entry != nil && !hidden.Has(entry.Pointer.Node) {
			f, err := r.resolve(ctx, bodies, entry.Pointer, entry.ReceivedAt)
			if err != nil {
				return failure(err)
			}
			focus = &f
		}
		pins := []resolvedPin{}
		for _, pin := range r.deps.Focus.Pins() {
			if hidden.Has(pin.Pointer.Node) {
				continue
			}
			p, err := r.resolve(ctx, bodies, pin.Pointer, pin.ReceivedAt)
			if err != nil {
				return failure(err)
			}
			pins = append(pins, resolvedPin{PinID: pin.PinID, resolvedPointer: p})
		}
		text := "no focus"
		if focus != nil {
			text = fmt.Sprintf("%s · %s · drift: %s", focus.Pointer.Node, focus.Pointer.Section, focus.Drift)
		}

		return answer(fmt.Sprintf("%s · %d pin(s)", text, len(pins)), map[string]any{"focus": focus, "pins": pins})
	})
}

func (r *registry) unpin() {
	r.add("unpin", typed(func(_ context.Context, arg struct {
		PinID string `json:"pin_id"`
	}) *mcp.CallToolResult {
		if !r.deps.Focus.Unpin(arg.PinID) {
			return refuse("not_found", arg.PinID+" names no pin in the register")
		}

		return answer("unpinned "+arg.PinID, map[string]any{"removed": true, "pin_id": arg.PinID})
	}))
}

func (r *registry) copyReference() {
	dial := r.deps.Chaos.Dial
	r.add("copy_reference", typed(func(ctx context.Context, arg struct {
		NodeID string `json:"node_id"`
	}) *mcp.CallToolResult {
		known, err := dial.ResolveNodes(ctx, []string{arg.NodeID})
		if err != nil {
			return failure(err)
		}
		title, ok := known[arg.NodeID]
		if !ok {
			return refuse("not_found", arg.NodeID+" resolves to no node on the notes graph")
		}
		clean := strings.TrimSpace(strings.Join(strings.FieldsFunc(title, func(c rune) bool {
			return c == '\r' ||
				c == '\n'
		}), " "))
		wikilink := "[[" + clean + "]]"
		compound := wikilink + " (" + arg.NodeID + ")"

		return answer(compound, map[string]any{
			"compound": compound, "wikilink": wikilink, "id": arg.NodeID, title2: clean, "address_form": "node",
		})
	}))
}
