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

type writeContainerArgs struct {
	Container    string              `json:"container"`
	Ops          *[]tree.WireOp      `json:"ops"`
	Slot         *string             `json:"slot"`
	Replacements *[]tree.Replacement `json:"replacements"`
	Tenant       *string             `json:"tenant"`
}

// containerWrite is what one write_container call did: its answer, whether it
// netted out, and the slots it edited.
type containerWrite struct {
	result any
	noop   bool
	text   string
	edited []string
}

func (r *registry) writeContainer() {
	r.add(writeContainer, typed(r.writeContainerCall))
}

func (r *registry) writeContainerCall(ctx context.Context, arg writeContainerArgs) *mcp.CallToolResult {
	facet := r.deps.Containers
	graph := tenantOf(arg.Tenant)
	const exactlyOne = "send exactly one of ops or replacements"
	var done containerWrite
	var refused *mcp.CallToolResult
	switch {
	case arg.Replacements != nil:
		if arg.Ops != nil {
			return refuse("bad_args", exactlyOne)
		}
		done, refused = patchWrite(ctx, facet, arg, graph)
	case arg.Ops != nil:
		if arg.Slot != nil {
			return refuse("bad_args", "slot applies only to replacements")
		}
		done, refused = opsWrite(ctx, facet, arg, graph)
	default:
		return refuse("bad_args", exactlyOne)
	}
	if refused != nil {
		return refused
	}
	extra := map[string]any{}
	if !done.noop && graph == tree.DefaultTenant {
		refused = r.afterWrite(ctx, facet, arg.Container, done.edited, extra)
		if refused != nil {
			return refused
		}
	}

	return answer(done.text, withExtras(done.result, extra))
}

func patchWrite(
	ctx context.Context,
	facet *tree.Facet,
	arg writeContainerArgs,
	graph string,
) (containerWrite, *mcp.CallToolResult) {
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
		return containerWrite{}, writeFailure(err)
	}
	done := containerWrite{edited: patched.SlotsChanged, result: patched, noop: patched.Noop}
	if patched.Noop {
		done.text = "noop: the replacements changed nothing"

		return done, nil
	}
	tx := int64(0)
	if patched.Tx != nil {
		tx = *patched.Tx
	}
	done.text = fmt.Sprintf("patched %d block(s) in tx %d", len(patched.SlotsChanged), tx)

	return done, nil
}

func opsWrite(
	ctx context.Context,
	facet *tree.Facet,
	arg writeContainerArgs,
	graph string,
) (containerWrite, *mcp.CallToolResult) {
	typed, detail := tree.ContainerOps(*arg.Ops)
	if detail != "" {
		return containerWrite{}, refuse("bad_args", detail)
	}
	saved, err := tree.WriteContainer(ctx, facet, arg.Container, typed, graph)
	if err != nil {
		return containerWrite{}, writeFailure(err)
	}
	done := containerWrite{result: saved, noop: saved.Noop}
	for _, op := range typed {
		if op.Kind == tree.KindUpdate {
			done.edited = append(done.edited, op.Slot)
		}
	}
	if saved.Noop {
		done.text = "noop: every op netted out"
	} else {
		done.text = fmt.Sprintf("applied %d op(s)", len(saved.Applied))
	}

	return done, nil
}

func (r *registry) afterWrite(
	ctx context.Context,
	facet *tree.Facet,
	container string,
	edited []string,
	extra map[string]any,
) *mcp.CallToolResult {
	maps.Copy(extra, r.afterContainerWrite(ctx, container))
	r.publishNote(ctx, container, "")
	if len(edited) == 0 {
		return nil
	}
	others, err := tree.FanOutContainers(ctx, facet.Dial, edited, container)
	if err != nil {
		return writeFailure(err)
	}
	for _, other := range others {
		r.afterContainerWrite(ctx, other)
		r.publishNote(ctx, other, "")
	}

	return nil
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

type readContainersArgs struct {
	Containers []string `json:"containers"`
	Texts      *bool    `json:"texts"`
	Facts      bool     `json:"facts"`
}

func (r *registry) readContainers() {
	r.add("read_containers", typed(r.readContainersCall))
}

func (r *registry) readContainersCall(ctx context.Context, arg readContainersArgs) *mcp.CallToolResult {
	facet := r.deps.Containers
	texts := arg.Texts == nil || *arg.Texts
	asked := dedupe(arg.Containers)
	resolved, err := chaosdial.ResolveStyx(ctx, facet.Dial, styxAmong(asked))
	if err != nil {
		return failure(err)
	}
	names := styxNames{tokens: resolved.Tokens, unresolved: map[string]bool{}}
	for _, m := range resolved.Missing {
		names.unresolved[m] = true
	}
	readable := names.readable(asked)
	out, err := readBatch(ctx, facet, names, readable, tree.BatchOpts{Texts: texts, Facts: arg.Facts})
	if err != nil {
		return writeFailure(err)
	}
	if len(resolved.Tokens) > 0 || len(names.unresolved) > 0 {
		out = names.rename(out, asked, readable)
	}

	return answer(fmt.Sprintf("%d container(s), %d missing", len(out.Containers), len(out.Missing)), out)
}

func styxAmong(asked []string) []string {
	var styx []string
	for _, c := range asked {
		if chaosdial.IsStyx(c) {
			styx = append(styx, c)
		}
	}

	return styx
}

func readBatch(
	ctx context.Context,
	facet *tree.Facet,
	names styxNames,
	readable []string,
	opts tree.BatchOpts,
) (tree.ReadContainersResult, error) {
	out := tree.ReadContainersResult{Containers: []tree.BatchContainer{}, Missing: []string{}}
	if len(readable) == 0 {
		return out, nil
	}
	tokens := make([]string, len(readable))
	for i, c := range readable {
		tokens[i] = names.tokenOf(c)
	}
	out, err := tree.ReadContainers(ctx, facet, dedupe(tokens), opts)
	if err != nil {
		return out, fmt.Errorf("tree.ReadContainers: %w", err)
	}

	return out, nil
}

func (n styxNames) readable(asked []string) []string {
	var readable []string
	for _, c := range asked {
		if !n.unresolved[c] {
			readable = append(readable, c)
		}
	}

	return readable
}

// styxNames maps the styx names a batch read was asked by to the tokens it read.
type styxNames struct {
	tokens     map[string]string
	unresolved map[string]bool
}

func (n styxNames) tokenOf(c string) string {
	if t, ok := n.tokens[c]; ok {
		return t
	}

	return c
}

// rename answers a batch read under the names it was asked by, and names every
// unresolved or absent container as missing.
func (n styxNames) rename(out tree.ReadContainersResult, asked, readable []string) tree.ReadContainersResult {
	rows := map[string]tree.BatchContainer{}
	for _, row := range out.Containers {
		rows[row.Container] = row
	}
	gone := out.Missing
	out.Containers = []tree.BatchContainer{}
	for _, c := range readable {
		if row, ok := rows[n.tokenOf(c)]; ok {
			row.Container = c
			out.Containers = append(out.Containers, row)
		}
	}
	out.Missing = []string{}
	for _, c := range asked {
		if n.unresolved[c] || slices.Contains(gone, n.tokenOf(c)) {
			out.Missing = append(out.Missing, c)
		}
	}

	return out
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
