package notes

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func lit(v string) PropertyValue  { return PropertyValue{Literal: &v} }
func node(v string) PropertyValue { return PropertyValue{Node: &v} }

func prop(predicate string, values ...PropertyValue) Property {
	return Property{Predicate: predicate, Values: values}
}

func setProps(t *testing.T, d chaosdial.Dial, store TagStore, in SetPropertiesInput) SetPropertiesResult {
	t.Helper()
	r, err := SetProperties(bg, d, scope, store, in)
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
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	id := mintNote(t, d, "Brain Soup/A", store)
	target := mintNote(t, d, "Brain Soup/Target", store)
	before := len(d.Admits)
	fm := "status: seed\nup: \"[[Target]]\""
	r := setProps(t, d, store, SetPropertiesInput{
		ContainerID: id,
		Properties:  []Property{prop("status", lit("seed")), prop("childOf", node(target))},
		Tags:        []string{"Interest/Health"},
		Frontmatter: &fm,
	})
	if r.NodeID != id {
		t.Fatalf("node_id = %s", r.NodeID)
	}
	same(t, sorted(r.Added), sorted([]string{"status=seed", "childOf=" + target, "frontmatter=" + fm}))
	same(t, r.Removed, []string{})
	same(t, r.TagsAdded, []string{"#interest/health"})
	same(t, r.TagsSkipped, []string{})
	if r.Tx == nil {
		t.Fatal("tx is set when an edge batch landed")
	}
	if len(d.Admits)-before != 2 || d.Admits[before].Scope != scope {
		t.Fatalf("admits = %d from %d, scope %q", len(d.Admits), before, d.Admits[before].Scope)
	}
	edges, _ := d.Edges(bg, id)
	i := slices.IndexFunc(edges, func(e chaosdial.NodeEdge) bool { return e.Predicate == "childOf" })
	if !edges[i].IsNode || edges[i].Value != target {
		t.Fatalf("childOf edge = %+v", edges[i])
	}
	rows, _ := store.ByNode(bg, id)
	same(t, rows, []TagRow{{"#interest/health", SourceExplicit}})
}

func TestSetPropertiesIsIdempotent(t *testing.T) {
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	id := mintNote(t, d, "N", store)
	fm := "status: seed"
	in := SetPropertiesInput{
		ContainerID: id,
		Properties:  []Property{prop("status", lit("seed")), prop("atoms", lit("a"), lit("b"))},
		Tags:        []string{"x"},
		Frontmatter: &fm,
	}
	setProps(t, d, store, in)
	before := len(d.Admits)
	again := setProps(t, d, store, in)
	if len(d.Admits) != before {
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
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{
		prop("status", lit("seed")), prop("keep", lit("me")), prop("atoms", lit("a"), lit("b")),
	}})
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{
		prop("status", lit("grown")), prop("atoms", lit("b"), lit("c")),
	}})
	same(t, sorted(r.Added), []string{"atoms=c", "status=grown"})
	same(t, sorted(r.Removed), []string{"atoms=a", "status=seed"})
	same(t, valuesOf(t, d, id, "status"), []string{"grown"})
	same(t, valuesOf(t, d, id, "atoms"), []string{"b", "c"})
	same(t, valuesOf(t, d, id, "keep"), []string{"me"})
}

func TestSetPropertiesALiteralNeverEqualsANodeEdge(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	target := mintNote(t, d, "T", nil)
	setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("up", lit(target))}})
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("up", node(target))}})
	same(t, r.Added, []string{"up=" + target})
	same(t, r.Removed, []string{"up=" + target})
	edges, _ := d.Edges(bg, id)
	isNode := []bool{}
	for _, e := range edges {
		if e.Predicate == "up" {
			isNode = append(isNode, e.IsNode)
		}
	}
	same(t, isNode, []bool{true})
}

func TestSetPropertiesAnUpgradedLinkSwapsItsLiteral(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	target := mintNote(t, d, "T", nil)
	setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("childOf", lit("[[T]]"))}})
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("childOf", node(target))}})
	same(t, r.Removed, []string{"childOf=[[T]]"})
	same(t, valuesOf(t, d, id, "childOf"), []string{target})
}

func TestSetPropertiesRemovesADroppedNodeEdge(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	a := mintNote(t, d, "A", nil)
	setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("childOf", node(a))}})
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("childOf", lit("[[A]]"))}})
	same(t, r.Removed, []string{"childOf=" + a})
	edges, _ := d.Edges(bg, id)
	left := []chaosdial.NodeEdge{}
	for _, e := range edges {
		if e.Predicate == "childOf" {
			left = append(left, e)
		}
	}
	if len(left) != 1 || left[0].IsNode {
		t.Fatalf("left = %+v", left)
	}
}

func TestSetPropertiesMergesEntriesForOnePredicate(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("p", lit("1")), prop("p", lit("2"))}})
	same(t, valuesOf(t, d, id, "p"), []string{"1", "2"})
}

func TestSetPropertiesFrontmatterReplacesTheStandingYAML(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Frontmatter: ptr("a: 1")})
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Frontmatter: ptr("a: 2")})
	same(t, r.Removed, []string{"frontmatter=a: 1"})
	edges, _ := d.Edges(bg, id)
	got, ok := FrontmatterOf(edges)
	if !ok || got != "a: 2" {
		t.Fatalf("frontmatter = %q, %v", got, ok)
	}
}

func TestSetPropertiesComparesInstantsAsInstants(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("updated", lit("2026-01-01T00:00:00Z"))}})
	before := len(d.Admits)
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("updated", lit("2026-01-01T05:00:00+05:00"))}})
	same(t, r.Added, []string{})
	same(t, r.Removed, []string{})
	if len(d.Admits) != before {
		t.Fatal("the same instant in another offset writes nothing")
	}
	r = setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("updated", lit("2026-02-01T00:00:00Z"))}})
	if len(r.Added) != 1 || len(r.Removed) != 1 {
		t.Fatalf("a different instant swaps: %+v", r)
	}
	if got := valuesOf(t, d, id, "updated"); len(got) != 1 {
		t.Fatalf("updated = %v", got)
	}
}

func TestSetPropertiesRetractRemovesExactlyTheNamedValuesAndExplicitTags(t *testing.T) {
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	id := mintNote(t, d, "N", store)
	target := mintNote(t, d, "T", store)
	setProps(t, d, store, SetPropertiesInput{
		ContainerID: id,
		Properties:  []Property{prop("status", lit("seed")), prop("childOf", node(target)), prop("keep", lit("me"))},
		Tags:        []string{"a", "b"},
		Frontmatter: ptr("y: 1"),
	})
	r := setProps(t, d, store, SetPropertiesInput{
		ContainerID: id,
		Properties:  []Property{prop("status", lit("seed"), lit("absent")), prop("childOf", node(target))},
		Tags:        []string{"a", "#never"},
		Frontmatter: ptr("y: 1"),
		Retract:     true,
	})
	same(t, r.Added, []string{})
	same(t, sorted(r.Removed), sorted([]string{"status=seed", "childOf=" + target, "frontmatter=y: 1"}))
	same(t, r.TagsRemoved, []string{"#a"})
	same(t, r.TagsAdded, []string{})
	same(t, valuesOf(t, d, id, "status"), []string{})
	same(t, valuesOf(t, d, id, "childOf"), []string{})
	same(t, valuesOf(t, d, id, "keep"), []string{"me"})
	same(t, valuesOf(t, d, id, "hasTag"), []string{"#b"})
	rows, _ := store.ByNode(bg, id)
	same(t, rows, []TagRow{{"#b", SourceExplicit}})
}

func TestSetPropertiesRetractNeverTakesAnInlineTag(t *testing.T) {
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	id := mintNote(t, d, "N", store)
	_ = store.Upsert(bg, id, "#inline", SourceInline)
	before := len(d.Admits)
	r := setProps(t, d, store, SetPropertiesInput{ContainerID: id, Tags: []string{"inline"}, Retract: true})
	same(t, r.TagsRemoved, []string{})
	if len(d.Admits) != before {
		t.Fatal("nothing to retract, nothing admitted")
	}
	rows, _ := store.ByNode(bg, id)
	same(t, rows, []TagRow{{"#inline", SourceInline}})
}

func TestSetPropertiesARefusedTagRetractionIsReturned(t *testing.T) {
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	id := mintNote(t, d, "N", store)
	setProps(t, d, store, SetPropertiesInput{ContainerID: id, Tags: []string{"a"}})
	d.RefuseAll([]any{map[string]any{"reason": "no"}})
	_, err := SetProperties(bg, d, scope, store, SetPropertiesInput{ContainerID: id, Tags: []string{"a"}, Retract: true})
	var ce *chaosdial.Error
	if !errors.As(err, &ce) || ce.Code != chaosdial.CodeAdmitRefused || !strings.Contains(ce.Msg, "refused the tag retraction") {
		t.Fatalf("error = %v", err)
	}
}

func TestSetPropertiesRetractSkipsTheTargetCheck(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	r := setProps(t, d, nil, SetPropertiesInput{
		ContainerID: id,
		Properties:  []Property{prop("childOf", node(hex64("a")))},
		Retract:     true,
	})
	same(t, r.Removed, []string{})
}

func TestSetPropertiesSkipsJunkAndBlankTags(t *testing.T) {
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	id := mintNote(t, d, "N", store)
	r := setProps(t, d, store, SetPropertiesInput{ContainerID: id, Tags: []string{"#fff", "real", "  ", "#FFF"}})
	same(t, r.TagsAdded, []string{"#real"})
	same(t, r.TagsSkipped, []string{"#fff"})
}

func TestSetPropertiesWithoutATagStoreWritesNoTags(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Tags: []string{"a"}})
	same(t, r.TagsAdded, []string{})
	same(t, valuesOf(t, d, id, "hasTag"), []string{})
}

func TestSetPropertiesRefusesANodeThatIsNotANote(t *testing.T) {
	d := chaosdial.NewFixture()
	_, err := SetProperties(bg, d, scope, nil, SetPropertiesInput{ContainerID: hex64("c"), Properties: []Property{prop("p", lit("v"))}})
	miss := asPropsMiss(t, err)
	if miss.Code != "not_a_note" || miss.Detail != hex64("c")+" is not a node of kind Note" {
		t.Fatalf("miss = %+v", miss)
	}
	if miss.Error() != "not_a_note: "+miss.Detail {
		t.Fatalf("Error() = %q", miss.Error())
	}
	if len(d.Admits) != 0 {
		t.Fatal("nothing admitted")
	}
}

func TestSetPropertiesAcceptsAGovernanceTypedNote(t *testing.T) {
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	made, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "Law/Rule", Type: ptr("Governance")}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := setProps(t, d, store, SetPropertiesInput{
		ContainerID: made.NodeID,
		Properties:  []Property{prop("status", lit("law"))},
		Tags:        []string{"Governance/Core"},
		Frontmatter: ptr("status: law"),
	})
	same(t, sorted(r.Added), []string{"frontmatter=status: law", "status=law"})
	same(t, valuesOf(t, d, made.NodeID, "status"), []string{"law"})
	same(t, valuesOf(t, d, made.NodeID, "hasType"), []string{"Governance"})
	same(t, r.TagsAdded, []string{})
	same(t, r.TagsSkipped, []string{"#governance/core"})
	same(t, valuesOf(t, d, made.NodeID, "hasTag"), []string{})
	rows, _ := store.ByNode(bg, made.NodeID)
	same(t, rows, []TagRow{})
}

func TestSetPropertiesANoteWithoutAHasNameIsStillANote(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "Drifted", nil)
	if _, err := d.Admit(bg, []chaosdial.Op{chaosdial.OpRemove(id, "hasName", chaosdial.Literal("Drifted"), "")}, scope, nil); err != nil {
		t.Fatal(err)
	}
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("p", lit("v"))}})
	same(t, r.Added, []string{"p=v"})
}

func TestSetPropertiesReadsTheKindOffTheRowThatEchoesTheRef(t *testing.T) {
	id, other := hex64("a"), hex64("c")
	d := &refsStub{Fixture: chaosdial.NewFixture(), rows: map[string]chaosdial.NodeRefRow{other: {Ref: id, Label: "N", Kind: "Note"}}}
	r := setProps(t, d, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("p", lit("v"))}})
	same(t, r.Added, []string{"p=v"})
}

func TestSetPropertiesStillRefusesANonNoteWhateverItsHasType(t *testing.T) {
	d := chaosdial.NewFixture()
	id := hex64("e")
	if _, err := d.Admit(bg, []chaosdial.Op{
		chaosdial.OpAdd(id, "hasName", chaosdial.Literal("Law/Imposter")),
		chaosdial.OpAdd(id, "hasType", chaosdial.Literal("Governance")),
	}, scope, nil); err != nil {
		t.Fatal(err)
	}
	_, err := SetProperties(bg, d, scope, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("p", lit("v"))}})
	if asPropsMiss(t, err).Code != "not_a_note" || len(d.Admits) != 1 {
		t.Fatalf("error = %v, admits = %d", err, len(d.Admits))
	}
}

func TestSetPropertiesRefusesBadArgumentsBeforeAnyRead(t *testing.T) {
	d := chaosdial.NewFixture()
	for _, predicate := range []string{"hasName", "frontmatter", "title", "", " p", "p "} {
		_, err := SetProperties(bg, d, scope, nil, SetPropertiesInput{ContainerID: hex64("c"), Properties: []Property{prop(predicate, lit("v"))}})
		if miss := asPropsMiss(t, err); miss.Code != "bad_args" {
			t.Errorf("%q: code = %s", predicate, miss.Code)
		}
	}
	_, err := SetProperties(bg, d, scope, nil, SetPropertiesInput{ContainerID: hex64("c"), Properties: []Property{prop(" p", lit("v"))}})
	if got := asPropsMiss(t, err).Detail; got != `predicate " p" must be non-empty and untrimmed` {
		t.Errorf("detail = %q", got)
	}
	_, err = SetProperties(bg, d, scope, nil, SetPropertiesInput{ContainerID: hex64("c"), Properties: []Property{prop("hasName", lit("v"))}})
	if got := asPropsMiss(t, err).Detail; got != "hasName is reserved — another writer owns it" {
		t.Errorf("detail = %q", got)
	}
	for _, name := range []string{Frontmatter, HasTag} {
		if _, reserved := ReservedPredicates[name]; !reserved {
			t.Errorf("%s is reserved", name)
		}
	}
	if _, reserved := ReservedPredicates["status"]; reserved {
		t.Error("status is free")
	}
	if len(d.Admits) != 0 {
		t.Fatal("no reads reach admit")
	}
}

func TestSetPropertiesRefusesAnEmptyLiteralAndAMalformedNode(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	for name, v := range map[string]PropertyValue{"empty": lit(""), "unset": {}} {
		_, err := SetProperties(bg, d, scope, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("p", v)}})
		if miss := asPropsMiss(t, err); miss.Code != "bad_args" || miss.Detail != "p: empty literal" {
			t.Errorf("%s: %+v", name, miss)
		}
	}
	_, err := SetProperties(bg, d, scope, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("p", node("nothex"))}})
	if miss := asPropsMiss(t, err); miss.Code != "bad_args" || miss.Detail != "p: nothex is not a 64-hex node token" {
		t.Errorf("malformed: %+v", miss)
	}
}

func TestSetPropertiesRefusesANodeTargetMissingFromTheDictionary(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	before := len(d.Admits)
	_, err := SetProperties(bg, d, scope, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("childOf", node(hex64("e")))}})
	miss := asPropsMiss(t, err)
	if miss.Code != "bad_args" || !strings.Contains(miss.Detail, hex64("e")) || len(d.Admits) != before {
		t.Fatalf("miss = %+v", miss)
	}
}

func TestSetPropertiesSurfacesARefusedBatchAsAdmitRefused(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "N", nil)
	d.RefuseAll([]any{map[string]any{"reason": "shape"}})
	_, err := SetProperties(bg, d, scope, nil, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("p", lit("v"))}})
	miss := asPropsMiss(t, err)
	if miss.Code != "admit_refused" || !strings.Contains(miss.Detail, "refused the property batch") {
		t.Fatalf("miss = %+v", miss)
	}
	same(t, miss.Violations, []any{map[string]any{"reason": "shape"}})
}

func TestSetPropertiesDialFaults(t *testing.T) {
	var id, target string
	build := func() *chaosdial.Fixture {
		f := chaosdial.NewFixture()
		id, target = mintNote(t, f, "N", nil), mintNote(t, f, "T", nil)
		return f
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := SetProperties(bg, d, scope, NewFixtureTagStore(), SetPropertiesInput{
			ContainerID: id,
			Properties:  []Property{prop("status", lit("seed")), prop("childOf", node(target))},
			Tags:        []string{"x"},
			Frontmatter: ptr("a: 1"),
		})
		return err
	})
}

func TestSetPropertiesRetractDialFaults(t *testing.T) {
	var id, target string
	var store *FixtureTagStore
	build := func() *chaosdial.Fixture {
		f := chaosdial.NewFixture()
		store = NewFixtureTagStore()
		id, target = mintNote(t, f, "N", store), mintNote(t, f, "T", store)
		setProps(t, f, store, SetPropertiesInput{ContainerID: id, Properties: []Property{prop("childOf", node(target))}, Tags: []string{"a"}})
		return f
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := SetProperties(bg, d, scope, store, SetPropertiesInput{
			ContainerID: id, Properties: []Property{prop("childOf", node(target))}, Tags: []string{"a"}, Retract: true,
		})
		return err
	})
}

func TestSetPropertiesTagStoreFaults(t *testing.T) {
	var d *chaosdial.Fixture
	var id string
	setup := func() TagStore {
		d = chaosdial.NewFixture()
		store := NewFixtureTagStore()
		id = mintNote(t, d, "N", store)
		return store
	}
	sweepTagFaults(t, setup, func(ts TagStore) error {
		_, err := SetProperties(bg, d, scope, ts, SetPropertiesInput{ContainerID: id, Tags: []string{"a"}})
		return err
	})
	retractSetup := func() TagStore {
		store := setup()
		setProps(t, d, store, SetPropertiesInput{ContainerID: id, Tags: []string{"a"}})
		return store
	}
	sweepTagFaults(t, retractSetup, func(ts TagStore) error {
		_, err := SetProperties(bg, d, scope, ts, SetPropertiesInput{ContainerID: id, Tags: []string{"a"}, Retract: true})
		return err
	})
}

func TestFrontmatterOf(t *testing.T) {
	if _, ok := FrontmatterOf(nil); ok {
		t.Fatal("no edges")
	}
	if _, ok := FrontmatterOf([]chaosdial.NodeEdge{{Predicate: Frontmatter, Value: "x", IsNode: true}}); ok {
		t.Fatal("a node edge is not the YAML")
	}
	got, ok := FrontmatterOf([]chaosdial.NodeEdge{
		{Predicate: "other", Value: "z"},
		{Predicate: Frontmatter, Value: "a: 1"},
	})
	if !ok || got != "a: 1" {
		t.Fatalf("got %q, %v", got, ok)
	}
}

func TestWithFrontmatter(t *testing.T) {
	cases := []struct {
		md   string
		yaml *string
		want string
	}{
		{"# T", nil, "# T"},
		{"# T", ptr("a: 1"), "---\na: 1\n---\n\n# T"},
		{"", ptr("a: 1"), "---\na: 1\n---"},
		{"---\nb: 2\n---\n\n# T", ptr("a: 1"), "---\nb: 2\n---\n\n# T"},
		{"---", ptr("a: 1"), "---"},
	}
	for _, c := range cases {
		if got := WithFrontmatter(c.md, c.yaml); got != c.want {
			t.Errorf("WithFrontmatter(%q) = %q, want %q", c.md, got, c.want)
		}
	}
}
