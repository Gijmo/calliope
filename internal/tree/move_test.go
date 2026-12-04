package tree

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

type world struct {
	*rig
	from, to string
	src, dst []Slot
}

func newWorld(t *testing.T, srcPositions, dstPositions []string) world {
	r := newRig(t)
	w := world{rig: r, from: r.note("src"), to: r.note("dst")}
	r.seed(w.from, "s", srcPositions...)
	r.seed(w.to, "d", dstPositions...)
	w.src, w.dst = r.tree(w.from), r.tree(w.to)
	return w
}

func (w world) slots(xs []Slot) []string { return slotTokens(xs) }

func (w world) dump(c string) []string {
	out := []string{}
	for _, b := range w.read(c, ReadOpts{}).Blocks {
		out = append(out, deref(b.Text)+"@"+b.Position)
	}
	return out
}

func (w world) move(args MoveArgs, tenant ...string) (MoveResult, error) {
	tn := ""
	if len(tenant) > 0 {
		tn = tenant[0]
	}
	args.From, args.To = w.from, w.to
	return MoveBlocks(bg, w.facet, args, tn)
}

func moveRefusal(t *testing.T, err error, code, msg string) {
	t.Helper()
	var me *MoveBlocksError
	if !errors.As(err, &me) || me.Code != code || me.Msg != msg {
		t.Fatalf("err = %v, want a %s refusal %q", err, code, msg)
	}
}

func TestMoveBlocksRefusalsSayExactlyWhatIsWrong(t *testing.T) {
	w := newWorld(t, []string{"01", "02"}, []string{"03"})
	a := w.slots(w.src)[0]
	admits := len(w.dial.Admits)
	_, err := w.move(MoveArgs{})
	moveRefusal(t, err, CodeBadArgs, "move_blocks: slots is empty")
	_, err = w.move(MoveArgs{Slots: []string{a, a}})
	moveRefusal(t, err, CodeBadArgs, "move_blocks: slots repeats a slot")
	_, err = MoveBlocks(bg, w.facet, MoveArgs{From: w.from, To: w.from, Slots: []string{a}}, "")
	moveRefusal(t, err, CodeBadArgs, "move_blocks: from and to are the same container (use reorder)")
	_, err = w.move(MoveArgs{Slots: []string{a}, Position: "middle"})
	moveRefusal(t, err, CodeBadArgs, `move_blocks: position is "end", "start" or a 64-hex slot to land after`)
	ghost := strings.Repeat("c", 64)
	_, err = w.move(MoveArgs{Slots: []string{a}, Position: ghost})
	moveRefusal(t, err, CodeNotFound, "move_blocks: "+ghost+" is not a member of "+w.to)
	if len(w.dial.Admits) != admits {
		t.Fatal("a refusal admitted")
	}
}

func TestMoveBlocksListsEverySlotTheSourceDoesNotHoldInTheOrderAsked(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03", "04"})
	d := w.slots(w.dst)
	_, err := w.move(MoveArgs{Slots: []string{d[1], d[0]}})
	moveRefusal(t, err, CodeNotFound, "move_blocks: "+d[1]+", "+d[0]+" is not a member of "+w.from+"; nothing was moved")
}

func TestMoveBlocksRefusesASlotTheDestinationAlreadyHolds(t *testing.T) {
	w := newWorld(t, []string{"01", "02"}, []string{"03"})
	a := w.slots(w.src)[0]
	admit(t, w.dial, []chaosdial.Op{chaosdial.OpAdd(w.to, PredMember, chaosdial.Node(a))}, "notes")
	admits := len(w.dial.Admits)
	_, err := w.move(MoveArgs{Slots: []string{a}})
	moveRefusal(t, err, CodeBadArgs, "move_blocks: a named slot is already a member of "+w.to)
	if len(w.dial.Admits) != admits {
		t.Fatal("a refusal admitted")
	}
}

func TestMoveBlocksRefusesAnAnchorWithNoRoomAfterItNamingBothPositions(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"05", "06"})
	d := w.slots(w.dst)
	admit(t, w.dial, RepositionOps(d[1], "06", "05"), "notes")
	admits := len(w.dial.Admits)
	_, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: d[0]})
	moveRefusal(t, err, CodeBadArgs, "move_blocks: "+w.to+" has no room between positions 05 and 05")
	if len(w.dial.Admits) != admits {
		t.Fatal("a refusal admitted")
	}
}

func TestTheCrossTenantFenceRefusesASourceHomedInAnotherTenantsGraph(t *testing.T) {
	w := newWorld(t, []string{"01", "02"}, []string{"03"})
	a := w.slots(w.src)[0]
	_, err := w.move(MoveArgs{Slots: []string{a}}, "threads")
	moveRefusal(t, err, CodeNotFound, "move_blocks: source "+w.from+" holds "+sorted(w.slots(w.src))[0]+" in another tenant's graph (not threads); cross-tenant moves are refused")
	eq(t, w.dial.lastScope(t), "notes", "scope of the last admit")
}

func edgeIn(subject, predicate, value, graph string) chaosdial.PlacedEdge {
	return chaosdial.PlacedEdge{Subject: subject, Predicate: predicate, Value: value, IsNode: true, Domain: chaosdial.DomainNode, Graph: graph}
}

func TestTheFenceRefusesADestinationHomedElsewhereAndSaysDestination(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03"})
	d := w.slots(w.dst)[0]
	w.dial.placedSet = true
	w.dial.placed = []chaosdial.PlacedEdge{edgeIn(w.to, PredMember, d, chaosdial.ScopeHash("elsewhere"))}
	_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	moveRefusal(t, err, CodeNotFound, "move_blocks: destination "+w.to+" holds "+d+" in another tenant's graph (not notes); cross-tenant moves are refused")
}

func TestTheFenceLetsThroughEdgesThatAreNotForeignTreeMembershipOfTheHeldSet(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03"})
	a, d := w.slots(w.src)[0], w.slots(w.dst)[0]
	foreign := chaosdial.ScopeHash("elsewhere")
	w.dial.placedSet = true
	w.dial.placed = []chaosdial.PlacedEdge{
		edgeIn(w.from, "tree_ref", a, foreign),
		edgeIn(w.to, "tree_ref", d, foreign),
		edgeIn(w.from, PredMember, strings.Repeat("e", 64), foreign),
		edgeIn(w.to, PredMember, strings.Repeat("f", 64), foreign),
		edgeIn(w.from, PredMember, a, ""),
		edgeIn(w.to, PredMember, d, chaosdial.ScopeHash("notes")),
	}
	res, err := w.move(MoveArgs{Slots: []string{a}})
	noErr(t, err)
	eq(t, res.Moved[0].Slot, a, "moved")
}

func TestTheFenceTakesAScopeGivenAsATokenAsItsOwnHomeGraph(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03"})
	a := w.slots(w.src)[0]
	token := strings.Repeat("9", 64)
	w.dial.placedSet = true
	w.dial.placed = []chaosdial.PlacedEdge{edgeIn(w.from, PredMember, a, token)}
	w.facet.Scope = func(string) string { return token }
	res, err := w.move(MoveArgs{Slots: []string{a}})
	noErr(t, err)
	eq(t, len(res.Moved), 1, "moved")
}

func TestMoveBlocksMovesOnADialThatCannotSayWhereEdgesLive(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03"})
	a := w.slots(w.src)[0]
	w.facet.Dial = plainDial{w.dial}
	res, err := w.move(MoveArgs{Slots: []string{a}})
	noErr(t, err)
	eq(t, res.Moved[0].Slot, a, "moved")
}

func TestEndMintsAboveTheLastKeyAndLeavesTheDestinationsKeysAlone(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03", "06"})
	res, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	noErr(t, err)
	eq(t, res.Moved, []Moved{{Slot: w.slots(w.src)[0], Position: "1"}}, "moved")
	eq(t, w.dump(w.to), []string{"d0@03", "d1@06", "s0@1"}, "destination")
}

func TestStartMintsBelowTheFirstKeyAndLeavesTheDestinationsKeysAlone(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03", "06"})
	_, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: MoveStart})
	noErr(t, err)
	eq(t, w.dump(w.to), []string{"s0@02", "d0@03", "d1@06"}, "destination")
}

func TestAnEmptyDestinationTakesTheCanonicalFirstKeyFromEitherEnd(t *testing.T) {
	for _, position := range []string{"end", "start"} {
		w := newWorld(t, []string{"01"}, nil)
		res, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: position})
		noErr(t, err)
		eq(t, res.Moved, []Moved{{Slot: w.slots(w.src)[0], Position: "5"}}, position)
	}
}

func TestAfterTheFirstMemberLandsBetweenItAndTheNext(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03", "06"})
	_, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: w.slots(w.dst)[0]})
	noErr(t, err)
	eq(t, w.dump(w.to), []string{"d0@03", "s0@04", "d1@06"}, "destination")
}

func TestAfterTheLastMemberLandsAboveIt(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03", "06"})
	_, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: w.slots(w.dst)[1]})
	noErr(t, err)
	eq(t, w.dump(w.to), []string{"d0@03", "d1@06", "s0@1"}, "destination")
}

func TestSeveralSlotsTakeAscendingKeysInsideTheGap(t *testing.T) {
	w := newWorld(t, []string{"01", "02"}, []string{"03", "06"})
	res, err := w.move(MoveArgs{Slots: w.slots(w.src), Position: w.slots(w.dst)[0]})
	noErr(t, err)
	eq(t, []string{res.Moved[0].Position, res.Moved[1].Position}, []string{"04", "05"}, "keys")
	eq(t, w.dump(w.to), []string{"d0@03", "s0@04", "s1@05", "d1@06"}, "destination")
}

func TestWhenNoKeyFitsTheDestinationIsRelaidInTheSameAdmit(t *testing.T) {
	cases := []struct {
		name     string
		dst      []string
		position func(w world) string
		moved    string
		dump     []string
	}{
		{"at the end", []string{"9998", "9999"}, func(world) string { return "" }, "03", []string{"d0@01", "d1@02", "s0@03"}},
		{"at the start", []string{"0", "1"}, func(world) string { return MoveStart }, "01", []string{"s0@01", "d0@02", "d1@03"}},
		{"after an anchor in the middle", []string{"5555", "5556", "5557"}, func(w world) string { return w.slots(w.dst)[1] }, "03", []string{"d0@01", "d1@02", "s0@03", "d2@04"}},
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
	w := newWorld(t, []string{"01"}, []string{"01", "9999"})
	_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	noErr(t, err)
	d := w.slots(w.dst)
	touched := map[string]int{}
	for _, o := range w.dial.lastOps() {
		touched[o["from_id"].(string)]++
	}
	if touched[d[0]] != 0 || touched[d[1]] != 2 {
		t.Fatalf("ops per slot = %v", touched)
	}
	eq(t, w.dump(w.to), []string{"d0@01", "d1@02", "s0@03"}, "destination")
}

func TestTheMoveBatchIsExactlyTheReHomeAndReKeyOpsGuardedByWhatWasRead(t *testing.T) {
	w := newWorld(t, []string{"01", "02"}, []string{"03"})
	s := w.slots(w.src)
	_, err := w.move(MoveArgs{Slots: []string{s[0]}})
	noErr(t, err)
	eq(t, w.dial.lastScope(t), "notes", "scope")
	eq(t, len(w.dial.lastOps()), 4, "ops")
	eq(t, w.dial.lastExpects(), []chaosdial.Expect{
		{S: w.from, Predicate: PredMember, Held: []chaosdial.Held{chaosdial.HeldNode(s[0]), chaosdial.HeldNode(s[1])}},
		heldLiteralExpect(s[0], PredPosition, "01"),
		{S: w.to, Predicate: PredMember, Held: []chaosdial.Held{chaosdial.HeldNode(w.slots(w.dst)[0])}},
	}, "guard")
}

func TestAPopulatedDestinationIsGuardedALateWriteThereIsAConflict(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03"})
	w.dial.admit = func(ctx context.Context, ops []chaosdial.Op, scope string, expect []chaosdial.Expect) (chaosdial.AdmitResult, error) {
		w.dial.admit = nil
		w.write(w.to, []Op{add("late", "09")})
		return w.dial.realAdmit(ctx, ops, scope, expect)
	}
	_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	asCode(t, err, chaosdial.CodeConflict)
	eq(t, w.dump(w.from), []string{"s0@01"}, "source")
}

func TestASourceThatChangedAfterItWasReadIsAConflict(t *testing.T) {
	w := newWorld(t, []string{"01", "02", "03", "04"}, []string{"03", "06"})
	w.dial.admit = func(ctx context.Context, ops []chaosdial.Op, scope string, expect []chaosdial.Expect) (chaosdial.AdmitResult, error) {
		w.dial.admit = nil
		w.write(w.from, []Op{add("late", "09")}, "")
		return w.dial.realAdmit(ctx, ops, scope, expect)
	}
	_, err := w.move(MoveArgs{Slots: []string{w.slots(w.src)[0]}})
	asCode(t, err, chaosdial.CodeConflict)
	eq(t, w.dump(w.to), []string{"d0@03", "d1@06"}, "destination")
}

func TestAnEmptyDestinationIsNotGuarded(t *testing.T) {
	w := newWorld(t, []string{"01"}, nil)
	_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	noErr(t, err)
	guard := []string{}
	for _, g := range w.dial.lastExpects() {
		guard = append(guard, g.S)
	}
	eq(t, guard, []string{w.from, w.slots(w.src)[0]}, "guard")
}

func TestARebalanceGuardsEachMemberItReKeysByTheKeyItHeld(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"9998", "9999"})
	d := w.slots(w.dst)
	_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	noErr(t, err)
	eq(t, w.dial.lastExpects()[:2], []chaosdial.Expect{
		heldLiteralExpect(d[0], PredPosition, "9998"),
		heldLiteralExpect(d[1], PredPosition, "9999"),
	}, "guard")
}

func TestAConflictIsRewrappedWithTheRetryAdviceAndTheOriginalDetail(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03"})
	w.dial.admit = func(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
		return chaosdial.AdmitResult{}, &chaosdial.Error{Code: chaosdial.CodeConflict, Msg: "boom"}
	}
	_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	ce := asCode(t, err, chaosdial.CodeConflict)
	eq(t, ce.Msg, "move_blocks: conflict — the source, the destination or a moved slot changed after it was read; re-read both containers and retry. Nothing was moved. [boom]", "message")
}

func TestEveryOtherMoveFailurePassesThroughUntouched(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03"})
	for _, fail := range []error{&chaosdial.Error{Code: chaosdial.CodeWireError, Msg: "down"}, errors.New("bare")} {
		w.dial.admit = func(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
			return chaosdial.AdmitResult{}, fail
		}
		if _, err := w.move(MoveArgs{Slots: w.slots(w.src)}); err != fail {
			t.Fatalf("err = %v, want %v itself", err, fail)
		}
	}
}

func TestAGateRefusalSurfacesWithItsViolations(t *testing.T) {
	w := newWorld(t, []string{"01"}, []string{"03"})
	w.dial.RefuseAll([]any{map[string]any{"rule": "no"}})
	_, err := w.move(MoveArgs{Slots: w.slots(w.src)})
	ce := asCode(t, err, chaosdial.CodeAdmitRefused)
	eq(t, ce.Msg, "move_blocks: the gate refused the batch; nothing moved", "message")
	eq(t, ce.Violations, []any{map[string]any{"rule": "no"}}, "violations")
}

func TestTheMoveAnswersTheTransactionWhenTheGateNamesOneAndNoneWhenItDoesNot(t *testing.T) {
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
	r := newRig(t)
	from, to := r.note("from", "threads"), r.note("to", "threads")
	r.write(from, []Op{addFacts("f0", "01", lit("authorKind", "ai"))}, "threads")
	slot := r.tree(from)[0]
	_, err := MoveBlocks(bg, r.facet, MoveArgs{From: from, To: to, Slots: []string{slot.Slot}}, "threads")
	noErr(t, err)
	var moved Block
	for _, b := range r.read(to, ReadOpts{Facts: true}).Blocks {
		if b.Slot == slot.Slot {
			moved = b
		}
	}
	eq(t, deref(moved.BlobID), blobOf(t, slot), "blob")
	eq(t, moved.Facts, []BlockFact{{Predicate: "authorKind", Form: "literal", Value: "ai"}}, "facts")
}

func TestMoveBlocksMovesSlotsContiguousInOriginalRelativeOrderToTheEnd(t *testing.T) {
	r := newRig(t)
	from, to := r.note("from", "threads"), r.note("to", "threads")
	r.write(from, []Op{add("f0", "01"), add("f1", "02"), add("f2", "03"), add("f3", "04")}, "threads")
	r.write(to, []Op{add("t0", "03"), add("t1", "06")}, "threads")
	src := r.tree(from)
	_, err := MoveBlocks(bg, r.facet, MoveArgs{From: from, To: to, Slots: []string{src[2].Slot, src[0].Slot}}, "threads")
	noErr(t, err)
	eq(t, texts(r.read(to, ReadOpts{}).Blocks), []string{"t0", "t1", "f0", "f2"}, "destination")
	eq(t, texts(r.read(from, ReadOpts{}).Blocks), []string{"f1", "f3"}, "source")
}

func TestMoveBlocksMovesToTheStartAndAfterANamedSlot(t *testing.T) {
	r := newRig(t)
	from, to := r.note("from", "threads"), r.note("to", "threads")
	r.write(from, []Op{add("f0", "01"), add("f1", "02"), add("f2", "03"), add("f3", "04")}, "threads")
	r.write(to, []Op{add("t0", "03"), add("t1", "06")}, "threads")
	src, dst := r.tree(from), r.tree(to)
	_, err := MoveBlocks(bg, r.facet, MoveArgs{From: from, To: to, Slots: []string{src[1].Slot}, Position: MoveStart}, "threads")
	noErr(t, err)
	_, err = MoveBlocks(bg, r.facet, MoveArgs{From: from, To: to, Slots: []string{src[0].Slot, src[3].Slot}, Position: dst[0].Slot}, "threads")
	noErr(t, err)
	eq(t, texts(r.read(to, ReadOpts{}).Blocks), []string{"f1", "t0", "f0", "f3", "t1"}, "destination")
	eq(t, texts(r.read(from, ReadOpts{}).Blocks), []string{"f2"}, "source")
}

func TestHistoryReachesAMovedSlotFromBothContainers(t *testing.T) {
	r := newRig(t)
	from, to := r.note("from", "threads"), r.note("to", "threads")
	r.write(from, []Op{add("f0", "01"), add("f1", "02")}, "threads")
	r.write(to, []Op{add("t0", "03")}, "threads")
	a := r.tree(from)[0]
	moved, err := MoveBlocks(bg, r.facet, MoveArgs{From: from, To: to, Slots: []string{a.Slot}}, "threads")
	noErr(t, err)
	r.write(to, []Op{update(a.Slot, blobOf(t, a), "f0 revised")}, "threads")
	txs := func(c string) []int64 {
		h, err := ContainerHistory(bg, r.facet, c)
		noErr(t, err)
		out := []int64{}
		for _, e := range h {
			out = append(out, e.Tx)
		}
		return out
	}
	inFrom, inTo := txs(from), txs(to)
	edit := inTo[len(inTo)-1]
	has := func(xs []int64, x int64) bool {
		for _, v := range xs {
			if v == x {
				return true
			}
		}
		return false
	}
	if inFrom[0] >= *moved.Tx || !has(inFrom, *moved.Tx) || !has(inTo, *moved.Tx) || !has(inFrom, edit) {
		t.Fatalf("from %v to %v moved %d edit %d", inFrom, inTo, *moved.Tx, edit)
	}
}
