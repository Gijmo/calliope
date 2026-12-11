package notes

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/stellar-core-go/converge"
)

func bNode() string {
	return hex64("a")
}

func bAdd(p, o string) FactOp         { return FactOp{Kind: "add", P: p, O: o} }
func bRetract(p, o string) FactOp     { return FactOp{Kind: "retract", P: p, O: o} }
func bNodeAdd(p, o string) FactOp     { return FactOp{Kind: "add", P: p, O: o, Node: true} }
func bNodeRetract(p, o string) FactOp { return FactOp{Kind: "retract", P: p, O: o, Node: true} }

func bObs(mutate func(*Observation)) Observation {
	observation := Observation{
		Name:          "n",
		Holders:       []string{},
		Scope:         scope,
		One:           &Attrs{},
		Held:          []HeldEdge{},
		LegacyOutcome: "created",
		LegacyOps:     []FactOp{},
	}
	if mutate != nil {
		mutate(&observation)
	}

	return observation
}

func bOne(pairs ...string) *Attrs {
	a := &Attrs{}
	for i := 0; i < len(pairs); i += 2 {
		a.Set(pairs[i], pairs[i+1])
	}

	return a
}

type bCoreOp struct {
	kind converge.OpKind
	p, o string
	node bool
}

func bReceipt(outcome converge.Outcome, verdict converge.FindingVerdict, ops ...bCoreOp) *converge.Receipt {
	r := &converge.Receipt{Outcome: outcome, Verdict: verdict, Author: "calliope"}
	for _, op := range ops {
		r.Ops = append(r.Ops, converge.Op{Kind: op.kind, S: "n", P: op.p, O: op.o, G: scope, Node: op.node})
	}

	return r
}

func TestFactOpsReducesEdgeOpsAndSkipsEveryOther(t *testing.T) {
	t.Parallel()
	got := FactOps([]chaosdial.Op{
		chaosdial.OpCreate(testNote, "n"),
		chaosdial.OpAdd("n", "a", chaosdial.Literal("v")),
		chaosdial.OpRemove("n", "b", chaosdial.Node(bNode()), ""),
		chaosdial.OpRemove("n", "c", chaosdial.Literal("old"), ""),
		{"op": addedge, "from_id": "n", "predicate": "d"},
		{"op": addedge, "from_id": "n"},
	})
	bEq(
		t,
		"ops",
		got,
		[]FactOp{bAdd("a", "v"), bNodeRetract("b", bNode()), bRetract("c", "old"), bAdd("d", ""), bAdd("", "")},
	)
}

func TestBuildQueryStatesOwnedSlotsWantedFactsAndOnlyOwnedHeld(t *testing.T) {
	t.Parallel()
	factsQuery := BuildQuery(bObs(func(observation *Observation) {
		observation.Holders = []string{bNode()}
		observation.One = bOne("a", "1")
		observation.Additive = []Attr{{"d", "x"}, {"d", "y"}, {"a", "z"}}
		observation.Held = []HeldEdge{
			{Predicate: "a", Value: "0"},
			{Predicate: "d", Value: "x", Graph: ""},
			{Predicate: "d", Value: bNode(), IsNode: true, Graph: chaosdial.GraphToken(scope)},
			{Predicate: "d", Value: "w", Graph: "elsewhere"},
			{Predicate: "unowned", Value: "q"},
		}
		observation.LegacyOutcome = updated2
	}))
	bEq(t, "author", factsQuery.Author, "calliope")
	bEq(t, "dry", factsQuery.Dry, false)
	bEq(t, "reach", factsQuery.Reach, converge.Reach{WriteGraph: scope, DrainGraphs: []string{}})
	bEq(t, "consent", factsQuery.Consent, converge.Consent(converge.ConsentOff))
	bEq(
		t,
		"subjects",
		factsQuery.Subjects,
		[]converge.Subject{{Key: "n", Holders: []string{bNode()}, HeldLabel: "n", WantedLabel: ""}},
	)
	bEq(t, "slots", factsQuery.Slots, []converge.Slot{
		{S: "n", P: "a", Mode: converge.SlotModeOne},
		{S: "n", P: "d", Mode: converge.SlotModeAddOnly},
	})
	bEq(t, "wanted", factsQuery.Wanted, []converge.Fact{
		{S: "n", P: "a", O: "1", G: scope}, {S: "n", P: "d", O: "x", G: scope},
		{S: "n", P: "d", O: "y", G: scope}, {S: "n", P: "a", O: "z", G: scope},
	})
	bEq(t, "held", factsQuery.Held, []converge.Fact{
		{S: "n", P: "a", O: "0", G: scope}, {S: "n", P: "d", O: "x", G: scope},
		{S: "n", P: "d", O: bNode(), G: scope, Node: true}, {S: "n", P: "d", O: "w", G: "elsewhere"},
	})
}

func TestBuildQueryForAMintNamesItsWantedLabelAndHoldsNothing(t *testing.T) {
	t.Parallel()
	q := BuildQuery(bObs(func(o *Observation) { o.One = bOne("a", "1") }))
	s := q.Subjects[0]
	bEq(t, "subject", [3]any{s.Key, s.HeldLabel, s.WantedLabel}, [3]any{"n", "", "n"})
	bEq(t, "holders", len(s.Holders), 0)
	bEq(t, "held", q.Held, []converge.Fact{})
}

func TestClassify(t *testing.T) {
	t.Parallel()
	created, updated := converge.Outcome(converge.OutcomeCreated), converge.Outcome(converge.OutcomeUpdated)
	unchanged := converge.Outcome(converge.OutcomeUnchanged)
	holds := converge.FindingVerdict(converge.FindingVerdictHolds)
	add, retract := converge.OpKind(converge.OpKindAdd), converge.OpKind(converge.OpKindRetract)
	relabel := converge.OpKind(converge.OpKindRelabel)
	withOps := func(ops ...FactOp) Observation {
		return bObs(func(o *Observation) { o.LegacyOps = ops })
	}

	bEq(t, "refusal", Classify(bObs(nil), nil, &converge.Refusal{Code: "conflict", Detail: "d"}), &Disagreement{
		Case: converge.CaseRefusal, Why: "core refused a write legacy made: conflict",
	})
	bEq(t, "verdict", Classify(
		bObs(nil),
		bReceipt(converge.OutcomeWouldChange, converge.FindingVerdictDrifted),
		nil,
	), &Disagreement{
		Case: converge.CaseOutcome, Why: "core's verdict is drifted, legacy wrote",
	})
	bEq(t, "agree, relabels ignored, retire-node counts as a retract", Classify(
		withOps(bAdd("a", "1"), bNodeRetract("b", bNode()), bRetract("c", "x")),
		bReceipt(created, holds,
			bCoreOp{retract, "b", bNode(), true}, bCoreOp{relabel, "zzz", "ignored", false},
			bCoreOp{add, "a", "1", false}, bCoreOp{converge.OpKindRetireNode, "c", "x", false}), nil), (*Disagreement)(nil))
	bEq(t, "ops", Classify(
		bObs(func(o *Observation) { o.LegacyOutcome, o.LegacyOps = updated2, []FactOp{bAdd("a", "secret")} }),
		bReceipt(updated, holds, bCoreOp{retract, "x", "secret2", false}), nil), &Disagreement{
		Case: converge.CaseOps, Why: "legacy updated, core updated; differing ops [add a, retract x]",
	})
	bEq(t, "outcome", Classify(
		bObs(func(o *Observation) { o.LegacyOutcome = unchanged2 }),
		bReceipt(updated, holds),
		nil,
	), &Disagreement{
		Case: converge.CaseOutcome, Why: "legacy unchanged, core updated; differing ops []",
	})
	bEq(
		t,
		"agree on unchanged",
		Classify(bObs(func(o *Observation) { o.LegacyOutcome = unchanged2 }), bReceipt(unchanged, holds), nil),
		(*Disagreement)(nil),
	)
}

func TestClassifyNamesTheDifferingOps(t *testing.T) {
	t.Parallel()
	created := converge.Outcome(converge.OutcomeCreated)
	holds := converge.FindingVerdict(converge.FindingVerdictHolds)
	add, retract := converge.OpKind(converge.OpKindAdd), converge.OpKind(converge.OpKindRetract)
	withOps := func(ops ...FactOp) Observation {
		return bObs(func(o *Observation) { o.LegacyOps = ops })
	}

	bEq(t, "predicate", Classify(
		withOps(bAdd("a", "1")),
		bReceipt(created, holds, bCoreOp{add, "b", "1", false}),
		nil,
	).Why,
		"legacy created, core created; differing ops [add a, add b]")
	bEq(
		t,
		"value",
		Classify(withOps(bAdd("a", "1")), bReceipt(created, holds, bCoreOp{add, "a", "2", false}), nil).Case,
		converge.CaseOps,
	)
	bEq(
		t,
		"multiplicity",
		Classify(withOps(bAdd("a", "1"), bAdd("a", "1")), bReceipt(created, holds, bCoreOp{add, "a", "1", false}), nil).Case,
		converge.CaseOps,
	)
	bEq(
		t,
		"node form",
		Classify(withOps(bNodeAdd("a", "1")), bReceipt(created, holds, bCoreOp{add, "a", "1", false}), nil).Case,
		converge.CaseOps,
	)
	bEq(
		t,
		"kind",
		Classify(withOps(bAdd("a", "1")), bReceipt(created, holds, bCoreOp{retract, "a", "1", false}), nil).Case,
		converge.CaseOps,
	)
}

func TestConvergeModeIsWitnessUnlessLegacy(t *testing.T) {
	t.Parallel()
	env := func(val string) func(string) string {
		return func(name string) string {
			if name != ConvergeModeEnv {
				t.Errorf("read %s", name)
			}

			return val
		}
	}
	bEq(t, "default", ConvergeMode(env("")), "witness")
	bEq(t, legacy, ConvergeMode(env(legacy)), legacy)
	bEq(t, "enforce", ConvergeMode(env("enforce")), "witness")
	bEq(t, "cases", ConvergeCases(), []string{"outcome", "ops", "refusal"})
}

func witnessEnv(string) string { return "witness" }

func bConverger(t *testing.T, core func() (*converge.Core, error)) (*Converger, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer

	return &Converger{core: core, log: slog.New(slog.NewTextHandler(&buf, nil))}, &buf
}

func ownCore(t *testing.T) func() (*converge.Core, error) {
	t.Helper()
	core, err := converge.NewCore(bg())
	asserts.NoErr(t, err)
	t.Cleanup(func() { core.Close(bg()) })

	return func() (*converge.Core, error) { return core, nil }
}

func TestObserveCountsEachRealDisagreementCaseAndLogsIt(t *testing.T) {
	t.Parallel()
	witness, logs := bConverger(t, ownCore(t))
	witness.Observe(bg(), bObs(func(o *Observation) {
		o.Holders = []string{bNode()}
		o.One = bOne(rawHash, "h2")
		o.Held = []HeldEdge{{Predicate: rawHash, Value: "h1"}}
		o.LegacyOutcome = unchanged2
	}), witnessEnv)
	witness.Observe(bg(), bObs(func(o *Observation) {
		o.One = bOne("a", "1")
		o.LegacyOps = []FactOp{bAdd("a", "1"), bAdd("extra", "x")}
	}), witnessEnv)
	witness.Observe(bg(), bObs(func(o *Observation) {
		o.Holders = []string{bNode(), hex64("b")}
		o.One = bOne("a", "1")
		o.LegacyOutcome = updated2
	}), witnessEnv)
	bEq(t, "metrics", witness.Metrics(), map[string]int64{
		"calliope_converge_core_calls_total": 3, "calliope_converge_core_faults_total": 0,
		"calliope_converge_core_disagreements_outcome_total": 1, "calliope_converge_core_disagreements_ops_total": 1,
		"calliope_converge_core_disagreements_refusal_total": 1, "calliope_converge_core_enforcing": 0,
	})
	text := logs.String()
	for _, want := range []string{
		"case=outcome", "legacy unchanged, core updated; differing ops [add raw_hash, retract raw_hash]",
		"case=ops", "legacy created, core created; differing ops [add extra]",
		"case=refusal", "core refused a write legacy made: ambiguous_identity",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("log lacks %q:\n%s", want, text)
		}
	}
}

func TestAFreshConvergerReadsEveryCounterAsZero(t *testing.T) {
	t.Parallel()
	witness, _ := bConverger(t, ownCore(t))
	witness.Observe(bg(), bObs(func(o *Observation) { o.LegacyOutcome = unchanged2 }), witnessEnv)
	bEq(t, "calls", witness.Metrics()["calliope_converge_core_calls_total"], int64(1))
	fresh, _ := bConverger(t, ownCore(t))
	for name, v := range fresh.Metrics() {
		if v != 0 {
			t.Errorf("%s = %d on a fresh converger", name, v)
		}
	}
}

func TestObserveInLegacyModeNeverCallsTheCore(t *testing.T) {
	t.Parallel()
	witness, _ := bConverger(t, func() (*converge.Core, error) { return nil, errNoCore })
	witness.Observe(bg(), bObs(nil), func(string) string { return legacy })
	bEq(t, "calls", witness.Metrics()["calliope_converge_core_calls_total"], int64(0))
}

func TestObserveCountsACoreThatCannotAnswerAsOneFault(t *testing.T) {
	t.Parallel()
	closed, err := converge.NewCore(bg())
	asserts.NoErr(t, err)
	closed.Close(bg())
	for _, source := range []func() (*converge.Core, error){
		func() (*converge.Core, error) { return nil, errNoCore },
		func() (*converge.Core, error) { return closed, nil },
		func() (*converge.Core, error) { return converge.NewCore(context.Background()) },
	} {
		witness, logs := bConverger(t, source)
		name := "n"
		_, err := source()
		if err == nil {
			name = "bad\xff"
		}
		witness.Observe(bg(), bObs(func(o *Observation) { o.Name, o.One = name, bOne("p", "v") }), witnessEnv)
		m := witness.Metrics()
		bEq(t, "calls", m["calliope_converge_core_calls_total"], int64(1))
		bEq(t, "faults", m["calliope_converge_core_faults_total"], int64(1))
		bEq(t, "outcome disagreements", m["calliope_converge_core_disagreements_outcome_total"], int64(0))
		if !strings.Contains(logs.String(), "the legacy answer stands") {
			t.Errorf("no fault logged:\n%s", logs.String())
		}
	}
}

const testNote = "Note"

var errNoCore = errors.New("no core")

func TestANilConvergerAsksNoCoreAndALandStillLands(t *testing.T) {
	t.Parallel()
	var none *Converger
	none.Observe(bg(), bObs(func(o *Observation) { o.Holders = []string{bNode()} }), witnessEnv)
}

func TestAConvergerOverACoreThatCannotBeMadeCountsAFaultOnEveryObserve(t *testing.T) {
	t.Parallel()
	witness := convergerOver(bg(), func(context.Context) (*converge.Core, error) { return nil, errNoCore })
	witness.Observe(bg(), bObs(func(o *Observation) { o.Holders = []string{bNode()} }), witnessEnv)
	witness.Observe(bg(), bObs(func(o *Observation) { o.Holders = []string{bNode()} }), witnessEnv)
	bEq(t, "faults", witness.Metrics()["calliope_converge_core_faults_total"], int64(2))
}

func TestTheOneConvergerKeepsTheFaultCountOfItsOneCore(t *testing.T) {
	t.Parallel()
	witness := NewConverger(bg())
	core, err := witness.core()
	asserts.NoErr(t, err)
	core.Close(bg())
	witness.Observe(bg(), bObs(func(o *Observation) { o.Holders = []string{bNode()} }), witnessEnv)
	witness.Observe(bg(), bObs(func(o *Observation) { o.Holders = []string{bNode()} }), witnessEnv)
	bEq(t, "core faults", core.Faults(), uint64(2))
}
