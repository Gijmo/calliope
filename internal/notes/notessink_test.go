package notes

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
)

func bAttr(edges []chaosdial.NodeEdge, predicate string) (string, bool) {
	for _, e := range edges {
		if e.Predicate == predicate && !e.IsNode {
			return e.Value, true
		}
	}

	return "", false
}

func bTexts(sections []tree.Section) []string {
	out := make([]string, 0, len(sections))
	for _, s := range sections {
		out = append(out, s.Text)
	}

	return out
}

func bSink(t *testing.T, r *bRig, bodies tree.NoteBodies, in WriteDocumentInput) SinkResult {
	t.Helper()
	res, err := SinkNoteVersion(bg(), bodies, r.fx, scope, r.tags, in, nil, SinkOptions{})
	if err != nil {
		t.Fatalf("sink %s: %v", in.SourcePath, err)
	}

	return res
}

func bPaths(path, body string) WriteDocumentInput {
	return WriteDocumentInput{SourcePath: path, BodyText: body}
}

func TestSinkNoteVersionMintsWithProvenanceAndOneBlock(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	bRig, bodies := newBRig(t), newMemBodies()
	body := "# Idea\n\nprose #brain-soup"
	res := bSink(t, bRig, bodies, WriteDocumentInput{
		SourcePath: "Brain Soup/Idea.md", BodyText: body, Subject: new("Idea"), SchemaType: new("DigitalDocument"),
		SourceKind: new("vault-note"), Mtime: new("2026-07-01T00:00:00Z"),
	})
	bEq(t, "flags", [2]any{res.Created, res.Generation}, [2]any{true, GenerationMinted})
	bEq(t, "body", bTexts(bodies.bodies[res.NodeID]), []string{body})
	found, _ := bRig.fx.FindByName(bg(), testNote, "Brain Soup/Idea.md")
	bEq(t, "identity", found, []string{res.NodeID})

	edges, _ := bRig.fx.Edges(bg(), res.NodeID)
	for predicate, want := range map[string]string{
		sourcePath: "Brain Soup/Idea.md", rawHash: tree.TextHash(body), sourceKind: "vault-note",
		mtime: "2026-06-30T20:00:00-04:00", title: "Idea", schemaType: "DigitalDocument", testHastag: testBrainSoup,
	} {
		if got, ok := bAttr(edges, predicate); !ok || got != want {
			t.Errorf("%s = %q (%v), want %q", predicate, got, ok, want)
		}
	}
	for _, absent := range []string{ctime, "file_path", "dissolved_at"} {
		if _, ok := bAttr(edges, absent); ok {
			t.Errorf("%s is set", absent)
		}
	}
}

func TestSinkNoteVersionSupersedesAndANoopWritesNothing(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	bRig, bodies := newBRig(t), newMemBodies()
	sinkResult := bSink(t, bRig, bodies, bPaths("Notes/n.md", "v1"))
	v2 := bSink(t, bRig, bodies, bPaths("Notes/n.md", "v2"))
	bEq(t, "v2", [3]any{v2.NodeID, v2.Created, v2.Generation}, [3]any{sinkResult.NodeID, false, GenerationSuperseded})
	bEq(t, "body", bTexts(bodies.bodies[sinkResult.NodeID]), []string{"v2"})
	edges, _ := bRig.fx.Edges(bg(), sinkResult.NodeID)
	hashes := []string{}
	for _, e := range edges {
		if e.Predicate == rawHash {
			hashes = append(hashes, e.Value)
		}
	}
	bEq(t, rawHash, hashes, []string{tree.TextHash("v2")})

	ids := slices.Clone(bodies.bodies[sinkResult.NodeID])
	admits, saves := len(bRig.fx.Admits), bodies.saves
	v3 := bSink(t, bRig, bodies, bPaths("Notes/n.md", "v2"))
	bEq(t, "generation", v3.Generation, GenerationNooped)
	bEq(t, "body", bodies.bodies[sinkResult.NodeID], ids)
	bEq(t, "admits", len(bRig.fx.Admits), admits)
	bEq(t, "saves", bodies.saves, saves)
}

func TestSinkRefusedMintIsANotesSinkErrorWithViolations(t *testing.T) {
	t.Parallel()
	r, bodies := newBRig(t), newMemBodies()
	violations := []any{map[string]any{testRule: testNope}}
	r.fx.RefuseAll(violations)
	_, err := SinkNoteVersion(bg(), bodies, r.fx, scope, r.tags, bPaths("Notes/refused.md", "x"), nil, SinkOptions{})
	miss := sinkMiss(t, err)
	bEq(t, "violations", miss.Violations, violations)
	bEq(t, "message", miss.Error(), "notes-sink: admit_refused: ensureNotesRoot: mint refused")
}

func TestSinkSuppressedPathRefusesAndTheHiddenBodyIsUntouched(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	r, bodies := newBRig(t), newMemBodies()
	sinkResult := bSink(t, r, bodies, bPaths("Notes/hidden.md", "v1"))
	r.edge(sinkResult.NodeID, SuppressedPredicate, chaosdial.Literal(SuppressedValue))
	_, err := SinkNoteVersion(bg(), bodies, r.fx, scope, r.tags, bPaths("Notes/hidden.md", "v2"), nil, SinkOptions{})
	miss := sinkMiss(t, err)
	bEq(t, "message", miss.Msg, "notes-sink: suppressed_exists: a suppressed note already holds the title "+
		"("+sinkResult.NodeID+
		"); restore_note brings it back — create_note will not mint a twin")
	bEq(t, "body", bTexts(bodies.bodies[sinkResult.NodeID]), []string{"v1"})
}

func TestDissolveContainerPromotesABlockGrainContainer(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	bRig, bodies := newBRig(t), newMemBodies()
	blocks := []string{testMulti, "first para #f9", "second para"}
	dissolveContainerInput := DissolveContainerInput{
		SourcePath: "Notes/multi.md",
		Blocks:     blocks,
		Title:      new("Multi"),
		Mtime:      new("2026-08-01T00:00:00Z"),
	}
	res, err := DissolveContainer(bg(), bodies, bRig.fx, scope, bRig.tags, dissolveContainerInput)
	asserts.NoErr(t, err)
	bEq(t, "flags", [2]any{res.Created, res.Generation}, [2]any{true, GenerationMinted})
	bEq(t, "body", bTexts(bodies.bodies[res.NodeID]), blocks)
	edges, _ := bRig.fx.Edges(bg(), res.NodeID)
	for predicate, want := range map[string]string{sourcePath: "Notes/multi.md", title: "Multi", testHastag: "#f9"} {
		if got, _ := bAttr(edges, predicate); got != want {
			t.Errorf("%s = %q, want %q", predicate, got, want)
		}
	}

	admits := len(bRig.fx.Admits)
	again, err := DissolveContainer(bg(), bodies, bRig.fx, scope, bRig.tags, dissolveContainerInput)
	asserts.NoErr(t, err)
	bEq(t, "again", again.Generation, GenerationNooped)
	bEq(t, "admits", len(bRig.fx.Admits), admits)

	dissolveContainerInput.Blocks = []string{testMulti, "rewritten"}
	v2, err := DissolveContainer(bg(), bodies, bRig.fx, scope, bRig.tags, dissolveContainerInput)
	asserts.NoErr(t, err)
	bEq(t, "v2", v2.Generation, GenerationSuperseded)
	bEq(t, "v2 body", bTexts(bodies.bodies[res.NodeID]), []string{testMulti, "rewritten"})
}

func TestDissolveContainerCarriesEveryProvenanceField(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	bRig, bodies := newBRig(t), newMemBodies()
	res, err := DissolveContainer(bg(), bodies, bRig.fx, scope, nil, DissolveContainerInput{
		SourcePath: "Notes/full.md", Blocks: []string{"a", "b"}, Title: new("Full"), SchemaType: new("Article"),
		SourceKind: new("import"), Mtime: new("2026-08-01T00:00:00Z"), Ctime: new("2026-07-01T00:00:00Z"),
		FilePath: new("/vault/full.md"), RawHash: new("h-1"),
	})
	asserts.NoErr(t, err)
	edges, _ := bRig.fx.Edges(bg(), res.NodeID)
	for predicate, want := range map[string]string{
		sourcePath: "Notes/full.md", rawHash: "h-1", sourceKind: "import", title: "Full", schemaType: "Article",
		"file_path": "/vault/full.md", mtime: "2026-07-31T20:00:00-04:00", ctime: "2026-06-30T20:00:00-04:00",
	} {
		if got, ok := bAttr(edges, predicate); !ok || got != want {
			t.Errorf("%s = %q (%v), want %q", predicate, got, ok, want)
		}
	}
	defaulted, err := DissolveContainer(
		bg(),
		bodies,
		bRig.fx,
		scope,
		nil,
		DissolveContainerInput{SourcePath: "Notes/plain.md", Blocks: []string{"x", "y"}},
	)
	asserts.NoErr(t, err)
	edges, _ = bRig.fx.Edges(bg(), defaulted.NodeID)
	if got, _ := bAttr(edges, rawHash); got != tree.TextHash("x\n\ny") {
		t.Errorf("raw_hash = %q, want the sha256 of the blocks joined by a blank line", got)
	}
}

func TestSinkTitleCollisionsCannotCollapseIdentities(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	r, bodies := newBRig(t), newMemBodies()
	a := bSink(t, r, bodies, WriteDocumentInput{SourcePath: "A/Untitled.md", BodyText: "a", Subject: new("Untitled")})
	b := bSink(t, r, bodies, WriteDocumentInput{SourcePath: "B/Untitled.md", BodyText: "b", Subject: new("Untitled")})
	if a.NodeID == b.NodeID {
		t.Error("two paths collapsed into one note")
	}
}

func TestSinkOptionsIdentityAndExtraAttrs(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	bRig, bodies := newBRig(t), newMemBodies()
	extra := &Attrs{}
	extra.Set("isArchived", "true")
	extra.Set(schemaType, "Archived")
	res, err := SinkNoteVersion(bg(), bodies, bRig.fx, scope, bRig.tags, bPaths(
		"Old/Path.md",
		"body",
	), new("2026-12-03T12:00:00Z"),
		SinkOptions{Identity: new("Archive/Path"), ExtraAttrs: extra})
	asserts.NoErr(t, err)
	found, _ := bRig.fx.FindByName(bg(), testNote, "Archive/Path")
	bEq(t, "identity", found, []string{res.NodeID})
	edges, _ := bRig.fx.Edges(bg(), res.NodeID)
	for predicate, want := range map[string]string{
		sourcePath:   "Old/Path.md",
		"isArchived": "true",
		schemaType:   "Archived",
	} {
		if got, _ := bAttr(edges, predicate); got != want {
			t.Errorf("%s = %q, want %q", predicate, got, want)
		}
	}
	if _, ok := bAttr(edges, "dissolved_at"); !ok {
		t.Error("dissolved_at is not asserted")
	}
}

func TestSinkReconcileRetractsAStaleSiblingBesideWant(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	bRig, bodies := newBRig(t), newMemBodies()
	in := WriteDocumentInput{SourcePath: "Notes/split.md", BodyText: "v1", Subject: new("Split")}
	v1 := bSink(t, bRig, bodies, in)
	bRig.edge(v1.NodeID, title, chaosdial.Literal(testStale))
	bRig.edge(v1.NodeID, title, chaosdial.Node(v1.NodeID))
	before := len(bRig.fx.Admits)
	bSink(t, bRig, bodies, in)
	edges, _ := bRig.fx.Edges(bg(), v1.NodeID)
	titles := []chaosdial.NodeEdge{}
	for _, e := range edges {
		if e.Predicate == title {
			titles = append(titles, e)
		}
	}
	if len(titles) != 1 || titles[0].Value != "Split" || titles[0].IsNode {
		t.Errorf("titles = %+v, want only Split", titles)
	}
	kinds := []string{}
	for _, a := range bRig.fx.Admits[before:] {
		for _, op := range a.Ops {
			if op["predicate"] == title {
				kinds = append(kinds, op.Name())
			}
		}
	}
	bEq(t, "title ops", kinds, []string{removeedge, removeedge})
}

type bStub struct {
	chaosdial.Dial

	edges    []chaosdial.NodeEdge
	edgesErr error
	admitErr error
	refuse   []any
	sent     [][]chaosdial.Op
}

func (s *bStub) Admit(
	_ context.Context,
	ops []chaosdial.Op,
	_ string,
	_ []chaosdial.Expect,
) (chaosdial.AdmitResult, error) {
	s.sent = append(s.sent, ops)
	if s.admitErr != nil {
		return chaosdial.AdmitResult{}, s.admitErr
	}

	return chaosdial.AdmitResult{Admitted: s.refuse == nil, Violations: s.refuse}, nil
}

func (s *bStub) Edges(context.Context, string) ([]chaosdial.NodeEdge, error) {
	return s.edges, s.edgesErr
}

type bPlacedStub struct {
	*bStub

	placed    []chaosdial.PlacedEdge
	placedErr error
}

func (s *bPlacedStub) PlacedEdges(context.Context, string) ([]chaosdial.PlacedEdge, error) {
	return s.placed, s.placedErr
}

func (s *bPlacedStub) Referrers(context.Context, string) ([]chaosdial.PlacedEdge, error) {
	return nil, nil
}

func bWant(value string) *Attrs {
	a := &Attrs{}
	a.Set(title, value)

	return a
}

func TestReconcileAttrsOverPlacedReads(t *testing.T) {
	t.Parallel()
	count, graphA, graphB := hex64("a"), hex64("1"), hex64("2")
	placed := func(value, graph string, isNode bool) chaosdial.PlacedEdge {
		domain := chaosdial.DomainScalar
		if isNode {
			domain = chaosdial.DomainNode
		}

		return chaosdial.PlacedEdge{
			Subject:   count,
			Predicate: title,
			Value:     value,
			IsNode:    isNode,
			Domain:    domain,
			Graph:     graph,
		}
	}
	stub := &bPlacedStub{bStub: &bStub{}, placed: []chaosdial.PlacedEdge{
		placed(
			"Want",
			graphA,
			false,
		), placed("Want", graphB, false), placed(testStale, "", false), placed(count, graphA, true),
	}}
	err := ReconcileAttrs(bg(), stub, scope, count, bWant("Want"))
	asserts.NoErr(t, err)
	if len(stub.sent) != 1 || len(stub.sent[0]) != 3 {
		t.Fatalf("sent = %v, want one batch of three removals", stub.sent)
	}
	ops := stub.sent[0]
	bEq(t, "dupe", [3]any{ops[0].Name(), ops[0]["to_literal"], ops[0]["graph"]}, [3]any{removeedge, "Want", graphB})
	_, pinned := ops[1]["graph"]
	bEq(t, "stale", [3]any{ops[1].Name(), ops[1]["to_literal"], pinned}, [3]any{removeedge, testStale, false})
	bEq(t, "node", [3]any{ops[2].Name(), ops[2]["to_node"], ops[2]["graph"]}, [3]any{removeedge, count, graphA})

	exact := &bPlacedStub{bStub: &bStub{}, placed: []chaosdial.PlacedEdge{placed("Want", graphA, false)}}
	err = ReconcileAttrs(bg(), exact, scope, count, bWant("Want"))
	asserts.NoErr(t, err)
	bEq(t, "exact", len(exact.sent), 0)
}

func TestReconcileAttrsFallsBackToEdgesAndSurfacesFailures(t *testing.T) {
	t.Parallel()
	count := hex64("a")
	bare := &bStub{edges: []chaosdial.NodeEdge{{Predicate: title, Value: testStale}}}
	err := ReconcileAttrs(bg(), bare, scope, count, bWant("Want"))
	asserts.NoErr(t, err)
	ops := bare.sent[0]
	bEq(
		t,
		"ops",
		[4]any{ops[0].Name(), ops[0]["to_literal"], ops[1].Name(), ops[1]["to_literal"]},
		[4]any{removeedge, testStale, addedge, "Want"},
	)

	err = ReconcileAttrs(bg(), &bStub{edgesErr: errFault}, scope, count, bWant("Want"))
	bEq(t, "edges error", errors.Is(err, errFault), true)
	err = ReconcileAttrs(bg(), &bPlacedStub{bStub: &bStub{}, placedErr: errFault}, scope, count, bWant("Want"))
	bEq(t, "placed error", errors.Is(err, errFault), true)
	err = ReconcileAttrs(bg(), &bStub{admitErr: errFault}, scope, count, bWant("Want"))
	bEq(t, "admit error", errors.Is(err, errFault), true)
	violations := []any{map[string]any{testRule: "no"}}
	err = ReconcileAttrs(bg(), &bStub{refuse: violations}, scope, count, bWant("Want"))
	miss := sinkMiss(t, err)
	bEq(
		t,
		"refusal",
		[2]any{miss.Msg, miss.Violations},
		[2]any{"notes-sink: the gate refused the provenance batch for " + count, violations},
	)
}

func TestSinkWitnessAsksTheCoreAndAgreesWithLegacy(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "witness")
	witness := NewConverger(bg())
	r, bodies := newBRig(t), newMemBodies()
	opts := SinkOptions{AdditiveAttrs: []Attr{{Predicate: documentID, Value: "d1"}}, Converge: witness}
	sink := func(body string) {
		_, err := SinkNoteVersion(bg(), bodies, r.fx, scope, r.tags, bPaths("W/n.md", body), nil, opts)
		asserts.NoErr(t, err)
	}
	sink("v1")
	sink("v2")
	sink("v2")
	m := witness.Metrics()
	bEq(t, "metrics", m, map[string]int64{
		"calliope_converge_core_calls_total": 3, "calliope_converge_core_faults_total": 0,
		"calliope_converge_core_disagreements_outcome_total": 0, "calliope_converge_core_disagreements_ops_total": 0,
		"calliope_converge_core_disagreements_refusal_total": 0, "calliope_converge_core_enforcing": 0,
	})
}

func TestSinkRefusedAttributeBatchIsNotWitnessed(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "witness")
	witness := NewConverger(bg())
	bRig, bodies := newBRig(t), newMemBodies()
	opts := SinkOptions{Converge: witness}
	first, err := SinkNoteVersion(bg(), bodies, bRig.fx, scope, bRig.tags, bPaths("W/e.md", "v1"), nil, opts)
	asserts.NoErr(t, err)
	violations := []any{map[string]any{testRule: "no"}}
	bRig.fx.RefuseAll(violations)
	_, err = SinkNoteVersion(bg(), bodies, bRig.fx, scope, bRig.tags, bPaths("W/e.md", "v2"), nil, opts)
	miss := sinkMiss(t, err)
	bEq(t, "message", miss.Msg, "notes-sink: the gate refused the attribute batch for "+first.NodeID)
	bEq(t, "violations", miss.Violations, violations)
	bEq(t, "calls", witness.Metrics()["calliope_converge_core_calls_total"], int64(1))
}

func TestSinkLegacyModeNeverCallsTheCore(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	witness := NewConverger(bg())
	rig, bodies := newBRig(t), newMemBodies()
	opts := SinkOptions{Converge: witness}
	_, err := SinkNoteVersion(bg(), bodies, rig.fx, scope, rig.tags, bPaths("W/l.md", "v1"), nil, opts)
	asserts.NoErr(t, err)
	bEq(t, "calls", witness.Metrics()["calliope_converge_core_calls_total"], int64(0))
}

func TestAssertAdditiveAttrs(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	bRig, bodies := newBRig(t), newMemBodies()
	opts := SinkOptions{AdditiveAttrs: []Attr{{Predicate: documentID, Value: "d1"}}}
	first, err := SinkNoteVersion(bg(), bodies, bRig.fx, scope, bRig.tags, bPaths("W/f.md", "x"), nil, opts)
	asserts.NoErr(t, err)
	admits := len(bRig.fx.Admits)
	err = AssertAdditiveAttrs(bg(), bRig.fx, scope, first.NodeID, nil)
	asserts.NoErr(t, err)
	err = AssertAdditiveAttrs(
		bg(),
		bRig.fx,
		scope,
		first.NodeID,
		[]Attr{{Predicate: documentID, Value: "d1"}},
	)
	asserts.NoErr(t, err)
	bEq(t, "nothing to assert", len(bRig.fx.Admits), admits)

	pairs := []Attr{{documentID, "d1"}, {documentID, "d2"}, {documentID, "d2"}, {testOther, "d1"}}
	err = AssertAdditiveAttrs(bg(), bRig.fx, scope, first.NodeID, pairs)
	asserts.NoErr(t, err)
	bEq(t, "one admit", len(bRig.fx.Admits), admits+1)
	got := make([][3]any, 0, len(bRig.fx.Admits[admits].Ops))
	for _, op := range bRig.fx.Admits[admits].Ops {
		got = append(got, [3]any{op.Name(), op["predicate"], op["to_literal"]})
	}
	bEq(t, "ops", got, [][3]any{{addedge, documentID, "d2"}, {addedge, testOther, "d1"}})

	violations := []any{map[string]any{testRule: "no"}}
	bRig.fx.RefuseAll(violations)
	err = AssertAdditiveAttrs(bg(), bRig.fx, scope, first.NodeID, []Attr{{Predicate: "more", Value: "x"}})
	miss := sinkMiss(t, err)
	bEq(
		t,
		"refusal",
		[2]any{miss.Msg, miss.Violations},
		[2]any{"notes-sink: the gate refused the additive attr batch for " + first.NodeID, violations},
	)
}

func TestAssertAdditiveAttrsFaultsAtEveryDialCall(t *testing.T) {
	t.Parallel()
	var node string
	build := func() *chaosdial.Fixture {
		r := newBRig(t)
		node = r.note("Holder", nil, nil)

		return r.fx
	}
	sweepFaults(t, build, func(d *faultDial) error {
		return AssertAdditiveAttrs(bg(), d, scope, node, []Attr{{Predicate: documentID, Value: "d1"}})
	})
}

func TestReconcileAttrsFaultsAtEveryDialCall(t *testing.T) {
	t.Parallel()
	var node string
	build := func() *chaosdial.Fixture {
		r := newBRig(t)
		node = r.note("Holder", nil, nil)

		return r.fx
	}
	sweepFaults(t, build, func(d *faultDial) error {
		return ReconcileAttrs(bg(), d, scope, node, bWant("Held"))
	})
}

func TestSinkFaultsAtEveryDialCall(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "witness")
	blocks := []string{"# Doc", "para #f9"}
	for _, existing := range []bool{false, true} {
		var bodies *memBodies
		var tags TagStore
		build := func() *chaosdial.Fixture {
			bRig, b := newBRig(t), newMemBodies()
			bodies, tags = b, bRig.tags
			if existing {
				_, err := DissolveContainer(
					bg(),
					b,
					bRig.fx,
					scope,
					bRig.tags,
					DissolveContainerInput{SourcePath: "S/doc.md", Blocks: []string{"old"}},
				)
				asserts.NoErr(t, err)
			}

			return bRig.fx
		}
		sweepFaultsLax(t, build, func(d *faultDial) error {
			_, err := DissolveContainer(
				bg(),
				bodies,
				d,
				scope,
				tags,
				DissolveContainerInput{SourcePath: "S/doc.md", Blocks: blocks},
			)

			return err
		})
	}
}

func TestSinkSwallowsATagMirrorFault(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	for key := 1; ; key++ {
		r, bodies := newBRig(t), newMemBodies()
		factTypes := &faultTags{TagStore: r.tags, failAt: key}
		_, err := DissolveContainer(
			bg(),
			bodies,
			r.fx,
			scope,
			factTypes,
			DissolveContainerInput{SourcePath: "S/t.md", Blocks: []string{"para #f9"}},
		)
		if err != nil {
			t.Fatalf("tag call %d: %v", key, err)
		}
		if factTypes.calls < key {
			break
		}
	}
}

func TestSinkBodyFaults(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	bRig := newBRig(t)
	bodies := newMemBodies()
	bodies.failRead = true
	_, err := DissolveContainer(
		bg(),
		bodies,
		bRig.fx,
		scope,
		bRig.tags,
		DissolveContainerInput{SourcePath: "S/a.md", Blocks: []string{"x"}},
	)
	bEq(t, "read", errors.Is(err, errFault), true)

	bodies = newMemBodies()
	bodies.failSave = true
	_, err = DissolveContainer(
		bg(),
		bodies,
		bRig.fx,
		scope,
		bRig.tags,
		DissolveContainerInput{SourcePath: "S/b.md", Blocks: []string{"x"}},
	)
	bEq(t, "save", errors.Is(err, errFault), true)

	late := &nthBodies{memBodies: newMemBodies(), failReadAt: 2}
	res, err := DissolveContainer(
		bg(),
		late,
		bRig.fx,
		scope,
		bRig.tags,
		DissolveContainerInput{SourcePath: "S/c.md", Blocks: []string{"x #tag"}},
	)
	if err != nil || res.Generation != GenerationMinted {
		t.Fatalf("a failed inline-tag read must not fail the sink: %v %+v", err, res)
	}
}

func TestSinkCarriesAttrsOnTheMint(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	res, err := CreateNote(
		bg(),
		bRig.fx,
		scope,
		CreateNoteInput{Title: testBornWholeMd, Attrs: []Attr{{Predicate: sourcePath, Value: testBornWholeMd}}},
		nil,
		nil,
	)
	if err != nil || !res.Created {
		t.Fatalf("create: %v %+v", err, res)
	}
	mints, carried := mintBatches(bRig.fx.Admits)
	bEq(t, "mints", mints, 1)
	if !carried {
		t.Error("the attribute did not ride the mint batch")
	}
	edges, _ := bRig.fx.Edges(bg(), res.NodeID)
	if got, _ := bAttr(edges, sourcePath); got != testBornWholeMd {
		t.Errorf("source_path = %q", got)
	}
	bEq(
		t,
		"mint attr ops",
		res.AttrOps,
		[]chaosdial.Op{chaosdial.OpAdd(testBornWholeMd, sourcePath, chaosdial.Literal(testBornWholeMd))},
	)
}

func mintBatches(admits []chaosdial.AdmitCall) (int, bool) {
	mints, carried := 0, false
	for _, admitCall := range admits {
		isMint := slices.ContainsFunc(admitCall.Ops, func(o chaosdial.Op) bool {
			return o.Name() == testCreatenode && o["label"] == testBornWholeMd
		})
		if isMint {
			mints++
			carried = slices.ContainsFunc(admitCall.Ops, func(o chaosdial.Op) bool {
				return o.Name() == addedge && o["predicate"] == sourcePath
			})
		}
	}

	return mints, carried
}

func TestSinkReusesTheMintWithoutAttrOps(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	input := CreateNoteInput{Title: testBornWholeMd, Attrs: []Attr{{Predicate: sourcePath, Value: testBornWholeMd}}}
	_, err := CreateNote(bg(), bRig.fx, scope, input, nil, nil)
	asserts.NoErr(t, err)
	again, err := CreateNote(
		bg(),
		bRig.fx,
		scope,
		input,
		nil,
		nil,
	)
	if err != nil || again.Created {
		t.Fatalf("reuse: %v %+v", err, again)
	}
	bEq(t, "reuse attr ops", again.AttrOps, []chaosdial.Op{})
}

func TestSinkLandsAMintAndAnUpdateInOneAdmitEach(t *testing.T) {
	t.Setenv(ConvergeModeEnv, legacy)
	bRig, bodies := newBRig(t), newMemBodies()
	opts := SinkOptions{AdditiveAttrs: []Attr{{Predicate: documentID, Value: "doc-1"}}}
	_, err := SinkNoteVersion(bg(), bodies, bRig.fx, scope, bRig.tags, bPaths("One/Admit.md", "plain prose"), nil, opts)
	asserts.NoErr(t, err)
	noteAdmits := []int{}
	for i, a := range bRig.fx.Admits {
		if slices.ContainsFunc(a.Ops, func(o chaosdial.Op) bool {
			return o.Name() == addedge &&
				o["from_id"] == "One/Admit.md"
		}) {
			noteAdmits = append(noteAdmits, i)
		}
	}
	bEq(t, "the mint is the last admit", noteAdmits, []int{len(bRig.fx.Admits) - 1})

	first := bSink(t, bRig, bodies, bPaths("One/Again.md", "v1"))
	before := len(bRig.fx.Admits)
	opts.AdditiveAttrs[0].Value = "doc-2"
	_, err = SinkNoteVersion(bg(), bodies, bRig.fx, scope, bRig.tags, bPaths("One/Again.md", "v2"), nil, opts)
	asserts.NoErr(t, err)
	bEq(t, "one admit", len(bRig.fx.Admits)-before, 1)
	edges, _ := bRig.fx.Edges(bg(), first.NodeID)
	if got, _ := bAttr(edges, documentID); got != "doc-2" {
		t.Errorf("document_id = %q", got)
	}
	if got, _ := bAttr(edges, rawHash); got != tree.TextHash("v2") {
		t.Errorf("raw_hash = %q", got)
	}
}

func TestAttrsKeepFirstPositionAndTakeTheLastValue(t *testing.T) {
	t.Parallel()
	var attrs Attrs
	bEq(t, "empty", attrs.Pairs(), []Attr{})
	if _, ok := attrs.Get("x"); ok {
		t.Error("an empty set answered a value")
	}
	attrs.Set("a", "1")
	attrs.Set("b", "2")
	attrs.Set("a", "3")
	bEq(t, "pairs", attrs.Pairs(), []Attr{{"a", "3"}, {"b", "2"}})
	v, ok := attrs.Get("b")
	bEq(t, "get", [2]any{v, ok}, [2]any{"2", true})
}

const testMulti = "# Multi"

const testStale = "Stale"

const testBornWholeMd = "Born/Whole.md"
