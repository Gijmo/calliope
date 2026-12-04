package notes

import (
	"context"
	"errors"
	"slices"
	"testing"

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
	out := []string{}
	for _, s := range sections {
		out = append(out, s.Text)
	}
	return out
}

func bSink(t *testing.T, r *bRig, bodies tree.NoteBodies, in WriteDocumentInput) SinkResult {
	t.Helper()
	res, err := SinkNoteVersion(bg, bodies, r.fx, scope, r.tags, in, nil, SinkOptions{})
	if err != nil {
		t.Fatalf("sink %s: %v", in.SourcePath, err)
	}
	return res
}

func bPaths(path, body string) WriteDocumentInput {
	return WriteDocumentInput{SourcePath: path, BodyText: body}
}

func TestSinkNoteVersionMintsWithProvenanceAndOneBlock(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r, bodies := newBRig(t), newMemBodies()
	body := "# Idea\n\nprose #brain-soup"
	res := bSink(t, r, bodies, WriteDocumentInput{
		SourcePath: "Brain Soup/Idea.md", BodyText: body, Subject: ptr("Idea"), SchemaType: ptr("DigitalDocument"),
		SourceKind: ptr("vault-note"), Mtime: ptr("2026-07-01T00:00:00Z"),
	})
	bEq(t, "flags", [2]any{res.Created, res.Generation}, [2]any{true, GenerationMinted})
	bEq(t, "body", bTexts(bodies.bodies[res.NodeID]), []string{body})
	found, _ := r.fx.FindByName(bg, "Note", "Brain Soup/Idea.md")
	bEq(t, "identity", found, []string{res.NodeID})

	edges, _ := r.fx.Edges(bg, res.NodeID)
	for predicate, want := range map[string]string{
		"source_path": "Brain Soup/Idea.md", "raw_hash": tree.TextHash(body), "source_kind": "vault-note",
		"mtime": "2026-06-30T20:00:00-04:00", "title": "Idea", "schema_type": "DigitalDocument", "hasTag": "#brain-soup",
	} {
		if got, ok := bAttr(edges, predicate); !ok || got != want {
			t.Errorf("%s = %q (%v), want %q", predicate, got, ok, want)
		}
	}
	for _, absent := range []string{"ctime", "file_path", "dissolved_at"} {
		if _, ok := bAttr(edges, absent); ok {
			t.Errorf("%s is set", absent)
		}
	}
}

func TestSinkNoteVersionSupersedesAndANoopWritesNothing(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r, bodies := newBRig(t), newMemBodies()
	v1 := bSink(t, r, bodies, bPaths("Notes/n.md", "v1"))
	v2 := bSink(t, r, bodies, bPaths("Notes/n.md", "v2"))
	bEq(t, "v2", [3]any{v2.NodeID, v2.Created, v2.Generation}, [3]any{v1.NodeID, false, GenerationSuperseded})
	bEq(t, "body", bTexts(bodies.bodies[v1.NodeID]), []string{"v2"})
	edges, _ := r.fx.Edges(bg, v1.NodeID)
	hashes := []string{}
	for _, e := range edges {
		if e.Predicate == "raw_hash" {
			hashes = append(hashes, e.Value)
		}
	}
	bEq(t, "raw_hash", hashes, []string{tree.TextHash("v2")})

	ids := slices.Clone(bodies.bodies[v1.NodeID])
	admits, saves := len(r.fx.Admits), bodies.saves
	v3 := bSink(t, r, bodies, bPaths("Notes/n.md", "v2"))
	bEq(t, "generation", v3.Generation, GenerationNooped)
	bEq(t, "body", bodies.bodies[v1.NodeID], ids)
	bEq(t, "admits", len(r.fx.Admits), admits)
	bEq(t, "saves", bodies.saves, saves)
}

func TestSinkRefusedMintIsANotesSinkErrorWithViolations(t *testing.T) {
	r, bodies := newBRig(t), newMemBodies()
	violations := []any{map[string]any{"rule": "nope"}}
	r.fx.RefuseAll(violations)
	_, err := SinkNoteVersion(bg, bodies, r.fx, scope, r.tags, bPaths("Notes/refused.md", "x"), nil, SinkOptions{})
	miss := asMiss[*NotesSinkError](t, err)
	bEq(t, "violations", miss.Violations, violations)
	bEq(t, "message", miss.Error(), "notes-sink: admit_refused: ensureNotesRoot: mint refused")
}

func TestSinkSuppressedPathRefusesAndTheHiddenBodyIsUntouched(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r, bodies := newBRig(t), newMemBodies()
	v1 := bSink(t, r, bodies, bPaths("Notes/hidden.md", "v1"))
	r.edge(v1.NodeID, SuppressedPredicate, chaosdial.Literal(SuppressedValue))
	_, err := SinkNoteVersion(bg, bodies, r.fx, scope, r.tags, bPaths("Notes/hidden.md", "v2"), nil, SinkOptions{})
	miss := asMiss[*NotesSinkError](t, err)
	bEq(t, "message", miss.Msg, "notes-sink: suppressed_exists: a suppressed note already holds the title ("+v1.NodeID+
		"); restore_note brings it back — create_note will not mint a twin")
	bEq(t, "body", bTexts(bodies.bodies[v1.NodeID]), []string{"v1"})
}

func TestDissolveContainerPromotesABlockGrainContainer(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r, bodies := newBRig(t), newMemBodies()
	blocks := []string{"# Multi", "first para #f9", "second para"}
	in := DissolveContainerInput{SourcePath: "Notes/multi.md", Blocks: blocks, Title: ptr("Multi"), Mtime: ptr("2026-08-01T00:00:00Z")}
	res, err := DissolveContainer(bg, bodies, r.fx, scope, r.tags, in)
	if err != nil {
		t.Fatal(err)
	}
	bEq(t, "flags", [2]any{res.Created, res.Generation}, [2]any{true, GenerationMinted})
	bEq(t, "body", bTexts(bodies.bodies[res.NodeID]), blocks)
	edges, _ := r.fx.Edges(bg, res.NodeID)
	for predicate, want := range map[string]string{"source_path": "Notes/multi.md", "title": "Multi", "hasTag": "#f9"} {
		if got, _ := bAttr(edges, predicate); got != want {
			t.Errorf("%s = %q, want %q", predicate, got, want)
		}
	}

	admits := len(r.fx.Admits)
	again, err := DissolveContainer(bg, bodies, r.fx, scope, r.tags, in)
	if err != nil {
		t.Fatal(err)
	}
	bEq(t, "again", again.Generation, GenerationNooped)
	bEq(t, "admits", len(r.fx.Admits), admits)

	in.Blocks = []string{"# Multi", "rewritten"}
	v2, err := DissolveContainer(bg, bodies, r.fx, scope, r.tags, in)
	if err != nil {
		t.Fatal(err)
	}
	bEq(t, "v2", v2.Generation, GenerationSuperseded)
	bEq(t, "v2 body", bTexts(bodies.bodies[res.NodeID]), []string{"# Multi", "rewritten"})
}

func TestDissolveContainerCarriesEveryProvenanceField(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r, bodies := newBRig(t), newMemBodies()
	res, err := DissolveContainer(bg, bodies, r.fx, scope, nil, DissolveContainerInput{
		SourcePath: "Notes/full.md", Blocks: []string{"a", "b"}, Title: ptr("Full"), SchemaType: ptr("Article"),
		SourceKind: ptr("import"), Mtime: ptr("2026-08-01T00:00:00Z"), Ctime: ptr("2026-07-01T00:00:00Z"),
		FilePath: ptr("/vault/full.md"), RawHash: ptr("h-1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	edges, _ := r.fx.Edges(bg, res.NodeID)
	for predicate, want := range map[string]string{
		"source_path": "Notes/full.md", "raw_hash": "h-1", "source_kind": "import", "title": "Full", "schema_type": "Article",
		"file_path": "/vault/full.md", "mtime": "2026-07-31T20:00:00-04:00", "ctime": "2026-06-30T20:00:00-04:00",
	} {
		if got, ok := bAttr(edges, predicate); !ok || got != want {
			t.Errorf("%s = %q (%v), want %q", predicate, got, ok, want)
		}
	}
	defaulted, err := DissolveContainer(bg, bodies, r.fx, scope, nil, DissolveContainerInput{SourcePath: "Notes/plain.md", Blocks: []string{"x", "y"}})
	if err != nil {
		t.Fatal(err)
	}
	edges, _ = r.fx.Edges(bg, defaulted.NodeID)
	if got, _ := bAttr(edges, "raw_hash"); got != tree.TextHash("x\n\ny") {
		t.Errorf("raw_hash = %q, want the sha256 of the blocks joined by a blank line", got)
	}
}

func TestSinkTitleCollisionsCannotCollapseIdentities(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r, bodies := newBRig(t), newMemBodies()
	a := bSink(t, r, bodies, WriteDocumentInput{SourcePath: "A/Untitled.md", BodyText: "a", Subject: ptr("Untitled")})
	b := bSink(t, r, bodies, WriteDocumentInput{SourcePath: "B/Untitled.md", BodyText: "b", Subject: ptr("Untitled")})
	if a.NodeID == b.NodeID {
		t.Error("two paths collapsed into one note")
	}
}

func TestSinkOptionsIdentityAndExtraAttrs(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r, bodies := newBRig(t), newMemBodies()
	extra := &Attrs{}
	extra.Set("isArchived", "true")
	extra.Set("schema_type", "Archived")
	res, err := SinkNoteVersion(bg, bodies, r.fx, scope, r.tags, bPaths("Old/Path.md", "body"), ptr("2026-12-03T12:00:00Z"),
		SinkOptions{Identity: ptr("Archive/Path"), ExtraAttrs: extra})
	if err != nil {
		t.Fatal(err)
	}
	found, _ := r.fx.FindByName(bg, "Note", "Archive/Path")
	bEq(t, "identity", found, []string{res.NodeID})
	edges, _ := r.fx.Edges(bg, res.NodeID)
	for predicate, want := range map[string]string{"source_path": "Old/Path.md", "isArchived": "true", "schema_type": "Archived"} {
		if got, _ := bAttr(edges, predicate); got != want {
			t.Errorf("%s = %q, want %q", predicate, got, want)
		}
	}
	if _, ok := bAttr(edges, "dissolved_at"); !ok {
		t.Error("dissolved_at is not asserted")
	}
}

func TestSinkReconcileRetractsAStaleSiblingBesideWant(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r, bodies := newBRig(t), newMemBodies()
	in := WriteDocumentInput{SourcePath: "Notes/split.md", BodyText: "v1", Subject: ptr("Split")}
	v1 := bSink(t, r, bodies, in)
	r.edge(v1.NodeID, "title", chaosdial.Literal("Stale"))
	r.edge(v1.NodeID, "title", chaosdial.Node(v1.NodeID))
	before := len(r.fx.Admits)
	bSink(t, r, bodies, in)
	edges, _ := r.fx.Edges(bg, v1.NodeID)
	titles := []chaosdial.NodeEdge{}
	for _, e := range edges {
		if e.Predicate == "title" {
			titles = append(titles, e)
		}
	}
	if len(titles) != 1 || titles[0].Value != "Split" || titles[0].IsNode {
		t.Errorf("titles = %+v, want only Split", titles)
	}
	kinds := []string{}
	for _, a := range r.fx.Admits[before:] {
		for _, op := range a.Ops {
			if op["predicate"] == "title" {
				kinds = append(kinds, op.Name())
			}
		}
	}
	bEq(t, "title ops", kinds, []string{"removeEdge", "removeEdge"})
}

type bStub struct {
	chaosdial.Dial
	edges    []chaosdial.NodeEdge
	edgesErr error
	admitErr error
	refuse   []any
	sent     [][]chaosdial.Op
}

func (s *bStub) Admit(_ context.Context, ops []chaosdial.Op, _ string, _ []chaosdial.Expect) (chaosdial.AdmitResult, error) {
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

func bWant(predicate, value string) *Attrs {
	a := &Attrs{}
	a.Set(predicate, value)
	return a
}

func TestReconcileAttrsOverPlacedReads(t *testing.T) {
	n, g1, g2 := hex64("a"), hex64("1"), hex64("2")
	placed := func(value, graph string, isNode bool) chaosdial.PlacedEdge {
		domain := chaosdial.DomainScalar
		if isNode {
			domain = chaosdial.DomainNode
		}
		return chaosdial.PlacedEdge{Subject: n, Predicate: "title", Value: value, IsNode: isNode, Domain: domain, Graph: graph}
	}
	stub := &bPlacedStub{bStub: &bStub{}, placed: []chaosdial.PlacedEdge{
		placed("Want", g1, false), placed("Want", g2, false), placed("Stale", "", false), placed(n, g1, true),
	}}
	if err := ReconcileAttrs(bg, stub, scope, n, bWant("title", "Want")); err != nil {
		t.Fatal(err)
	}
	if len(stub.sent) != 1 || len(stub.sent[0]) != 3 {
		t.Fatalf("sent = %v, want one batch of three removals", stub.sent)
	}
	ops := stub.sent[0]
	bEq(t, "dupe", [3]any{ops[0].Name(), ops[0]["to_literal"], ops[0]["graph"]}, [3]any{"removeEdge", "Want", g2})
	_, pinned := ops[1]["graph"]
	bEq(t, "stale", [3]any{ops[1].Name(), ops[1]["to_literal"], pinned}, [3]any{"removeEdge", "Stale", false})
	bEq(t, "node", [3]any{ops[2].Name(), ops[2]["to_node"], ops[2]["graph"]}, [3]any{"removeEdge", n, g1})

	exact := &bPlacedStub{bStub: &bStub{}, placed: []chaosdial.PlacedEdge{placed("Want", g1, false)}}
	if err := ReconcileAttrs(bg, exact, scope, n, bWant("title", "Want")); err != nil {
		t.Fatal(err)
	}
	bEq(t, "exact", len(exact.sent), 0)
}

func TestReconcileAttrsFallsBackToEdgesAndSurfacesFailures(t *testing.T) {
	n := hex64("a")
	bare := &bStub{edges: []chaosdial.NodeEdge{{Predicate: "title", Value: "Stale"}}}
	if err := ReconcileAttrs(bg, bare, scope, n, bWant("title", "Want")); err != nil {
		t.Fatal(err)
	}
	ops := bare.sent[0]
	bEq(t, "ops", [4]any{ops[0].Name(), ops[0]["to_literal"], ops[1].Name(), ops[1]["to_literal"]}, [4]any{"removeEdge", "Stale", "addEdge", "Want"})

	err := ReconcileAttrs(bg, &bStub{edgesErr: errFault}, scope, n, bWant("title", "Want"))
	bEq(t, "edges error", errors.Is(err, errFault), true)
	err = ReconcileAttrs(bg, &bPlacedStub{bStub: &bStub{}, placedErr: errFault}, scope, n, bWant("title", "Want"))
	bEq(t, "placed error", errors.Is(err, errFault), true)
	err = ReconcileAttrs(bg, &bStub{admitErr: errFault}, scope, n, bWant("title", "Want"))
	bEq(t, "admit error", errors.Is(err, errFault), true)
	violations := []any{map[string]any{"rule": "no"}}
	err = ReconcileAttrs(bg, &bStub{refuse: violations}, scope, n, bWant("title", "Want"))
	miss := asMiss[*NotesSinkError](t, err)
	bEq(t, "refusal", [2]any{miss.Msg, miss.Violations}, [2]any{"notes-sink: the gate refused the provenance batch for " + n, violations})
}

func TestSinkWitnessAsksTheCoreAndAgreesWithLegacy(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "witness")
	ResetConvergeMetrics()
	r, bodies := newBRig(t), newMemBodies()
	opts := SinkOptions{AdditiveAttrs: []Attr{{Predicate: "document_id", Value: "d1"}}}
	sink := func(body string) {
		if _, err := SinkNoteVersion(bg, bodies, r.fx, scope, r.tags, bPaths("W/n.md", body), nil, opts); err != nil {
			t.Fatal(err)
		}
	}
	sink("v1")
	sink("v2")
	sink("v2")
	m := ConvergeMetrics()
	bEq(t, "metrics", m, map[string]int64{
		"calliope_converge_core_calls_total": 3, "calliope_converge_core_faults_total": 0,
		"calliope_converge_core_disagreements_outcome_total": 0, "calliope_converge_core_disagreements_ops_total": 0,
		"calliope_converge_core_disagreements_refusal_total": 0, "calliope_converge_core_enforcing": 0,
	})
}

func TestSinkRefusedAttributeBatchIsNotWitnessed(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "witness")
	ResetConvergeMetrics()
	r, bodies := newBRig(t), newMemBodies()
	first := bSink(t, r, bodies, bPaths("W/e.md", "v1"))
	violations := []any{map[string]any{"rule": "no"}}
	r.fx.RefuseAll(violations)
	_, err := SinkNoteVersion(bg, bodies, r.fx, scope, r.tags, bPaths("W/e.md", "v2"), nil, SinkOptions{})
	miss := asMiss[*NotesSinkError](t, err)
	bEq(t, "message", miss.Msg, "notes-sink: the gate refused the attribute batch for "+first.NodeID)
	bEq(t, "violations", miss.Violations, violations)
	bEq(t, "calls", ConvergeMetrics()["calliope_converge_core_calls_total"], int64(1))
}

func TestSinkLegacyModeNeverCallsTheCore(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	ResetConvergeMetrics()
	r, bodies := newBRig(t), newMemBodies()
	bSink(t, r, bodies, bPaths("W/l.md", "v1"))
	bEq(t, "calls", ConvergeMetrics()["calliope_converge_core_calls_total"], int64(0))
}

func TestAssertAdditiveAttrs(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r, bodies := newBRig(t), newMemBodies()
	opts := SinkOptions{AdditiveAttrs: []Attr{{Predicate: "document_id", Value: "d1"}}}
	first, err := SinkNoteVersion(bg, bodies, r.fx, scope, r.tags, bPaths("W/f.md", "x"), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	admits := len(r.fx.Admits)
	if err := AssertAdditiveAttrs(bg, r.fx, scope, first.NodeID, nil); err != nil {
		t.Fatal(err)
	}
	if err := AssertAdditiveAttrs(bg, r.fx, scope, first.NodeID, []Attr{{Predicate: "document_id", Value: "d1"}}); err != nil {
		t.Fatal(err)
	}
	bEq(t, "nothing to assert", len(r.fx.Admits), admits)

	pairs := []Attr{{"document_id", "d1"}, {"document_id", "d2"}, {"document_id", "d2"}, {"other", "d1"}}
	if err := AssertAdditiveAttrs(bg, r.fx, scope, first.NodeID, pairs); err != nil {
		t.Fatal(err)
	}
	bEq(t, "one admit", len(r.fx.Admits), admits+1)
	got := [][3]any{}
	for _, op := range r.fx.Admits[admits].Ops {
		got = append(got, [3]any{op.Name(), op["predicate"], op["to_literal"]})
	}
	bEq(t, "ops", got, [][3]any{{"addEdge", "document_id", "d2"}, {"addEdge", "other", "d1"}})

	violations := []any{map[string]any{"rule": "no"}}
	r.fx.RefuseAll(violations)
	err = AssertAdditiveAttrs(bg, r.fx, scope, first.NodeID, []Attr{{Predicate: "more", Value: "x"}})
	miss := asMiss[*NotesSinkError](t, err)
	bEq(t, "refusal", [2]any{miss.Msg, miss.Violations}, [2]any{"notes-sink: the gate refused the additive attr batch for " + first.NodeID, violations})
}

func TestAssertAdditiveAttrsFaultsAtEveryDialCall(t *testing.T) {
	var node string
	build := func() *chaosdial.Fixture {
		r := newBRig(t)
		node = r.note("Holder", nil, nil)
		return r.fx
	}
	sweepFaults(t, build, func(d *faultDial) error {
		return AssertAdditiveAttrs(bg, d, scope, node, []Attr{{Predicate: "document_id", Value: "d1"}})
	})
}

func TestReconcileAttrsFaultsAtEveryDialCall(t *testing.T) {
	var node string
	build := func() *chaosdial.Fixture {
		r := newBRig(t)
		node = r.note("Holder", nil, nil)
		return r.fx
	}
	sweepFaults(t, build, func(d *faultDial) error {
		return ReconcileAttrs(bg, d, scope, node, bWant("title", "Held"))
	})
}

func TestSinkFaultsAtEveryDialCall(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "witness")
	blocks := []string{"# Doc", "para #f9"}
	for _, existing := range []bool{false, true} {
		var bodies *memBodies
		var tags TagStore
		build := func() *chaosdial.Fixture {
			r, b := newBRig(t), newMemBodies()
			bodies, tags = b, r.tags
			if existing {
				if _, err := DissolveContainer(bg, b, r.fx, scope, r.tags, DissolveContainerInput{SourcePath: "S/doc.md", Blocks: []string{"old"}}); err != nil {
					t.Fatal(err)
				}
			}
			return r.fx
		}
		sweepFaultsLax(t, build, func(d *faultDial) error {
			_, err := DissolveContainer(bg, bodies, d, scope, tags, DissolveContainerInput{SourcePath: "S/doc.md", Blocks: blocks})
			return err
		})
	}
}

func TestSinkSwallowsATagMirrorFault(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	for k := 1; ; k++ {
		r, bodies := newBRig(t), newMemBodies()
		ft := &faultTags{TagStore: r.tags, failAt: k}
		_, err := DissolveContainer(bg, bodies, r.fx, scope, ft, DissolveContainerInput{SourcePath: "S/t.md", Blocks: []string{"para #f9"}})
		if err != nil {
			t.Fatalf("tag call %d: %v", k, err)
		}
		if ft.calls < k {
			break
		}
	}
}

func TestSinkBodyFaults(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r := newBRig(t)
	bodies := newMemBodies()
	bodies.failRead = true
	_, err := DissolveContainer(bg, bodies, r.fx, scope, r.tags, DissolveContainerInput{SourcePath: "S/a.md", Blocks: []string{"x"}})
	bEq(t, "read", errors.Is(err, errFault), true)

	bodies = newMemBodies()
	bodies.failSave = true
	_, err = DissolveContainer(bg, bodies, r.fx, scope, r.tags, DissolveContainerInput{SourcePath: "S/b.md", Blocks: []string{"x"}})
	bEq(t, "save", errors.Is(err, errFault), true)

	late := &nthBodies{memBodies: newMemBodies(), failReadAt: 2}
	res, err := DissolveContainer(bg, late, r.fx, scope, r.tags, DissolveContainerInput{SourcePath: "S/c.md", Blocks: []string{"x #tag"}})
	if err != nil || res.Generation != GenerationMinted {
		t.Fatalf("a failed inline-tag read must not fail the sink: %v %+v", err, res)
	}
}

func TestSinkCarriesAttrsOnTheMint(t *testing.T) {
	r := newBRig(t)
	res, err := CreateNote(bg, r.fx, scope, CreateNoteInput{Title: "Born/Whole.md", Attrs: []Attr{{Predicate: "source_path", Value: "Born/Whole.md"}}}, nil, nil)
	if err != nil || !res.Created {
		t.Fatalf("create: %v %+v", err, res)
	}
	mints := 0
	carried := false
	for _, a := range r.fx.Admits {
		isMint := slices.ContainsFunc(a.Ops, func(o chaosdial.Op) bool { return o.Name() == "createNode" && o["label"] == "Born/Whole.md" })
		if isMint {
			mints++
			carried = slices.ContainsFunc(a.Ops, func(o chaosdial.Op) bool { return o.Name() == "addEdge" && o["predicate"] == "source_path" })
		}
	}
	bEq(t, "mints", mints, 1)
	if !carried {
		t.Error("the attribute did not ride the mint batch")
	}
	edges, _ := r.fx.Edges(bg, res.NodeID)
	if got, _ := bAttr(edges, "source_path"); got != "Born/Whole.md" {
		t.Errorf("source_path = %q", got)
	}

	again, err := CreateNote(bg, r.fx, scope, CreateNoteInput{Title: "Born/Whole.md", Attrs: []Attr{{Predicate: "source_path", Value: "Born/Whole.md"}}}, nil, nil)
	if err != nil || again.Created {
		t.Fatalf("reuse: %v %+v", err, again)
	}
	bEq(t, "reuse attr ops", again.AttrOps, []chaosdial.Op{})
	bEq(t, "mint attr ops", res.AttrOps, []chaosdial.Op{chaosdial.OpAdd("Born/Whole.md", "source_path", chaosdial.Literal("Born/Whole.md"))})
}

func TestSinkLandsAMintAndAnUpdateInOneAdmitEach(t *testing.T) {
	t.Setenv(ConvergeModeEnv, "legacy")
	r, bodies := newBRig(t), newMemBodies()
	opts := SinkOptions{AdditiveAttrs: []Attr{{Predicate: "document_id", Value: "doc-1"}}}
	if _, err := SinkNoteVersion(bg, bodies, r.fx, scope, r.tags, bPaths("One/Admit.md", "plain prose"), nil, opts); err != nil {
		t.Fatal(err)
	}
	noteAdmits := []int{}
	for i, a := range r.fx.Admits {
		if slices.ContainsFunc(a.Ops, func(o chaosdial.Op) bool { return o.Name() == "addEdge" && o["from_id"] == "One/Admit.md" }) {
			noteAdmits = append(noteAdmits, i)
		}
	}
	bEq(t, "the mint is the last admit", noteAdmits, []int{len(r.fx.Admits) - 1})

	first := bSink(t, r, bodies, bPaths("One/Again.md", "v1"))
	before := len(r.fx.Admits)
	opts.AdditiveAttrs[0].Value = "doc-2"
	if _, err := SinkNoteVersion(bg, bodies, r.fx, scope, r.tags, bPaths("One/Again.md", "v2"), nil, opts); err != nil {
		t.Fatal(err)
	}
	bEq(t, "one admit", len(r.fx.Admits)-before, 1)
	edges, _ := r.fx.Edges(bg, first.NodeID)
	if got, _ := bAttr(edges, "document_id"); got != "doc-2" {
		t.Errorf("document_id = %q", got)
	}
	if got, _ := bAttr(edges, "raw_hash"); got != tree.TextHash("v2") {
		t.Errorf("raw_hash = %q", got)
	}
}

func TestAttrsKeepFirstPositionAndTakeTheLastValue(t *testing.T) {
	var a Attrs
	bEq(t, "empty", a.Pairs(), []Attr{})
	if _, ok := a.Get("x"); ok {
		t.Error("an empty set answered a value")
	}
	a.Set("a", "1")
	a.Set("b", "2")
	a.Set("a", "3")
	bEq(t, "pairs", a.Pairs(), []Attr{{"a", "3"}, {"b", "2"}})
	v, ok := a.Get("b")
	bEq(t, "get", [2]any{v, ok}, [2]any{"2", true})
}
