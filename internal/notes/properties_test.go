package notes

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func lit(v string) PropertyValue  { return PropertyValue{Literal: &v} }
func node(v string) PropertyValue { return PropertyValue{Node: &v} }

func prop(predicate string, values ...PropertyValue) Property {
	return Property{Predicate: predicate, Values: values}
}

func setProps(t *testing.T, d chaosdial.Dial, store TagStore, in SetPropertiesInput) SetPropertiesResult {
	t.Helper()
	r, err := SetProperties(bg(), d, scope, store, in)
	if err != nil {
		t.Fatalf("SetProperties: %v", err)
	}

	return r
}

func sorted(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)

	return out
}

func TestSetPropertiesAssertsEdgesFrontmatterAndTags(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	ident := mintNote(t, fixture, "Brain Soup/A", store)
	target := mintNote(t, fixture, "Brain Soup/Target", store)
	before := len(fixture.Admits)
	frontmatter := "status: seed\nup: \"[[Target]]\""
	setPropertiesResult := setProps(t, fixture, store, SetPropertiesInput{
		ContainerID: ident,
		Properties:  []Property{prop("status", lit("seed")), prop(testChildof, node(target))},
		Tags:        []string{"Interest/Health"},
		Frontmatter: &frontmatter,
	})
	if setPropertiesResult.NodeID != ident {
		t.Fatalf("node_id = %s", setPropertiesResult.NodeID)
	}
	same(
		t,
		sorted(setPropertiesResult.Added),
		sorted([]string{testStatusSeed, "childOf=" + target, "frontmatter=" + frontmatter}),
	)
	same(t, setPropertiesResult.Removed, []string{})
	same(t, setPropertiesResult.TagsAdded, []string{testInterestHealth})
	same(t, setPropertiesResult.TagsSkipped, []string{})
	if setPropertiesResult.Tx == nil {
		t.Fatal("tx is set when an edge batch landed")
	}
	if len(fixture.Admits)-before != 2 || fixture.Admits[before].Scope != scope {
		t.Fatalf("admits = %d from %d, scope %q", len(fixture.Admits), before, fixture.Admits[before].Scope)
	}
	edges, _ := fixture.Edges(bg(), ident)
	i := slices.IndexFunc(edges, func(e chaosdial.NodeEdge) bool { return e.Predicate == testChildof })
	if !edges[i].IsNode || edges[i].Value != target {
		t.Fatalf("childOf edge = %+v", edges[i])
	}
	rows, _ := store.ByNode(bg(), ident)
	same(t, rows, []TagRow{{testInterestHealth, SourceExplicit}})
}

func TestSetPropertiesIsIdempotent(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	id := mintNote(t, fixture, "N", store)
	fm := "status: seed"
	setPropertiesInput := SetPropertiesInput{
		ContainerID: id,
		Properties:  []Property{prop("status", lit("seed")), prop("atoms", lit("a"), lit("b"))},
		Tags:        []string{"x"},
		Frontmatter: &fm,
	}
	setProps(t, fixture, store, setPropertiesInput)
	before := len(fixture.Admits)
	again := setProps(t, fixture, store, setPropertiesInput)
	if len(fixture.Admits) != before {
		t.Fatal("a re-run is reads only")
	}
	same(t, again.Added, []string{})
	same(t, again.Removed, []string{})
	same(t, again.TagsAdded, []string{})
	if again.Tx != nil {
		t.Fatal("no tx without an admit")
	}
	raw, _ := json.Marshal(again)
	if strings.Contains(string(raw), `"tx"`) {
		t.Fatalf("tx is absent from %s", raw)
	}
}

func TestSetPropertiesReplacesANamedValueSet(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := mintNote(t, fixture, "N", nil)
	setProps(t, fixture, nil, SetPropertiesInput{ContainerID: ident, Properties: []Property{
		prop("status", lit("seed")), prop("keep", lit("me")), prop("atoms", lit("a"), lit("b")),
	}})
	r := setProps(t, fixture, nil, SetPropertiesInput{ContainerID: ident, Properties: []Property{
		prop("status", lit("grown")), prop("atoms", lit("b"), lit("c")),
	}})
	same(t, sorted(r.Added), []string{"atoms=c", "status=grown"})
	same(t, sorted(r.Removed), []string{"atoms=a", testStatusSeed})
	same(t, valuesOf(t, fixture, ident, "status"), []string{"grown"})
	same(t, valuesOf(t, fixture, ident, "atoms"), []string{"b", "c"})
	same(t, valuesOf(t, fixture, ident, "keep"), []string{"me"})
}

func TestSetPropertiesALiteralNeverEqualsANodeEdge(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := mintNote(t, fixture, "N", nil)
	target := mintNote(t, fixture, "T", nil)
	setProps(t, fixture, nil, SetPropertiesInput{ContainerID: ident, Properties: []Property{prop("up", lit(target))}})
	setPropertiesResult := setProps(
		t,
		fixture,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop("up", node(target))}},
	)
	same(t, setPropertiesResult.Added, []string{"up=" + target})
	same(t, setPropertiesResult.Removed, []string{"up=" + target})
	edges, _ := fixture.Edges(bg(), ident)
	isNode := []bool{}
	for _, e := range edges {
		if e.Predicate == "up" {
			isNode = append(isNode, e.IsNode)
		}
	}
	same(t, isNode, []bool{true})
}

func TestSetPropertiesAnUpgradedLinkSwapsItsLiteral(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := mintNote(t, fixture, "N", nil)
	target := mintNote(t, fixture, "T", nil)
	setProps(
		t,
		fixture,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop(testChildof, lit("[[T]]"))}},
	)
	setPropertiesResult := setProps(
		t,
		fixture,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop(testChildof, node(target))}},
	)
	same(t, setPropertiesResult.Removed, []string{"childOf=[[T]]"})
	same(t, valuesOf(t, fixture, ident, testChildof), []string{target})
}

func TestSetPropertiesRemovesADroppedNodeEdge(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := mintNote(t, fixture, "N", nil)
	arg := mintNote(t, fixture, "A", nil)
	setProps(t, fixture, nil, SetPropertiesInput{ContainerID: ident, Properties: []Property{prop(testChildof, node(arg))}})
	setPropertiesResult := setProps(
		t,
		fixture,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop(testChildof, lit("[[A]]"))}},
	)
	same(t, setPropertiesResult.Removed, []string{"childOf=" + arg})
	edges, _ := fixture.Edges(bg(), ident)
	left := []chaosdial.NodeEdge{}
	for _, e := range edges {
		if e.Predicate == testChildof {
			left = append(left, e)
		}
	}
	if len(left) != 1 || left[0].IsNode {
		t.Fatalf("left = %+v", left)
	}
}

func TestSetPropertiesMergesEntriesForOnePredicate(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := mintNote(t, fixture, "N", nil)
	setProps(
		t,
		fixture,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop("p", lit("1")), prop("p", lit("2"))}},
	)
	same(t, valuesOf(t, fixture, ident, "p"), []string{"1", "2"})
}

func TestSetPropertiesFrontmatterReplacesTheStandingYAML(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Frontmatter: new("a: 1")})
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Frontmatter: new("a: 2")})
	same(t, r.Removed, []string{"frontmatter=a: 1"})
	edges, _ := d.Edges(bg(), id)
	got, ok := FrontmatterOf(edges)
	if !ok || got != "a: 2" {
		t.Fatalf("frontmatter = %q, %v", got, ok)
	}
}

func TestSetPropertiesComparesInstantsAsInstants(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := mintNote(t, fixture, "N", nil)
	setProps(
		t,
		fixture,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop(updated2, lit("2026-01-01T00:00:00Z"))}},
	)
	before := len(fixture.Admits)
	setPropertiesResult := setProps(
		t,
		fixture,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop(updated2, lit("2026-01-01T05:00:00+05:00"))}},
	)
	same(t, setPropertiesResult.Added, []string{})
	same(t, setPropertiesResult.Removed, []string{})
	if len(fixture.Admits) != before {
		t.Fatal("the same instant in another offset writes nothing")
	}
	setPropertiesResult = setProps(
		t,
		fixture,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop(updated2, lit("2026-02-01T00:00:00Z"))}},
	)
	if len(setPropertiesResult.Added) != 1 || len(setPropertiesResult.Removed) != 1 {
		t.Fatalf("a different instant swaps: %+v", setPropertiesResult)
	}
	if got := valuesOf(t, fixture, ident, updated2); len(got) != 1 {
		t.Fatalf("updated = %v", got)
	}
}

func TestSetPropertiesRetractRemovesExactlyTheNamedValuesAndExplicitTags(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	ident := mintNote(t, fixture, "N", store)
	target := mintNote(t, fixture, "T", store)
	setProps(t, fixture, store, SetPropertiesInput{
		ContainerID: ident,
		Properties:  []Property{prop("status", lit("seed")), prop(testChildof, node(target)), prop("keep", lit("me"))},
		Tags:        []string{"a", "b"},
		Frontmatter: new("y: 1"),
	})
	setPropertiesResult := setProps(t, fixture, store, SetPropertiesInput{
		ContainerID: ident,
		Properties:  []Property{prop("status", lit("seed"), lit("absent")), prop(testChildof, node(target))},
		Tags:        []string{"a", "#never"},
		Frontmatter: new("y: 1"),
		Retract:     true,
	})
	same(t, setPropertiesResult.Added, []string{})
	same(t, sorted(setPropertiesResult.Removed), sorted([]string{testStatusSeed, "childOf=" + target, "frontmatter=y: 1"}))
	same(t, setPropertiesResult.TagsRemoved, []string{"#a"})
	same(t, setPropertiesResult.TagsAdded, []string{})
	same(t, valuesOf(t, fixture, ident, "status"), []string{})
	same(t, valuesOf(t, fixture, ident, testChildof), []string{})
	same(t, valuesOf(t, fixture, ident, "keep"), []string{"me"})
	same(t, valuesOf(t, fixture, ident, testHastag), []string{"#b"})
	rows, _ := store.ByNode(bg(), ident)
	same(t, rows, []TagRow{{"#b", SourceExplicit}})
}

func TestSetPropertiesRetractNeverTakesAnInlineTag(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	ident := mintNote(t, fixture, "N", store)
	_ = store.Upsert(bg(), ident, testInline2, SourceInline)
	before := len(fixture.Admits)
	r := setProps(t, fixture, store, SetPropertiesInput{ContainerID: ident, Tags: []string{testInline}, Retract: true})
	same(t, r.TagsRemoved, []string{})
	if len(fixture.Admits) != before {
		t.Fatal("nothing to retract, nothing admitted")
	}
	rows, _ := store.ByNode(bg(), ident)
	same(t, rows, []TagRow{{testInline2, SourceInline}})
}

func TestSetPropertiesARefusedTagRetractionIsReturned(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	id := mintNote(t, d, "N", store)
	setProps(t, d, store, SetPropertiesInput{ContainerID: id, Tags: []string{"a"}})
	d.RefuseAll([]any{map[string]any{testReason: "no"}})
	_, err := SetProperties(bg(), d, scope, store, SetPropertiesInput{ContainerID: id, Tags: []string{"a"}, Retract: true})
	var ce *chaosdial.Error
	if !errors.As(err, &ce) || ce.Code != chaosdial.CodeAdmitRefused ||
		!strings.Contains(ce.Msg, "refused the tag retraction") {
		t.Fatalf("error = %v", err)
	}
}

func TestSetPropertiesRetractSkipsTheTargetCheck(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	r := setProps(t, d, nil, SetPropertiesInput{
		ContainerID: id,
		Properties:  []Property{prop(testChildof, node(hex64("a")))},
		Retract:     true,
	})
	same(t, r.Removed, []string{})
}

func TestSetPropertiesSkipsJunkAndBlankTags(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	id := mintNote(t, d, "N", store)
	r := setProps(t, d, store, SetPropertiesInput{ContainerID: id, Tags: []string{testFff, "real", "  ", "#FFF"}})
	same(t, r.TagsAdded, []string{"#real"})
	same(t, r.TagsSkipped, []string{testFff})
}

func TestSetPropertiesWithoutATagStoreWritesNoTags(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Tags: []string{"a"}})
	same(t, r.TagsAdded, []string{})
	same(t, valuesOf(t, d, id, testHastag), []string{})
}

func TestSetPropertiesRefusesANodeThatIsNotANote(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	_, err := SetProperties(
		bg(),
		fixture,
		scope,
		nil,
		SetPropertiesInput{ContainerID: hex64("c"), Properties: []Property{prop("p", lit("v"))}},
	)
	miss := asPropsMiss(t, err)
	if miss.Code != notANote || miss.Detail != hex64("c")+" is not a node of kind Note" {
		t.Fatalf("miss = %+v", miss)
	}
	if miss.Error() != "not_a_note: "+miss.Detail {
		t.Fatalf("Error() = %q", miss.Error())
	}
	if len(fixture.Admits) != 0 {
		t.Fatal("nothing admitted")
	}
}

func TestSetPropertiesAcceptsAGovernanceTypedNote(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	made, err := CreateNote(bg(), fixture, scope, CreateNoteInput{Title: "Law/Rule", Type: new(testGovernance)}, nil, nil)
	asserts.NoErr(t, err)
	setPropertiesResult := setProps(t, fixture, store, SetPropertiesInput{
		ContainerID: made.NodeID,
		Properties:  []Property{prop("status", lit("law"))},
		Tags:        []string{"Governance/Core"},
		Frontmatter: new("status: law"),
	})
	same(t, sorted(setPropertiesResult.Added), []string{"frontmatter=status: law", "status=law"})
	same(t, valuesOf(t, fixture, made.NodeID, "status"), []string{"law"})
	same(t, valuesOf(t, fixture, made.NodeID, hastype), []string{testGovernance})
	same(t, setPropertiesResult.TagsAdded, []string{})
	same(t, setPropertiesResult.TagsSkipped, []string{"#governance/core"})
	same(t, valuesOf(t, fixture, made.NodeID, testHastag), []string{})
	rows, _ := store.ByNode(bg(), made.NodeID)
	same(t, rows, []TagRow{})
}

func TestSetPropertiesANoteWithoutAHasNameIsStillANote(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := mintNote(t, fixture, "Drifted", nil)
	_, err := fixture.Admit(
		bg(),
		[]chaosdial.Op{chaosdial.OpRemove(ident, hasname, chaosdial.Literal("Drifted"), "")},
		scope,
		nil,
	)
	asserts.NoErr(t, err)
	r := setProps(t, fixture, nil, SetPropertiesInput{ContainerID: ident, Properties: []Property{prop("p", lit("v"))}})
	same(t, r.Added, []string{"p=v"})
}

func TestSetPropertiesReadsTheKindOffTheRowThatEchoesTheRef(t *testing.T) {
	t.Parallel()
	id, other := hex64("a"), hex64("c")
	d := &refsStub{
		Fixture: chaosdial.NewFixture(),
		rows:    map[string]chaosdial.NodeRefRow{other: {Ref: id, Label: "N", Kind: testNote}},
	}
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("p", lit("v"))}})
	same(t, r.Added, []string{"p=v"})
}

func TestSetPropertiesStillRefusesANonNoteWhateverItsHasType(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := hex64("e")
	_, err := fixture.Admit(bg(), []chaosdial.Op{
		chaosdial.OpAdd(ident, hasname, chaosdial.Literal("Law/Imposter")),
		chaosdial.OpAdd(ident, hastype, chaosdial.Literal(testGovernance)),
	}, scope, nil)
	asserts.NoErr(t, err)
	_, err = SetProperties(
		bg(),
		fixture,
		scope,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop("p", lit("v"))}},
	)
	if asPropsMiss(t, err).Code != notANote || len(fixture.Admits) != 1 {
		t.Fatalf("error = %v, admits = %d", err, len(fixture.Admits))
	}
}

func TestSetPropertiesRefusesBadArgumentsBeforeAnyRead(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	for _, predicate := range []string{hasname, "frontmatter", title, "", " p", "p "} {
		_, err := SetProperties(
			bg(),
			fixture,
			scope,
			nil,
			SetPropertiesInput{ContainerID: hex64("c"), Properties: []Property{prop(predicate, lit("v"))}},
		)
		miss := asPropsMiss(t, err)
		if miss.Code != badArgs {
			t.Errorf("%q: code = %s", predicate, miss.Code)
		}
	}
	_, err := SetProperties(
		bg(),
		fixture,
		scope,
		nil,
		SetPropertiesInput{ContainerID: hex64("c"), Properties: []Property{prop(" p", lit("v"))}},
	)
	if got := asPropsMiss(t, err).Detail; got != `predicate " p" must be non-empty and untrimmed` {
		t.Errorf("detail = %q", got)
	}
	_, err = SetProperties(
		bg(),
		fixture,
		scope,
		nil,
		SetPropertiesInput{ContainerID: hex64("c"), Properties: []Property{prop(hasname, lit("v"))}},
	)
	if got := asPropsMiss(t, err).Detail; got != "hasName is reserved — another writer owns it" {
		t.Errorf("detail = %q", got)
	}
	for _, name := range []string{Frontmatter, HasTag} {
		if _, reserved := ReservedPredicates()[name]; !reserved {
			t.Errorf("%s is reserved", name)
		}
	}
	if _, reserved := ReservedPredicates()["status"]; reserved {
		t.Error("status is free")
	}
	if len(fixture.Admits) != 0 {
		t.Fatal("no reads reach admit")
	}
}

func TestSetPropertiesRefusesAnEmptyLiteralAndAMalformedNode(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := mintNote(t, fixture, "N", nil)
	for name, propertyValue := range map[string]PropertyValue{"empty": lit(""), "unset": {}} {
		_, err := SetProperties(
			bg(),
			fixture,
			scope,
			nil,
			SetPropertiesInput{ContainerID: ident, Properties: []Property{prop("p", propertyValue)}},
		)
		miss := asPropsMiss(t, err)
		if miss.Code != badArgs || miss.Detail != "p: empty literal" {
			t.Errorf("%s: %+v", name, miss)
		}
	}
	_, err := SetProperties(
		bg(),
		fixture,
		scope,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop("p", node("nothex"))}},
	)
	miss := asPropsMiss(t, err)
	if miss.Code != badArgs || miss.Detail != "p: nothex is not a 64-hex node token" {
		t.Errorf("malformed: %+v", miss)
	}
}

func TestSetPropertiesRefusesANodeTargetMissingFromTheDictionary(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := mintNote(t, fixture, "N", nil)
	before := len(fixture.Admits)
	_, err := SetProperties(
		bg(),
		fixture,
		scope,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop(testChildof, node(hex64("e")))}},
	)
	miss := asPropsMiss(t, err)
	if miss.Code != badArgs || !strings.Contains(miss.Detail, hex64("e")) || len(fixture.Admits) != before {
		t.Fatalf("miss = %+v", miss)
	}
}

func TestSetPropertiesSurfacesARefusedBatchAsAdmitRefused(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	ident := mintNote(t, d, "N", nil)
	d.RefuseAll([]any{map[string]any{testReason: testShape}})
	_, err := SetProperties(
		bg(),
		d,
		scope,
		nil,
		SetPropertiesInput{ContainerID: ident, Properties: []Property{prop("p", lit("v"))}},
	)
	miss := asPropsMiss(t, err)
	if miss.Code != admitRefused || !strings.Contains(miss.Detail, "refused the property batch") {
		t.Fatalf("miss = %+v", miss)
	}
	same(t, miss.Violations, []any{map[string]any{testReason: testShape}})
}

func TestSetPropertiesDialFaults(t *testing.T) {
	t.Parallel()
	var ident, target string
	build := func() *chaosdial.Fixture {
		f := chaosdial.NewFixture()
		ident, target = mintNote(t, f, "N", nil), mintNote(t, f, "T", nil)

		return f
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := SetProperties(bg(), d, scope, NewFixtureTagStore(), SetPropertiesInput{
			ContainerID: ident,
			Properties:  []Property{prop("status", lit("seed")), prop(testChildof, node(target))},
			Tags:        []string{"x"},
			Frontmatter: new("a: 1"),
		})

		return err
	})
}

func TestSetPropertiesRetractDialFaults(t *testing.T) {
	t.Parallel()
	var ident, target string
	var store *FixtureTagStore
	build := func() *chaosdial.Fixture {
		fixture := chaosdial.NewFixture()
		store = NewFixtureTagStore()
		ident, target = mintNote(t, fixture, "N", store), mintNote(t, fixture, "T", store)
		setProps(
			t,
			fixture,
			store,
			SetPropertiesInput{ContainerID: ident, Properties: []Property{prop(testChildof, node(target))}, Tags: []string{"a"}},
		)

		return fixture
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := SetProperties(bg(), d, scope, store, SetPropertiesInput{
			ContainerID: ident, Properties: []Property{prop(testChildof, node(target))}, Tags: []string{"a"}, Retract: true,
		})

		return err
	})
}

func TestSetPropertiesTagStoreFaults(t *testing.T) {
	t.Parallel()
	var fixture *chaosdial.Fixture
	var ident string
	setup := func() TagStore {
		fixture = chaosdial.NewFixture()
		store := NewFixtureTagStore()
		ident = mintNote(t, fixture, "N", store)

		return store
	}
	sweepTagFaults(t, setup, func(ts TagStore) error {
		_, err := SetProperties(bg(), fixture, scope, ts, SetPropertiesInput{ContainerID: ident, Tags: []string{"a"}})

		return err
	})
	retractSetup := func() TagStore {
		store := setup()
		setProps(t, fixture, store, SetPropertiesInput{ContainerID: ident, Tags: []string{"a"}})

		return store
	}
	sweepTagFaults(t, retractSetup, func(ts TagStore) error {
		_, err := SetProperties(
			bg(),
			fixture,
			scope,
			ts,
			SetPropertiesInput{ContainerID: ident, Tags: []string{"a"}, Retract: true},
		)

		return err
	})
}

func TestFrontmatterOf(t *testing.T) {
	t.Parallel()
	if _, ok := FrontmatterOf(nil); ok {
		t.Fatal("no edges")
	}
	if _, ok := FrontmatterOf([]chaosdial.NodeEdge{{Predicate: Frontmatter, Value: "x", IsNode: true}}); ok {
		t.Fatal("a node edge is not the YAML")
	}
	got, ok := FrontmatterOf([]chaosdial.NodeEdge{
		{Predicate: testOther, Value: "z"},
		{Predicate: Frontmatter, Value: "a: 1"},
	})
	if !ok || got != "a: 1" {
		t.Fatalf("got %q, %v", got, ok)
	}
}

func TestWithFrontmatter(t *testing.T) {
	t.Parallel()
	cases := []struct {
		md   string
		yaml *string
		want string
	}{
		{testT, nil, testT},
		{testT, new("a: 1"), "---\na: 1\n---\n\n# T"},
		{"", new("a: 1"), "---\na: 1\n---"},
		{"---\nb: 2\n---\n\n# T", new("a: 1"), "---\nb: 2\n---\n\n# T"},
		{"---", new("a: 1"), "---"},
	}
	for _, c := range cases {
		if got := WithFrontmatter(c.md, c.yaml); got != c.want {
			t.Errorf("WithFrontmatter(%q) = %q, want %q", c.md, got, c.want)
		}
	}
}

const testStatusSeed = "status=seed"

const testReason = "reason"

const testFff = "#fff"

const testT = "# T"
