package tree

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

type moveWorld struct {
	*rig

	from, to string
	src, dst []Slot
}

func newWorld(t *testing.T, srcPositions, dstPositions []string) moveWorld {
	t.Helper()
	r := newRig(t)
	w := moveWorld{rig: r, from: r.note("src"), to: r.note("dst")}
	r.seed(w.from, "s", srcPositions...)
	r.seed(w.to, "d", dstPositions...)
	w.src, w.dst = r.tree(w.from), r.tree(w.to)

	return w
}

func (w moveWorld) slots(xs []Slot) []string { return slotTokens(xs) }

func (w moveWorld) dump(c string) []string {
	blocks := w.read(c, ReadOpts{}).Blocks
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, deref(b.Text)+"@"+b.Position)
	}

	return out
}

func (w moveWorld) move(args MoveArgs, tenant ...string) (MoveResult, error) {
	tenantName := ""
	if len(tenant) > 0 {
		tenantName = tenant[0]
	}
	args.From, args.To = w.from, w.to

	return MoveBlocks(bg(), w.facet, args, tenantName)
}

func moveRefusal(t *testing.T, err error, code, msg string) {
	t.Helper()
	var me *MoveBlocksError
	if !errors.As(err, &me) || me.Code != code || me.Msg != msg {
		t.Fatalf("err = %v, want a %s refusal %q", err, code, msg)
	}
}

func TestMoveBlocksRefusalsSayExactlyWhatIsWrong(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01", "02"}, []string{"03"})
	arg := world.slots(world.src)[0]
	admits := len(world.dial.Admits)
	_, err := world.move(MoveArgs{})
	moveRefusal(t, err, CodeBadArgs, "move_blocks: slots is empty")
	_, err = world.move(MoveArgs{Slots: []string{arg, arg}})
	moveRefusal(t, err, CodeBadArgs, "move_blocks: slots repeats a slot")
	_, err = MoveBlocks(bg(), world.facet, MoveArgs{From: world.from, To: world.from, Slots: []string{arg}}, "")
	moveRefusal(t, err, CodeBadArgs, "move_blocks: from and to are the same container (use reorder)")
	_, err = world.move(MoveArgs{Slots: []string{arg}, Position: "middle"})
	moveRefusal(t, err, CodeBadArgs, `move_blocks: position is "end", "start" or a 64-hex slot to land after`)
	ghost := strings.Repeat("c", 64)
	_, err = world.move(MoveArgs{Slots: []string{arg}, Position: ghost})
	moveRefusal(t, err, CodeNotFound, "move_blocks: "+ghost+" is not a member of "+world.to)
	if len(world.dial.Admits) != admits {
		t.Fatal("a refusal admitted")
	}
}

func TestMoveBlocksListsEverySlotTheSourceDoesNotHoldInTheOrderAsked(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"03", "04"})
	d := w.slots(w.dst)
	_, err := w.move(MoveArgs{Slots: []string{d[1], d[0]}})
	moveRefusal(t, err, CodeNotFound, "move_blocks: "+d[1]+", "+d[0]+" is not a member of "+w.from+"; nothing was moved")
}

func TestMoveBlocksRefusesASlotTheDestinationAlreadyHolds(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01", "02"}, []string{"03"})
	a := world.slots(world.src)[0]
	admit(t, world.dial, []chaosdial.Op{chaosdial.OpAdd(world.to, PredMember, chaosdial.Node(a))}, testNotes)
	admits := len(world.dial.Admits)
	_, err := world.move(MoveArgs{Slots: []string{a}})
	moveRefusal(t, err, CodeBadArgs, "move_blocks: a named slot is already a member of "+world.to)
	if len(world.dial.Admits) != admits {
		t.Fatal("a refusal admitted")
	}
}

func TestMoveBlocksRefusesAnAnchorWithNoRoomAfterItNamingBothPositions(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01"}, []string{"05", "06"})
	d := world.slots(world.dst)
	admit(t, world.dial, RepositionOps(d[1], "06", "05"), testNotes)
	admits := len(world.dial.Admits)
	_, err := world.move(MoveArgs{Slots: world.slots(world.src), Position: d[0]})
	moveRefusal(t, err, CodeBadArgs, "move_blocks: "+world.to+" has no room between positions 05 and 05")
	if len(world.dial.Admits) != admits {
		t.Fatal("a refusal admitted")
	}
}

func TestTheCrossTenantFenceRefusesASourceHomedInAnotherTenantsGraph(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01", "02"}, []string{"03"})
	a := world.slots(world.src)[0]
	_, err := world.move(MoveArgs{Slots: []string{a}}, "threads")
	moveRefusal(
		t,
		err,
		CodeNotFound,
		"move_blocks: "+
			"source "+world.from+" holds "+sorted(world.slots(world.src))[0]+" in another tenant's graph (not threads); "+
			"cross-tenant "+
			"moves are refused",
	)
	eq(t, world.dial.lastScope(t), testNotes, "scope of the last admit")
}

func edgeIn(subject, predicate, value, graph string) chaosdial.PlacedEdge {
	return chaosdial.PlacedEdge{
		Subject:   subject,
		Predicate: predicate,
		Value:     value,
		IsNode:    true,
		Domain:    chaosdial.DomainNode,
		Graph:     graph,
	}
}

func TestTheFenceRefusesADestinationHomedElsewhereAndSaysDestination(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01"}, []string{"03"})
	data := world.slots(world.dst)[0]
	world.dial.placedSet = true
	world.dial.placed = []chaosdial.PlacedEdge{edgeIn(world.to, PredMember, data, chaosdial.ScopeHash("elsewhere"))}
	_, err := world.move(MoveArgs{Slots: world.slots(world.src)})
	moveRefusal(
		t,
		err,
		CodeNotFound,
		"move_blocks: "+
			"destination "+world.to+" holds "+data+" in another tenant's graph (not notes); cross-tenant moves are refused",
	)
}

func TestTheFenceLetsThroughEdgesThatAreNotForeignTreeMembershipOfTheHeldSet(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01"}, []string{"03"})
	arg, data := world.slots(world.src)[0], world.slots(world.dst)[0]
	foreign := chaosdial.ScopeHash("elsewhere")
	world.dial.placedSet = true
	world.dial.placed = []chaosdial.PlacedEdge{
		edgeIn(world.from, "tree_ref", arg, foreign),
		edgeIn(world.to, "tree_ref", data, foreign),
		edgeIn(world.from, PredMember, strings.Repeat("e", 64), foreign),
		edgeIn(world.to, PredMember, strings.Repeat("f", 64), foreign),
		edgeIn(world.from, PredMember, arg, ""),
		edgeIn(world.to, PredMember, data, chaosdial.ScopeHash(testNotes)),
	}
	res, err := world.move(MoveArgs{Slots: []string{arg}})
	noErr(t, err)
	eq(t, res.Moved[0].Slot, arg, "moved")
}

func TestTheFenceTakesAScopeGivenAsATokenAsItsOwnHomeGraph(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01"}, []string{"03"})
	a := world.slots(world.src)[0]
	token := strings.Repeat("9", 64)
	world.dial.placedSet = true
	world.dial.placed = []chaosdial.PlacedEdge{edgeIn(world.from, PredMember, a, token)}
	world.facet.Scope = func(string) string { return token }
	res, err := world.move(MoveArgs{Slots: []string{a}})
	noErr(t, err)
	eq(t, len(res.Moved), 1, "moved")
}

func TestMoveBlocksMovesOnADialThatCannotSayWhereEdgesLive(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"03"})
	a := w.slots(w.src)[0]
	w.facet.Dial = plainDial{w.dial}
	res, err := w.move(MoveArgs{Slots: []string{a}})
	noErr(t, err)
	eq(t, res.Moved[0].Slot, a, "moved")
}

func TestEndMintsAboveTheLastKeyAndLeavesTheDestinationsKeysAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"03", "06"})
	res, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	noErr(t, err)
	eq(t, res.Moved, []Moved{{Slot: w.slots(w.src)[0], Position: "1"}}, "moved")
	eq(t, w.dump(w.to), []string{testD003, testD106, "s0@1"}, "destination")
}

func TestStartMintsBelowTheFirstKeyAndLeavesTheDestinationsKeysAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"03", "06"})
	_, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: MoveStart})
	noErr(t, err)
	eq(t, w.dump(w.to), []string{"s0@02", testD003, testD106}, "destination")
}

func TestAnEmptyDestinationTakesTheCanonicalFirstKeyFromEitherEnd(t *testing.T) {
	t.Parallel()
	for _, position := range []string{"end", "start"} {
		w := newWorld(t, []string{"01"}, nil)
		res, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: position})
		noErr(t, err)
		eq(t, res.Moved, []Moved{{Slot: w.slots(w.src)[0], Position: "5"}}, position)
	}
}

func TestAfterTheFirstMemberLandsBetweenItAndTheNext(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"03", "06"})
	_, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: w.slots(w.dst)[0]})
	noErr(t, err)
	eq(t, w.dump(w.to), []string{testD003, "s0@04", testD106}, "destination")
}

func TestAfterTheLastMemberLandsAboveIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"03", "06"})
	_, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: w.slots(w.dst)[1]})
	noErr(t, err)
	eq(t, w.dump(w.to), []string{testD003, testD106, "s0@1"}, "destination")
}

func TestSeveralSlotsTakeAscendingKeysInsideTheGap(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01", "02"}, []string{"03", "06"})
	res, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: w.slots(w.dst)[0]})
	noErr(t, err)
	eq(t, []string{res.Moved[0].Position, res.Moved[1].Position}, []string{"04", "05"}, "keys")
	eq(t, w.dump(w.to), []string{testD003, "s0@04", "s1@05", testD106}, "destination")
}

func TestWhenNoKeyFitsTheDestinationIsRelaidInTheSameAdmit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		dst      []string
		position func(w moveWorld) string
		moved    string
		dump     []string
	}{
		{
			"at the end",
			[]string{"9998", "9999"},
			func(moveWorld) string { return "" },
			"03",
			[]string{testD001, testD102, testS003},
		},
		{
			"at the start",
			[]string{"0", "1"},
			func(moveWorld) string { return MoveStart },
			"01",
			[]string{"s0@01", "d0@02", "d1@03"},
		},
		{
			"after an anchor in the middle",
			[]string{"5555", "5556", "5557"},
			func(w moveWorld) string { return w.slots(w.dst)[1] },
			"03",
			[]string{testD001, testD102, testS003, "d2@04"},
		},
	}
	for _, c := range cases {
		w := newWorld(t, []string{"01"}, c.dst)
		res, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: c.position(w)})
		noErr(t, err)
		eq(t, res.Moved, []Moved{{Slot: w.slots(w.src)[0], Position: c.moved}}, c.name)
		eq(t, w.dump(w.to), c.dump, c.name)
	}
}

func TestARelaidMemberThatAlreadyHoldsItsNewKeyIsLeftOutOfTheBatch(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01"}, []string{"01", "9999"})
	_, err := world.move(MoveArgs{Slots: world.slots(world.src)})
	noErr(t, err)
	d := world.slots(world.dst)
	touched := map[string]int{}
	for _, o := range world.dial.lastOps() {
		touched[asserts.Str(t, o["from_id"])]++
	}
	if touched[d[0]] != 0 || touched[d[1]] != 2 {
		t.Fatalf("ops per slot = %v", touched)
	}
	eq(t, world.dump(world.to), []string{testD001, testD102, testS003}, "destination")
}

func TestTheMoveBatchIsExactlyTheReHomeAndReKeyOpsGuardedByWhatWasRead(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01", "02"}, []string{"03"})
	text := world.slots(world.src)
	_, err := world.move(MoveArgs{Slots: []string{text[0]}})
	noErr(t, err)
	eq(t, world.dial.lastScope(t), testNotes, "scope")
	eq(t, len(world.dial.lastOps()), 4, "ops")
	eq(t, world.dial.lastExpects(), []chaosdial.Expect{
		{
			S:         world.from,
			Predicate: PredMember,
			Held:      []chaosdial.Held{chaosdial.HeldNode(text[0]), chaosdial.HeldNode(text[1])},
		},
		heldLiteralExpect(text[0], "01"),
		{S: world.to, Predicate: PredMember, Held: []chaosdial.Held{chaosdial.HeldNode(world.slots(world.dst)[0])}},
	}, "guard")
}

func TestAPopulatedDestinationIsGuardedALateWriteThereIsAConflict(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01"}, []string{"03"})
	world.dial.admit = func(
		ctx context.Context,
		ops []chaosdial.Op,
		scope string,
		expect []chaosdial.Expect,
	) (chaosdial.AdmitResult, error) {
		world.dial.admit = nil
		world.writeCtx(ctx, world.to, []Op{add("late", "09")})

		return world.dial.realAdmit(ctx, ops, scope, expect)
	}
	_, err := world.move(MoveArgs{Slots: world.slots(world.src)})
	_ = asCode(t, err, chaosdial.CodeConflict)
	eq(t, world.dump(world.from), []string{"s0@01"}, "source")
}

func TestASourceThatChangedAfterItWasReadIsAConflict(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01", "02", "03", "04"}, []string{"03", "06"})
	world.dial.admit = func(
		ctx context.Context,
		ops []chaosdial.Op,
		scope string,
		expect []chaosdial.Expect,
	) (chaosdial.AdmitResult, error) {
		world.dial.admit = nil
		world.writeCtx(ctx, world.from, []Op{add("late", "09")}, "")

		return world.dial.realAdmit(ctx, ops, scope, expect)
	}
	_, err := world.move(MoveArgs{Slots: []string{world.slots(world.src)[0]}})
	_ = asCode(t, err, chaosdial.CodeConflict)
	eq(t, world.dump(world.to), []string{testD003, testD106}, "destination")
}

func TestAnEmptyDestinationIsNotGuarded(t *testing.T) {
	t.Parallel()
	world := newWorld(t, []string{"01"}, nil)
	_, err := world.move(MoveArgs{Slots: world.slots(world.src)})
	noErr(t, err)
	guard := make([]string, 0, len(world.dial.lastExpects()))
	for _, g := range world.dial.lastExpects() {
		guard = append(guard, g.S)
	}
	eq(t, guard, []string{world.from, world.slots(world.src)[0]}, "guard")
}

func TestARebalanceGuardsEachMemberItReKeysByTheKeyItHeld(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"9998", "9999"})
	d := w.slots(w.dst)
	_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	noErr(t, err)
	eq(t, w.dial.lastExpects()[:2], []chaosdial.Expect{
		heldLiteralExpect(d[0], "9998"),
		heldLiteralExpect(d[1], "9999"),
	}, "guard")
}

func TestAConflictIsRewrappedWithTheRetryAdviceAndTheOriginalDetail(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"03"})
	w.dial.admit = func(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
		return chaosdial.AdmitResult{}, &chaosdial.Error{Code: chaosdial.CodeConflict, Msg: "boom"}
	}
	_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	ce := asCode(t, err, chaosdial.CodeConflict)
	eq(
		t,
		ce.Msg,
		"move_blocks: conflict — the source, the destination or a moved slot changed after it was read; re-read both "+
			"containers and retry. Nothing was moved. [boom]",
		"message",
	)
}

func TestEveryOtherMoveFailurePassesThroughUntouched(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"03"})
	for _, fail := range []error{&chaosdial.Error{Code: chaosdial.CodeWireError, Msg: "down"}, errBare} {
		w.dial.admit = func(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
			return chaosdial.AdmitResult{}, fail
		}
		_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
		if !errors.Is(err, fail) {
			t.Fatalf("err = %v, want %v itself", err, fail)
		}
	}
}

func TestAGateRefusalSurfacesWithItsViolations(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"03"})
	w.dial.RefuseAll([]any{map[string]any{"rule": "no"}})
	_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	ce := asCode(t, err, chaosdial.CodeAdmitRefused)
	eq(t, ce.Msg, "move_blocks: the gate refused the batch; nothing moved", "message")
	eq(t, ce.Violations, []any{map[string]any{"rule": "no"}}, "violations")
}

func TestTheMoveAnswersTheTransactionWhenTheGateNamesOneAndNoneWhenItDoesNot(t *testing.T) {
	t.Parallel()
	w := newWorld(t, []string{"01"}, []string{"03"})
	res, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	noErr(t, err)
	if res.Tx == nil {
		t.Fatal("no tx")
	}
	w2 := newWorld(t, []string{"01"}, []string{"03"})
	w2.dial.admit = withoutTx(w2.dial.realAdmit)
	none, err := w2.move(MoveArgs{Slots: w2.slots(w2.src)})
	noErr(t, err)
	eq(t, none, MoveResult{Moved: []Moved{{Slot: w2.slots(w2.src)[0], Position: "1"}}}, "result")
}

func TestMoveBlocksKeepsSlotTokenBlobAndFacts(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	from, dest := rig.note("from", "threads"), rig.note("to", "threads")
	rig.write(from, []Op{addFacts("f0", "01", lit(authorkind, "ai"))}, "threads")
	slot := rig.tree(from)[0]
	_, err := MoveBlocks(bg(), rig.facet, MoveArgs{From: from, To: dest, Slots: []string{slot.Slot}}, "threads")
	noErr(t, err)
	var moved Block
	for _, b := range rig.read(dest, ReadOpts{Facts: true}).Blocks {
		if b.Slot == slot.Slot {
			moved = b
		}
	}
	eq(t, deref(moved.BlobID), blobOf(t, slot), "blob")
	eq(t, moved.Facts, []BlockFact{{Predicate: authorkind, Form: literal2, Value: "ai"}}, "facts")
}

func TestMoveBlocksMovesSlotsContiguousInOriginalRelativeOrderToTheEnd(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	from, target := rig.note("from", "threads"), rig.note("to", "threads")
	rig.write(from, []Op{add("f0", "01"), add("f1", "02"), add("f2", "03"), add("f3", "04")}, "threads")
	rig.write(target, []Op{add("t0", "03"), add("t1", "06")}, "threads")
	src := rig.tree(from)
	_, err := MoveBlocks(
		bg(),
		rig.facet,
		MoveArgs{From: from, To: target, Slots: []string{src[2].Slot, src[0].Slot}},
		"threads",
	)
	noErr(t, err)
	eq(t, texts(rig.read(target, ReadOpts{}).Blocks), []string{"t0", "t1", "f0", "f2"}, "destination")
	eq(t, texts(rig.read(from, ReadOpts{}).Blocks), []string{"f1", "f3"}, "source")
}

func TestMoveBlocksMovesToTheStartAndAfterANamedSlot(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	from, dest := rig.note("from", "threads"), rig.note("to", "threads")
	rig.write(from, []Op{add("f0", "01"), add("f1", "02"), add("f2", "03"), add("f3", "04")}, "threads")
	rig.write(dest, []Op{add("t0", "03"), add("t1", "06")}, "threads")
	src, dst := rig.tree(from), rig.tree(dest)
	_, err := MoveBlocks(
		bg(),
		rig.facet,
		MoveArgs{From: from, To: dest, Slots: []string{src[1].Slot}, Position: MoveStart},
		"threads",
	)
	noErr(t, err)
	_, err = MoveBlocks(
		bg(),
		rig.facet,
		MoveArgs{From: from, To: dest, Slots: []string{src[0].Slot, src[3].Slot}, Position: dst[0].Slot},
		"threads",
	)
	noErr(t, err)
	eq(t, texts(rig.read(dest, ReadOpts{}).Blocks), []string{"f1", "t0", "f0", "f3", "t1"}, "destination")
	eq(t, texts(rig.read(from, ReadOpts{}).Blocks), []string{"f2"}, "source")
}

func TestHistoryReachesAMovedSlotFromBothContainers(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	from, dest := rig.note("from", "threads"), rig.note("to", "threads")
	rig.write(from, []Op{add("f0", "01"), add("f1", "02")}, "threads")
	rig.write(dest, []Op{add("t0", "03")}, "threads")
	a := rig.tree(from)[0]
	moved, err := MoveBlocks(bg(), rig.facet, MoveArgs{From: from, To: dest, Slots: []string{a.Slot}}, "threads")
	noErr(t, err)
	rig.write(dest, []Op{update(a.Slot, blobOf(t, a), "f0 revised")}, "threads")
	txs := func(c string) []int64 {
		h, err := ContainerHistory(bg(), rig.facet, c)
		noErr(t, err)
		out := make([]int64, 0, len(h))
		for _, e := range h {
			out = append(out, e.Tx)
		}

		return out
	}
	inFrom, inTo := txs(from), txs(dest)
	edit := inTo[len(inTo)-1]
	has := slices.Contains[[]int64]
	if inFrom[0] >= *moved.Tx || !has(inFrom, *moved.Tx) || !has(inTo, *moved.Tx) || !has(inFrom, edit) {
		t.Fatalf("from %v to %v moved %d edit %d", inFrom, inTo, *moved.Tx, edit)
	}
}

const testD003 = "d0@03"

const testD106 = "d1@06"

const testD001 = "d0@01"

const testD102 = "d1@02"

const testS003 = "s0@03"

var errBare = errors.New("bare")
