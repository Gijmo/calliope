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
	"git.notusmi.com/rob/calliope/internal/tree"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (r *registry) search() {
	r.add("search", func(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var a struct {
			Query string  `json:"query"`
			Scope *string `json:"scope"`
			K     *int    `json:"k"`
		}
		if bad := decode(raw, &a); bad != nil {
			return bad
		}
		res := bus.SearchResponse{Hits: []bus.SearchHit{}, ArmsQueried: []bus.SearchArm{}, ArmsDark: []bus.SearchArm{bus.ArmFTS, bus.ArmSemantic}}
		if r.deps.Search != nil {
			scope, k := "", 0
			if a.Scope != nil {
				scope = *a.Scope
			}
			if a.K != nil {
				k = *a.K
			}
			found, err := r.deps.Search.Search(ctx, a.Query, scope, k)
			if err != nil {
				return failure(err)
			}
			res = found
		}
		hidden, err := r.hidden(ctx)
		if err != nil {
			return failure(err)
		}
		res.Hits = notes.Visible(res.Hits, hidden, func(h bus.SearchHit) string { return h.ID })
		if res.Hits == nil {
			res.Hits = []bus.SearchHit{}
		}
		if res.ArmsQueried == nil {
			res.ArmsQueried = []bus.SearchArm{}
		}
		if res.ArmsDark == nil {
			res.ArmsDark = []bus.SearchArm{}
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
	})
}

func (r *registry) revisions() {
	store := r.deps.Revisions
	r.add("file_revisions", func(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var a struct {
			ID       *int64  `json:"id"`
			FilePath *string `json:"file_path"`
			Repo     *string `json:"repo"`
			Limit    *int    `json:"limit"`
		}
		if bad := decode(raw, &a); bad != nil {
			return bad
		}
		rows, err := store.Revisions(ctx, notes.RevisionQuery{ID: a.ID, FilePath: a.FilePath, Repo: a.Repo, Limit: a.Limit})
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
	})
	r.add("revision_deltas", func(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var a struct {
			RevisionID int64 `json:"revision_id"`
		}
		if bad := decode(raw, &a); bad != nil {
			return bad
		}
		rows, err := store.DeltasFor(ctx, a.RevisionID)
		if err != nil {
			return failure(err)
		}
		if rows == nil {
			rows = []notes.RevisionDeltaRow{}
		}
		return answer(fmt.Sprintf("%d delta(s).", len(rows)), map[string]any{"deltas": rows})
	})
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
	PinID string `json:"pin_id"`
	resolvedPointer
}

// utf16Slice is JavaScript's text.slice(from, to) over UTF-16 code units.
func utf16Slice(text string, from, to int) string {
	units := utf16.Encode([]rune(text))
	clamp := func(i int) int {
		if i < 0 {
			i += len(units)
		}
		return max(0, min(i, len(units)))
	}
	f, t := clamp(from), clamp(to)
	if f >= t {
		return ""
	}
	return string(utf16.Decode(units[f:t]))
}

func (r *registry) resolve(ctx context.Context, bodies tree.NoteBodies, p bus.BodyPointer, receivedAt string) (resolvedPointer, error) {
	sections, err := bodies.ReadBody(ctx, p.Node)
	if err != nil {
		return resolvedPointer{}, err
	}
	for _, s := range sections {
		if s.ID != p.Section {
			continue
		}
		out := resolvedPointer{Pointer: p, ReceivedAt: receivedAt, Drift: "none"}
		if utf16Slice(s.Text, p.OffsetFrom, p.OffsetTo) != p.Text && !strings.Contains(s.Text, p.Text) {
			text := s.Text
			out.Drift, out.CurrentText = "drifted", &text
		}
		return out, nil
	}
	return resolvedPointer{Pointer: p, ReceivedAt: receivedAt, Drift: "gone"}, nil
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
	r.add("unpin", func(_ context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var a struct {
			PinID string `json:"pin_id"`
		}
		if bad := decode(raw, &a); bad != nil {
			return bad
		}
		if !r.deps.Focus.Unpin(a.PinID) {
			return refuse("not_found", a.PinID+" names no pin in the register")
		}
		return answer("unpinned "+a.PinID, map[string]any{"removed": true, "pin_id": a.PinID})
	})
}

func (r *registry) copyReference() {
	dial := r.deps.Chaos.Dial
	r.add("copy_reference", func(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
		var a struct {
			NodeID string `json:"node_id"`
		}
		if bad := decode(raw, &a); bad != nil {
			return bad
		}
		known, err := dial.ResolveNodes(ctx, []string{a.NodeID})
		if err != nil {
			return failure(err)
		}
		title, ok := known[a.NodeID]
		if !ok {
			return refuse("not_found", a.NodeID+" resolves to no node on the notes graph")
		}
		clean := strings.TrimSpace(strings.Join(strings.FieldsFunc(title, func(c rune) bool { return c == '\r' || c == '\n' }), " "))
		wikilink := "[[" + clean + "]]"
		compound := wikilink + " (" + a.NodeID + ")"
		return answer(compound, map[string]any{
			"compound": compound, "wikilink": wikilink, "id": a.NodeID, "title": clean, "address_form": "node",
		})
	})
}
