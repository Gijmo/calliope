package verbs

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func tenantOf(t *string) string {
	if t == nil || *t == "" {
		return tree.DefaultTenant
	}

	return *t
}

func (r *registry) writeContainer() {
	facet := r.deps.Containers
	r.add(writeContainer, typed(func(ctx context.Context, arg struct {
		Container    string              `json:"container"`
		Ops          *[]tree.WireOp      `json:"ops"`
		Slot         *string             `json:"slot"`
		Replacements *[]tree.Replacement `json:"replacements"`
		Tenant       *string             `json:"tenant"`
	}) *mcp.CallToolResult {
		graph := tenantOf(arg.Tenant)
		const exactlyOne = "send exactly one of ops or replacements"
		var result any
		var noop bool
		var text string
		var edited []string
		switch {
		case arg.Replacements != nil:
			if arg.Ops != nil {
				return refuse("bad_args", exactlyOne)
			}
			slot := ""
			if arg.Slot != nil {
				slot = *arg.Slot
			}
			patched, err := tree.PatchContainer(
				ctx,
				facet,
				tree.PatchInput{Container: arg.Container, Slot: slot, Replacements: *arg.Replacements},
				graph,
			)
			if err != nil {
				return writeFailure(err)
			}
			edited, result, noop = patched.SlotsChanged, patched, patched.Noop
			if noop {
				text = "noop: the replacements changed nothing"
			} else {
				tx := int64(0)
				if patched.Tx != nil {
					tx = *patched.Tx
				}
				text = fmt.Sprintf("patched %d block(s) in tx %d", len(patched.SlotsChanged), tx)
			}
		case arg.Ops != nil:
			if arg.Slot != nil {
				return refuse("bad_args", "slot applies only to replacements")
			}
			typed, detail := tree.ContainerOps(*arg.Ops)
			if detail != "" {
				return refuse("bad_args", detail)
			}
			saved, err := tree.WriteContainer(ctx, facet, arg.Container, typed, graph)
			if err != nil {
				return writeFailure(err)
			}
			for _, op := range typed {
				if op.Kind == tree.KindUpdate {
					edited = append(edited, op.Slot)
				}
			}
			result, noop = saved, saved.Noop
			if noop {
				text = "noop: every op netted out"
			} else {
				text = fmt.Sprintf("applied %d op(s)", len(saved.Applied))
			}
		default:
			return refuse("bad_args", exactlyOne)
		}
		extra := map[string]any{}
		if !noop && graph == tree.DefaultTenant {
			maps.Copy(extra, r.afterContainerWrite(ctx, arg.Container))
			r.publishNote(ctx, arg.Container, "")
			if len(edited) > 0 {
				others, err := tree.FanOutContainers(ctx, facet.Dial, edited, arg.Container)
				if err != nil {
					return writeFailure(err)
				}
				for _, other := range others {
					r.afterContainerWrite(ctx, other)
					r.publishNote(ctx, other, "")
				}
			}
		}

		return answer(text, withExtras(result, extra))
	}))
}

func (r *registry) moveBlocks() {
	facet := r.deps.Containers
	r.add("move_blocks", typed(func(ctx context.Context, arg struct {
		From     string   `json:"from"`
		To       string   `json:"to"`
		Slots    []string `json:"slots"`
		Position string   `json:"position"`
		Tenant   *string  `json:"tenant"`
	}) *mcp.CallToolResult {
		moved, err := tree.MoveBlocks(
			ctx,
			facet,
			tree.MoveArgs{From: arg.From, To: arg.To, Slots: arg.Slots, Position: arg.Position},
			tenantOf(arg.Tenant),
		)
		if err != nil {
			return writeFailure(err)
		}

		return answer(fmt.Sprintf("moved %d block(s)", len(moved.Moved)), moved)
	}))
}

func (r *registry) readContainer() {
	facet := r.deps.Containers
	r.add("read_container", typed(func(ctx context.Context, arg struct {
		Container  string `json:"container"`
		AsOfTx     *int64 `json:"as_of_tx"`
		Facts      bool   `json:"facts"`
		Placements bool   `json:"placements"`
	}) *mcp.CallToolResult {
		token := arg.Container
		if chaosdial.IsStyx(token) {
			res, err := chaosdial.ResolveStyx(ctx, facet.Dial, []string{token})
			if err != nil {
				return failure(err)
			}
			hit, ok := res.Tokens[token]
			if !ok {
				return refuse("not_found", token)
			}
			token = hit
		}
		res, err := tree.ReadContainer(
			ctx,
			facet,
			token,
			tree.ReadOpts{AsOfTx: arg.AsOfTx, Facts: arg.Facts, Placements: arg.Placements},
		)
		if err != nil {
			return writeFailure(err)
		}
		asOf := ""
		if arg.AsOfTx != nil {
			asOf = fmt.Sprintf(" as of tx %d", *arg.AsOfTx)
		}

		return answer(fmt.Sprintf("%d block(s)%s", len(res.Blocks), asOf), res)
	}))
}

func (r *registry) readContainers() {
	facet := r.deps.Containers
	r.add("read_containers", typed(func(ctx context.Context, arg struct {
		Containers []string `json:"containers"`
		Texts      *bool    `json:"texts"`
		Facts      bool     `json:"facts"`
	}) *mcp.CallToolResult {
		texts := arg.Texts == nil || *arg.Texts
		asked := dedupe(arg.Containers)
		var styx []string
		for _, c := range asked {
			if chaosdial.IsStyx(c) {
				styx = append(styx, c)
			}
		}
		resolved, err := chaosdial.ResolveStyx(ctx, facet.Dial, styx)
		if err != nil {
			return failure(err)
		}
		unresolved := map[string]bool{}
		for _, m := range resolved.Missing {
			unresolved[m] = true
		}
		tokenOf := func(c string) string {
			if t, ok := resolved.Tokens[c]; ok {
				return t
			}

			return c
		}
		var readable []string
		for _, c := range asked {
			if !unresolved[c] {
				readable = append(readable, c)
			}
		}
		out := tree.ReadContainersResult{Containers: []tree.BatchContainer{}, Missing: []string{}}
		if len(readable) > 0 {
			tokens := make([]string, len(readable))
			for i, c := range readable {
				tokens[i] = tokenOf(c)
			}
			out, err = tree.ReadContainers(ctx, facet, dedupe(tokens), tree.BatchOpts{Texts: texts, Facts: arg.Facts})
			if err != nil {
				return writeFailure(err)
			}
		}
		if len(resolved.Tokens) > 0 || len(unresolved) > 0 {
			rows := map[string]tree.BatchContainer{}
			for _, row := range out.Containers {
				rows[row.Container] = row
			}
			gone := out.Missing
			out.Containers = []tree.BatchContainer{}
			for _, c := range readable {
				if row, ok := rows[tokenOf(c)]; ok {
					row.Container = c
					out.Containers = append(out.Containers, row)
				}
			}
			out.Missing = []string{}
			for _, c := range asked {
				if unresolved[c] || slices.Contains(gone, tokenOf(c)) {
					out.Missing = append(out.Missing, c)
				}
			}
		}

		return answer(fmt.Sprintf("%d container(s), %d missing", len(out.Containers), len(out.Missing)), out)
	}))
}

func dedupe(in []string) []string {
	var out []string
	for _, v := range in {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}

	return out
}

func (r *registry) containerHistory() {
	facet := r.deps.Containers
	r.add("container_history", typed(func(ctx context.Context, a struct {
		Container string `json:"container"`
	}) *mcp.CallToolResult {
		txs, err := tree.ContainerHistory(ctx, facet, a.Container)
		if err != nil {
			return writeFailure(err)
		}
		if txs == nil {
			txs = []chaosdial.HistoryEntry{}
		}

		return answer(fmt.Sprintf("%d transaction(s)", len(txs)), map[string]any{"transactions": txs, "count": len(txs)})
	}))
}

func (r *registry) blobCensus() {
	facet := r.deps.Containers
	r.add("blob_census", typed(func(ctx context.Context, arg struct {
		Execute *bool `json:"execute"`
	}) *mcp.CallToolResult {
		report, err := blobs.RunCensus(ctx, blobs.Deps{
			GC:   facet.GC,
			Dial: facet.Dial,
		}, blobs.Options{Execute: arg.Execute != nil &&
			*arg.Execute})
		if err != nil {
			return failure(err)
		}
		text := "INCOMPLETE census — nothing marked, nothing reaped"
		if report.Complete {
			text = fmt.Sprintf(
				"complete: %d held, %d marked, %d reaped, %d dangling",
				report.Held,
				len(report.Marked),
				len(report.Reaped),
				len(report.Dangling),
			)
		}

		return answer(text, report)
	}))
}

func (r *registry) tagSeed() {
	r.add("tag_seed_read", func(_ context.Context, _ json.RawMessage) *mcp.CallToolResult {
		seed, refused := bus.ReadTagSeed(r.deps.env)
		if refused != nil {
			return refuse(refused.Code, refused.Detail)
		}

		return answer(seed.TagStyles, seed)
	})
}

func (r *registry) writingDeltas() {
	r.add("writing_deltas_ingest", typed(func(ctx context.Context, a struct {
		Events json.RawMessage `json:"events"`
	}) *mcp.CallToolResult {
		res, refused := bus.IngestBatch(ctx, r.deps.Telemetry, a.Events)
		if refused != nil {
			return refuse(refused.Code, refused.Detail)
		}

		return answer(fmt.Sprintf("accepted %d onto %s", res.Accepted, res.Topic), res)
	}))
}
