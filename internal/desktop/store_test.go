package desktop

import (
	"context"
	"os"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/tree"
)

func quiet() Options { return Options{NoWatch: true} }

type splitDial struct{ *countingDial }

func (splitDial) FindByName(context.Context, string, string) ([]string, error) {
	return []string{strings.Repeat("a", 64), strings.Repeat("b", 64)}, nil
}

func TestAContainerNameTwoNodesAnswerToIsRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.store.facet.Dial = splitDial{r.dial}
	admits := len(r.dial.Admits)
	_, err := r.store.ReadBody(bg, "split.md")
	wantRefusal(t, err, CodeAmbiguousIdentity, "split.md resolves to 2 containers")
	if len(r.dial.Admits) != admits {
		t.Fatal("the refusal admitted something")
	}
}

func TestASecondStoreOverTheSameEngineFindsTheOneContainer(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.save(t, "one.md", "alpha")
	again := New(r.root, r.store.Facet(), quiet())
	defer again.Close()
	got, err := again.ReadBody(bg, "one.md")
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, got, "alpha")
}

func TestAMissingFileReadsAsAnEmptyBody(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	if got := r.body(t, "nothing.md"); len(got) != 0 {
		t.Fatalf("sections = %v", got)
	}
}

func TestSaveBodyWritesTheEngineAndProjectsTheFile(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.save(t, testNoteMd, "alpha", "beta")
	before := rig.body(t, testNoteMd)
	wantTexts(t, before, "alpha", "beta")
	if got := rig.read(t, testNoteMd); got != "alpha\n\nbeta" {
		t.Fatalf("file = %q", got)
	}
	rig.save(t, testNoteMd, "alpha", "beta")
	after := rig.body(t, testNoteMd)
	for i := range before {
		if before[i].ID != after[i].ID {
			t.Fatalf("slot %d: %s became %s", i, before[i].ID, after[i].ID)
		}
	}
}

func TestProseDedupesInTheBlobStoreAcrossNotes(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.save(t, testAMd, "shared paragraph")
	r.save(t, "b.md", "shared paragraph")
	if r.blobs.Size() != 1 {
		t.Fatalf("blobs = %d", r.blobs.Size())
	}
}

func TestAnExternalEditIngestsAsOneBlock(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.save(t, testNoteMd, "one", "two")
	r.write(t, testNoteMd, "rewritten\n\noutside")
	wantTexts(t, r.body(t, testNoteMd), "rewritten\n\noutside")
}

func TestAnExternalEditOverNothingMintsOneBlock(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.write(t, "fresh.md", "line one\r\nline two")
	wantTexts(t, r.body(t, "fresh.md"), "line one\nline two")
}

func TestAnEmptiedFileRemovesTheBlocksAndAnEmptyOneAgreesWithNone(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.save(t, testNoteMd, "one", "two")
	rig.write(t, testNoteMd, "")
	if got := rig.body(t, testNoteMd); len(got) != 0 {
		t.Fatalf("sections = %v", got)
	}
	rig.write(t, "blank.md", "")
	if got := rig.body(t, "blank.md"); len(got) != 0 {
		t.Fatalf("sections = %v", got)
	}
}

func TestADeletedFileEmptiesTheContainerRecoverableFromHistory(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.save(t, testNoteMd, "doomed")
	revs, err := rig.store.ReadRevisions(bg, testNoteMd, DefaultRevisionLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(rig.path(testNoteMd)); err != nil {
		t.Fatal(err)
	}
	if got := rig.body(t, testNoteMd); len(got) != 0 {
		t.Fatalf("sections = %v", got)
	}
	at, err := rig.store.ReadRevisionAt(bg, testNoteMd, revs[0].Revision)
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, at, "doomed")
	if got := rig.body(t, testNoteMd); len(got) != 0 {
		t.Fatal("a second read of the deleted file found a body")
	}
}

func TestEditSectionUpdatesOneBlockAndRefusesAStaleID(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.save(t, testNoteMd, "a", "b")
	first := rig.body(t, testNoteMd)[0]
	edited, err := rig.store.EditSection(bg, testNoteMd, first.ID, "A!")
	if err != nil {
		t.Fatal(err)
	}
	if edited.ID != first.ID || edited.Text != "A!" {
		t.Fatalf("edited = %+v", edited)
	}
	if got := rig.read(t, testNoteMd); got != "A!\n\nb" {
		t.Fatalf("file = %q", got)
	}
	same, err := rig.store.EditSection(bg, testNoteMd, first.ID, "A!")
	if err != nil || same.Text != "A!" {
		t.Fatalf("a no-op edit: %+v, %v", same, err)
	}
	_, err = rig.store.EditSection(bg, testNoteMd, strings.Repeat("ff", 32), "x")
	wantRefusal(t, err, CodeStaleSection, "is not part of node note.md")
	_, err = rig.store.EditSection(bg, "../x.md", first.ID, "x")
	wantRefusal(t, err, CodeInvalidPath, "escapes")
}

func TestApplySectionOpsMapsEveryOpOntoTreeOps(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.save(t, testNoteMd, "keep", "drop")
	body := rig.body(t, testNoteMd)
	keep, drop := body[0], body[1]
	res, err := rig.store.ApplySectionOps(bg, testNoteMd, []SectionOp{
		{Op: OpUpdate, SectionID: keep.ID, Text: "kept, edited"},
		{Op: OpDelete, SectionID: drop.ID},
		{Op: OpAdd, Text: "fresh tail", OrderKey: new("zz")},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, res.Sections, "kept, edited", "fresh tail")
	if len(res.Applied) != 3 || res.Applied[0].ID != keep.ID || res.Applied[2].ID == "" {
		t.Fatalf("applied = %+v", res.Applied)
	}
	if got := rig.read(t, testNoteMd); got != "kept, edited\n\nfresh tail" {
		t.Fatalf("file = %q", got)
	}
}

func TestApplySectionOpsReordersAndMovesAnUpdatedSection(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.save(t, testNoteMd, "one", "two")
	body := r.body(t, testNoteMd)
	res, err := r.store.ApplySectionOps(bg, testNoteMd, []SectionOp{
		{Op: OpUpdate, SectionID: body[0].ID, Text: "one!", OrderKey: new("zz")},
		{Op: OpReorder, SectionID: body[1].ID, OrderKey: new("aa")},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, res.Sections, "two", "one!")
	if res.Applied[0].OrderKey != "zz" || res.Applied[1].OrderKey != "aa" {
		t.Fatalf("applied = %+v", res.Applied)
	}
}

func TestApplySectionOpsRefusesAStaleSectionWholesale(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.save(t, testNoteMd, "one")
	body := rig.body(t, testNoteMd)
	for _, sectionOp := range []SectionOp{
		{Op: OpUpdate, SectionID: testNonesuch, Text: "x"},
		{Op: OpDelete, SectionID: testNonesuch},
		{Op: OpReorder, SectionID: testNonesuch, OrderKey: new("a")},
	} {
		_, err := rig.store.ApplySectionOps(
			bg,
			testNoteMd,
			[]SectionOp{{Op: OpUpdate, SectionID: body[0].ID, Text: "changed"}, sectionOp},
		)
		wantRefusal(t, err, CodeStaleSection, "section nonesuch is not part of node note.md")
	}
	wantTexts(t, rig.body(t, testNoteMd), "one")
	_, err := rig.store.ApplySectionOps(bg, "bad.png", nil)
	if err == nil {
		t.Fatal("a non-markdown path was applied to")
	}
}

func TestApplySectionOpsWithNothingToDoWritesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.save(t, testNoteMd, "one")
	res, err := r.store.ApplySectionOps(bg, testNoteMd, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, res.Sections, "one")
	if len(res.Applied) != 0 {
		t.Fatalf("applied = %+v", res.Applied)
	}
}

func TestHistoryListsEngineTransactionsAndReconstructsAsOf(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.save(t, testNoteMd, "v1")
	rig.save(t, testNoteMd, "v2")
	revs, err := rig.store.ReadRevisions(bg, testNoteMd, DefaultRevisionLimit)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) < 2 {
		t.Fatalf("revisions = %+v", revs)
	}
	if revs[0].Kind != "save" || revs[0].Sections != 1 || revs[0].KafkaOffset != nil {
		t.Fatalf("revision = %+v", revs[0])
	}
	oldest := revs[len(revs)-1]
	at, err := rig.store.ReadRevisionAt(bg, testNoteMd, oldest.Revision)
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, at, "v1")
}

func TestRevisionLimitsCountFromTheNewest(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.save(t, testNoteMd, "v1")
	rig.save(t, testNoteMd, "v2")
	all, _ := rig.store.ReadRevisions(bg, testNoteMd, DefaultRevisionLimit)
	one, _ := rig.store.ReadRevisions(bg, testNoteMd, 1)
	none, _ := rig.store.ReadRevisions(bg, testNoteMd, 0)
	dropOldest, _ := rig.store.ReadRevisions(bg, testNoteMd, -1)
	over, _ := rig.store.ReadRevisions(bg, testNoteMd, 1000)
	if len(one) != 1 || one[0].Revision != all[0].Revision {
		t.Fatalf("limit 1 = %+v", one)
	}
	if len(none) != 0 || len(over) != len(all) || len(dropOldest) != len(all)-1 {
		t.Fatalf("none %d over %d dropOldest %d of %d", len(none), len(over), len(dropOldest), len(all))
	}
	_, err := rig.store.ReadRevisions(bg, "../x.md", 1)
	if err == nil {
		t.Fatal("an escaping path was read")
	}
}

func TestReadRevisionAtAnswersEmptyForWhatIsNoRevision(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.save(t, testNoteMd, "v1")
	for _, revision := range []string{"", testNonesuch, "+", "-"} {
		got, err := rig.store.ReadRevisionAt(bg, testNoteMd, revision)
		if err != nil || len(got) != 0 {
			t.Fatalf("revision %q: %v, %v", revision, got, err)
		}
	}
	_, err := rig.store.ReadRevisionAt(bg, "bad.png", "1")
	if err == nil {
		t.Fatal("a non-markdown path was read")
	}
}

func TestParseIntReadsTheLeadingInteger(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]int64{"12": 12, " 7 ": 7, "-3": -3, "+4": 4, "9abc": 9, "0": 0} {
		got, ok := parseInt(text)
		if !ok || got != want {
			t.Errorf("parseInt(%q) = %d, %v; want %d", text, got, ok, want)
		}
	}
	for _, text := range []string{"", "abc", "+", "-", " "} {
		if _, ok := parseInt(text); ok {
			t.Errorf("parseInt(%q) parsed", text)
		}
	}
}

func TestHasBodyCountsBlocksPerNodeAndZeroForTheAbsent(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.save(t, "yes.md", "x", "y")
	counts, err := r.store.HasBody(bg, []string{"yes.md", "no.md", "../bad.md"})
	if err != nil {
		t.Fatal(err)
	}
	if counts["yes.md"] != 2 || counts["no.md"] != 0 || counts["../bad.md"] != 0 || len(counts) != 3 {
		t.Fatalf("counts = %v", counts)
	}
}

func TestScanIngestsAPreExistingWorkingTree(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.write(t, "seeded.md", "was here first")
	rig.write(t, "sub/deeper.md", "nested")
	rig.write(t, ".hidden/skip.md", "hidden")
	rig.write(t, "notes.txt", "not a body")
	rig.store.Scan(bg)
	if _, found, _ := rig.blobs.FindByContent(bg, "was here first"); !found {
		t.Fatal("seeded.md was not ingested")
	}
	if _, found, _ := rig.blobs.FindByContent(bg, "nested"); !found {
		t.Fatal("sub/deeper.md was not ingested")
	}
	for _, skipped := range []string{"hidden", "not a body"} {
		if _, found, _ := rig.blobs.FindByContent(bg, skipped); found {
			t.Fatalf("%q was ingested", skipped)
		}
	}
	wantTexts(t, rig.body(t, "seeded.md"), "was here first")
}

func TestAScanThatIsCancelledStopsAtOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.write(t, testAMd, "never ingested")
	ctx, cancel := context.WithCancel(bg)
	cancel()
	r.store.Scan(ctx)
	if _, found, _ := r.blobs.FindByContent(bg, "never ingested"); found {
		t.Fatal("a cancelled scan ingested a file")
	}
}

func TestPathsThatEscapeOrAreNotMarkdownAreRefused(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	for ident, want := range map[string]string{
		"../escape.md": CodeInvalidPath,
		"/abs.md":      CodeInvalidPath,
		"":             CodeInvalidPath,
		"nul\x00.md":   CodeInvalidPath,
		testBinaryPng:  CodeUnsupportedFile,
		".md":          CodeUnsupportedFile,
		"noext":        CodeUnsupportedFile,
		"a/..":         CodeUnsupportedFile,
	} {
		_, err := rig.store.ReadBody(bg, ident)
		wantRefusal(t, err, want, "")
	}
	for _, ident := range []string{"a/b.md", "a/b.MARKDOWN", ".a.md", testXMd} {
		_, err := resolve(rig.root, ident)
		if ident == testXMd && err == nil {
			t.Errorf("%q resolved", ident)
		}
		if ident != testXMd && err != nil {
			t.Errorf("%q: %v", ident, err)
		}
	}
	_, err := resolve(rig.root, "a/../../x.md")
	if err == nil {
		t.Error("an id climbing out of the root resolved")
	}
}

func TestTagsAreComputedFromTheWorkingTree(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	rig.save(t, testAMd, "hello #focus")
	rig.save(t, "sub/b.md", "#focus #calm")
	tags, err := rig.store.ListTags(bg)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags.Tags) != 2 || tags.Tags[0].Tag != testCalm || tags.Tags[1].Tag != "#focus" || tags.Tags[1].Count != 2 {
		t.Fatalf("tags = %+v", tags.Tags)
	}
	calm, err := rig.store.ListByTag(bg, "calm")
	if err != nil {
		t.Fatal(err)
	}
	if calm.Tag != testCalm || !equalStrings(calm.NodeIDs, []string{"sub/b.md"}) {
		t.Fatalf("calm = %+v", calm)
	}
	none, _ := rig.store.ListByTag(bg, "")
	if none.Tag != "#" || none.NodeIDs == nil || len(none.NodeIDs) != 0 {
		t.Fatalf("none = %+v", none)
	}
}

func TestAnEmptyTreeHasNoTagsAndABodyUnderAFileIsRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	if tags, _ := r.store.ListTags(bg); tags.Tags == nil || len(tags.Tags) != 0 {
		t.Fatalf("tags = %+v", tags.Tags)
	}
	r.write(t, "blocker", "a file where a directory is wanted")
	err := r.store.SaveBody(bg, "blocker/under.md", []tree.SectionInput{{Text: "x"}})
	if err == nil {
		t.Fatal("a body was projected through a file")
	}
}

func TestRootAndFacetAreWhatTheStoreWasBuiltOver(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	if r.store.Root() != r.root || r.store.Facet().Dial == nil {
		t.Fatalf("root %q facet %+v", r.store.Root(), r.store.Facet())
	}
}

const testXMd = "x.md."
