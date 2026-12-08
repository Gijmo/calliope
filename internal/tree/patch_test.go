package tree

import (
	"errors"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

const (
	slotOne   = "1111111111111111111111111111111111111111111111111111111111111111"
	slotTwo   = "2222222222222222222222222222222222222222222222222222222222222222"
	slotThree = "3333333333333333333333333333333333333333333333333333333333333333"
)

func blk(slot string, text *string, blobID string) Block {
	b := Block{Slot: slot, Position: "a" + slot[:1], Text: text, Dangling: text == nil}
	if text != nil {
		b.BlobID = new(blobID)
	}

	return b
}

func pblocks() []Block {
	return []Block{
		blk(slotOne, new("one #a\ntwo #a"), "b-"+slotOne),
		blk(slotTwo, new("three #a"), "b-"+slotTwo),
		blk(slotThree, nil, ""),
	}
}

func mustPlan(t *testing.T, blocks []Block, slot string, rs []Replacement) PatchPlan {
	t.Helper()
	plan, refusal := PlanPatch(blocks, slot, rs)
	if refusal != nil {
		t.Fatalf("refused: %v", refusal)
	}

	return plan
}

func TestCountLiteralCountsNonOverlappingOccurrencesLeftToRight(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text, find string
		want       int
	}{{"aaaa", "aa", 2}, {"a.b.c", ".", 2}, {"no hit", "x", 0}, {"Case case", "case", 1}} {
		eq(t, CountLiteral(c.text, c.find), c.want, c.text)
	}
}

func TestPlanPatchSumsCountsOverEveryBlockSkippingDanglingOnes(t *testing.T) {
	t.Parallel()
	plan := mustPlan(t, pblocks(), "", []Replacement{{Find: "#a", Replace: "`#a`", ExpectedCount: 3}})
	eq(t, plan.Counts, []PatchCount{{Expected: 3, Found: 3}}, "counts")
	eq(t, plan.Changed, []PatchChange{
		{Slot: slotOne, BlobID: "b-" + slotOne, Text: "one `#a`\ntwo `#a`", From: "one #a\ntwo #a"},
		{Slot: slotTwo, BlobID: "b-" + slotTwo, Text: "three `#a`", From: "three #a"},
	}, "changed")
}

func TestPlanPatchTargetsOneSlotWhenNamed(t *testing.T) {
	t.Parallel()
	plan := mustPlan(t, pblocks(), slotTwo, []Replacement{{Find: "#a", Replace: "#b", ExpectedCount: 1}})
	eq(t, len(plan.Changed), 1, "changed")
	eq(t, plan.Changed[0].Slot, slotTwo, "slot")
}

func TestPlanPatchRunsReplacementsInOrderEachOnTheTextTheEarlierOnesLeft(t *testing.T) {
	t.Parallel()
	plan := mustPlan(t, []Block{blk(slotOne, new("x"), "b")}, "", []Replacement{
		{Find: "x", Replace: "yy", ExpectedCount: 1},
		{Find: "y", Replace: "z", ExpectedCount: 2},
	})
	eq(t, plan.Changed[0].Text, "zz", "text")
	eq(t, plan.Counts, []PatchCount{{1, 1}, {2, 2}}, "counts")
}

func TestPlanPatchRefusesTheWholeBatchOnAnyCountMissWithEveryTally(t *testing.T) {
	t.Parallel()
	_, refusal := PlanPatch(pblocks(), "", []Replacement{
		{Find: testOne, Replace: "1", ExpectedCount: 1},
		{Find: "#a", Replace: "#b", ExpectedCount: 2},
		{Find: "absent", Replace: "", ExpectedCount: 1},
	})
	eq(t, refusal, &PatchError{
		Code:   PatchCountMismatchCode,
		Detail: "replacement 1: expected 2, found 3; replacement 2: expected 1, found 0",
		Counts: []PatchCount{{1, 1}, {2, 3}, {1, 0}},
	}, "refusal")
}

func TestPlanPatchAnExpectedCountOfZeroAssertsAbsenceAndAnIdentityChangesNothing(t *testing.T) {
	t.Parallel()
	eq(
		t,
		len(mustPlan(t, pblocks(), "", []Replacement{{Find: "absent", Replace: "x", ExpectedCount: 0}}).Changed),
		0,
		"absence",
	)
	eq(
		t,
		len(mustPlan(t, pblocks(), "", []Replacement{{Find: testOne, Replace: testOne, ExpectedCount: 1}}).Changed),
		0,
		"identity",
	)
}

func TestPlanPatchABlockWhoseBlobTheStoreLacksIsDanglingInBothModes(t *testing.T) {
	t.Parallel()
	gone := Block{Slot: slotThree, Position: "a3", BlobID: new("b-gone"), Dangling: true}
	r := []Replacement{{Find: "#a", Replace: "#b", ExpectedCount: 3}}
	all := mustPlan(t, []Block{pblocks()[0], pblocks()[1], gone}, "", r)
	eq(t, []string{all.Changed[0].Slot, all.Changed[1].Slot}, []string{slotOne, slotTwo}, "targets")
	_, refusal := PlanPatch([]Block{gone}, slotThree, r)
	eq(t, refusal.Code, PatchDanglingSlotCode, "code")
}

func TestPlanPatchABlockWithTextButNoBlobIDIsNotATarget(t *testing.T) {
	t.Parallel()
	odd := Block{Slot: slotThree, Position: "a3", Text: new("#a")}
	r := []Replacement{{Find: "#a", Replace: "#b", ExpectedCount: 3}}
	all := mustPlan(t, []Block{pblocks()[0], pblocks()[1], odd}, "", r)
	eq(t, len(all.Changed), 2, "targets")
	_, refusal := PlanPatch([]Block{odd}, slotThree, r)
	eq(t, refusal.Code, PatchDanglingSlotCode, "code")
}

func TestPlanPatchRefusesAnEmptyFindAnEmptyContainerAnUnknownSlotAndADanglingSlot(t *testing.T) {
	t.Parallel()
	replacement := []Replacement{{Find: "a", Replace: "b", ExpectedCount: 0}}
	_, refusal := PlanPatch(pblocks(), "", []Replacement{{Find: "a", Replace: "b"}, {Find: "", Replace: "b"}})
	eq(t, refusal, &PatchError{Code: PatchBadArgsCode, Detail: "replacement 1 has an empty find"}, "empty find")
	_, refusal = PlanPatch(nil, "", replacement)
	eq(t, refusal, &PatchError{Code: PatchEmptyContainerCode, Detail: "the container has no blocks"}, "empty container")
	f := strings.Repeat("f", 64)
	_, refusal = PlanPatch(pblocks(), f, replacement)
	eq(t, refusal, &PatchError{Code: PatchBadArgsCode, Detail: f + " is not in the container"}, "unknown slot")
	_, refusal = PlanPatch(pblocks(), slotThree, replacement)
	eq(
		t,
		refusal,
		&PatchError{Code: PatchDanglingSlotCode, Detail: slotThree + " names an absent blob; there is no text to patch"},
		"dangling slot",
	)
	eq(t, refusal.Error(), "dangling_slot: "+slotThree+" names an absent blob; there is no text to patch", "error text")
}

func seededPlan(t *testing.T) (*rig, string) {
	t.Helper()
	r := newRig(t)
	doc := r.note("plan")
	r.write(doc, []Op{add("alpha ⬜ one\nalpha ⬜ two", "a0"), add("beta ⬜ three", "a1")})

	return r, doc
}

func TestPatchContainerLandsEveryChangedBlockInOneAdmitAndReturnsItsTx(t *testing.T) {
	t.Parallel()
	rig, doc := seededPlan(t)
	before := len(rig.dial.Admits)
	res, err := PatchContainer(
		bg(),
		rig.facet,
		PatchInput{Container: doc, Replacements: []Replacement{{Find: "⬜", Replace: "- [ ]", ExpectedCount: 3}}},
		"",
	)
	noErr(t, err)
	tree := rig.read(doc, ReadOpts{})
	slots := []string{tree.Blocks[0].Slot, tree.Blocks[1].Slot}
	if len(rig.dial.Admits) != before+1 || res.Noop || res.Tx == nil {
		t.Fatalf("res = %+v", res)
	}
	eq(t, res.SlotsChanged, slots, "slots changed")
	eq(t, res.Counts, []PatchCount{{3, 3}}, "counts")
	eq(t, rig.dial.lastScope(t), testNotes, "scope")
	eq(t, texts(tree.Blocks), []string{"alpha - [ ] one\nalpha - [ ] two", "beta - [ ] three"}, "texts")
}

func TestAPatchWhoseGateAnswersNoTxYieldsAResultWithoutOne(t *testing.T) {
	t.Parallel()
	r, doc := seededPlan(t)
	r.dial.admit = withoutTx(r.dial.realAdmit)
	res, err := PatchContainer(
		bg(),
		r.facet,
		PatchInput{Container: doc, Replacements: []Replacement{{Find: "beta", Replace: "gamma", ExpectedCount: 1}}},
		"",
	)
	noErr(t, err)
	if res.Tx != nil || res.Noop {
		t.Fatalf("res = %+v", res)
	}
}

func TestACountMissWritesNothingNoBlobNoAdmit(t *testing.T) {
	t.Parallel()
	rig, doc := seededPlan(t)
	admits, size := len(rig.dial.Admits), rig.blobs.Size()
	_, err := PatchContainer(
		bg(),
		rig.facet,
		PatchInput{Container: doc, Replacements: []Replacement{{Find: "⬜", Replace: "- [ ]", ExpectedCount: 2}}},
		"",
	)
	var pe *PatchError
	if !errors.As(err, &pe) || pe.Code != PatchCountMismatchCode || len(rig.dial.Admits) != admits ||
		rig.blobs.Size() != size {
		t.Fatalf("err = %v", err)
	}
}

func TestABatchThatChangesNothingIsANoopWithoutATransaction(t *testing.T) {
	t.Parallel()
	rig, doc := seededPlan(t)
	admits := len(rig.dial.Admits)
	res, err := PatchContainer(
		bg(),
		rig.facet,
		PatchInput{Container: doc, Replacements: []Replacement{{Find: "zzz", Replace: "y", ExpectedCount: 0}}},
		"",
	)
	noErr(t, err)
	eq(t, res, PatchResult{Container: doc, Noop: true, Counts: []PatchCount{{0, 0}}, SlotsChanged: []string{}}, "result")
	eq(t, len(rig.dial.Admits), admits, "admits")
}

func TestAPatchedGateRefusalSurfacesItsCodeAndViolations(t *testing.T) {
	t.Parallel()
	r, doc := seededPlan(t)
	r.dial.RefuseAll([]any{"no"})
	_, err := PatchContainer(
		bg(),
		r.facet,
		PatchInput{Container: doc, Replacements: []Replacement{{Find: "beta", Replace: "gamma", ExpectedCount: 1}}},
		"",
	)
	ce := asCode(t, err, chaosdial.CodeAdmitRefused)
	eq(t, ce.Violations, []any{"no"}, "violations")
}

func TestAPatchOfOneSlotLeavesTheOthersAlone(t *testing.T) {
	t.Parallel()
	rig, doc := seededPlan(t)
	second := rig.tree(doc)[1]
	_, err := PatchContainer(
		bg(),
		rig.facet,
		PatchInput{
			Container:    doc,
			Slot:         second.Slot,
			Replacements: []Replacement{{Find: "⬜", Replace: "-", ExpectedCount: 1}},
		},
		"",
	)
	noErr(t, err)
	eq(t, texts(rig.read(doc, ReadOpts{}).Blocks), []string{"alpha ⬜ one\nalpha ⬜ two", "beta - three"}, "texts")
}
