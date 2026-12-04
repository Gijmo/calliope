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
	r := newRig(t, quiet())
	if got := r.body(t, "nothing.md"); len(got) != 0 {
		t.Fatalf("sections = %v", got)
	}
}

func TestSaveBodyWritesTheEngineAndProjectsTheFile(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "alpha", "beta")
	before := r.body(t, "note.md")
	wantTexts(t, before, "alpha", "beta")
	if got := r.read(t, "note.md"); got != "alpha\n\nbeta" {
		t.Fatalf("file = %q", got)
	}
	r.save(t, "note.md", "alpha", "beta")
	after := r.body(t, "note.md")
	for i := range before {
		if before[i].ID != after[i].ID {
			t.Fatalf("slot %d: %s became %s", i, before[i].ID, after[i].ID)
		}
	}
}

func TestProseDedupesInTheBlobStoreAcrossNotes(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "a.md", "shared paragraph")
	r.save(t, "b.md", "shared paragraph")
	if r.blobs.Size() != 1 {
		t.Fatalf("blobs = %d", r.blobs.Size())
	}
}

func TestAnExternalEditIngestsAsOneBlock(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "one", "two")
	r.write(t, "note.md", "rewritten\n\noutside")
	wantTexts(t, r.body(t, "note.md"), "rewritten\n\noutside")
}

func TestAnExternalEditOverNothingMintsOneBlock(t *testing.T) {
	r := newRig(t, quiet())
	r.write(t, "fresh.md", "line one\r\nline two")
	wantTexts(t, r.body(t, "fresh.md"), "line one\nline two")
}

func TestAnEmptiedFileRemovesTheBlocksAndAnEmptyOneAgreesWithNone(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "one", "two")
	r.write(t, "note.md", "")
	if got := r.body(t, "note.md"); len(got) != 0 {
		t.Fatalf("sections = %v", got)
	}
	r.write(t, "blank.md", "")
	if got := r.body(t, "blank.md"); len(got) != 0 {
		t.Fatalf("sections = %v", got)
	}
}

func TestADeletedFileEmptiesTheContainerRecoverableFromHistory(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "doomed")
	revs, err := r.store.ReadRevisions(bg, "note.md", DefaultRevisionLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.path("note.md")); err != nil {
		t.Fatal(err)
	}
	if got := r.body(t, "note.md"); len(got) != 0 {
		t.Fatalf("sections = %v", got)
	}
	at, err := r.store.ReadRevisionAt(bg, "note.md", revs[0].Revision)
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, at, "doomed")
	if got := r.body(t, "note.md"); len(got) != 0 {
		t.Fatal("a second read of the deleted file found a body")
	}
}

func TestEditSectionUpdatesOneBlockAndRefusesAStaleID(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "a", "b")
	first := r.body(t, "note.md")[0]
	edited, err := r.store.EditSection(bg, "note.md", first.ID, "A!")
	if err != nil {
		t.Fatal(err)
	}
	if edited.ID != first.ID || edited.Text != "A!" {
		t.Fatalf("edited = %+v", edited)
	}
	if got := r.read(t, "note.md"); got != "A!\n\nb" {
		t.Fatalf("file = %q", got)
	}
	same, err := r.store.EditSection(bg, "note.md", first.ID, "A!")
	if err != nil || same.Text != "A!" {
		t.Fatalf("a no-op edit: %+v, %v", same, err)
	}
	_, err = r.store.EditSection(bg, "note.md", strings.Repeat("ff", 32), "x")
	wantRefusal(t, err, CodeStaleSection, "is not part of node note.md")
	_, err = r.store.EditSection(bg, "../x.md", first.ID, "x")
	wantRefusal(t, err, CodeInvalidPath, "escapes")
}

func ptr(s string) *string { return &s }

func TestApplySectionOpsMapsEveryOpOntoTreeOps(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "keep", "drop")
	body := r.body(t, "note.md")
	keep, drop := body[0], body[1]
	res, err := r.store.ApplySectionOps(bg, "note.md", []SectionOp{
		{Op: OpUpdate, SectionID: keep.ID, Text: "kept, edited"},
		{Op: OpDelete, SectionID: drop.ID},
		{Op: OpAdd, Text: "fresh tail", OrderKey: ptr("zz")},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, res.Sections, "kept, edited", "fresh tail")
	if len(res.Applied) != 3 || res.Applied[0].ID != keep.ID || res.Applied[2].ID == "" {
		t.Fatalf("applied = %+v", res.Applied)
	}
	if got := r.read(t, "note.md"); got != "kept, edited\n\nfresh tail" {
		t.Fatalf("file = %q", got)
	}
}

func TestApplySectionOpsReordersAndMovesAnUpdatedSection(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "one", "two")
	body := r.body(t, "note.md")
	res, err := r.store.ApplySectionOps(bg, "note.md", []SectionOp{
		{Op: OpUpdate, SectionID: body[0].ID, Text: "one!", OrderKey: ptr("zz")},
		{Op: OpReorder, SectionID: body[1].ID, OrderKey: ptr("aa")},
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
	r := newRig(t, quiet())
	r.save(t, "note.md", "one")
	body := r.body(t, "note.md")
	for _, op := range []SectionOp{
		{Op: OpUpdate, SectionID: "nonesuch", Text: "x"},
		{Op: OpDelete, SectionID: "nonesuch"},
		{Op: OpReorder, SectionID: "nonesuch", OrderKey: ptr("a")},
	} {
		_, err := r.store.ApplySectionOps(bg, "note.md", []SectionOp{{Op: OpUpdate, SectionID: body[0].ID, Text: "changed"}, op})
		wantRefusal(t, err, CodeStaleSection, "section nonesuch is not part of node note.md")
	}
	wantTexts(t, r.body(t, "note.md"), "one")
	if _, err := r.store.ApplySectionOps(bg, "bad.png", nil); err == nil {
		t.Fatal("a non-markdown path was applied to")
	}
}

func TestApplySectionOpsWithNothingToDoWritesNothing(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "one")
	res, err := r.store.ApplySectionOps(bg, "note.md", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, res.Sections, "one")
	if len(res.Applied) != 0 {
		t.Fatalf("applied = %+v", res.Applied)
	}
}

func TestHistoryListsEngineTransactionsAndReconstructsAsOf(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "v1")
	r.save(t, "note.md", "v2")
	revs, err := r.store.ReadRevisions(bg, "note.md", DefaultRevisionLimit)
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
	at, err := r.store.ReadRevisionAt(bg, "note.md", oldest.Revision)
	if err != nil {
		t.Fatal(err)
	}
	wantTexts(t, at, "v1")
}

func TestRevisionLimitsCountFromTheNewest(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "v1")
	r.save(t, "note.md", "v2")
	all, _ := r.store.ReadRevisions(bg, "note.md", DefaultRevisionLimit)
	one, _ := r.store.ReadRevisions(bg, "note.md", 1)
	none, _ := r.store.ReadRevisions(bg, "note.md", 0)
	dropOldest, _ := r.store.ReadRevisions(bg, "note.md", -1)
	over, _ := r.store.ReadRevisions(bg, "note.md", 1000)
	if len(one) != 1 || one[0].Revision != all[0].Revision {
		t.Fatalf("limit 1 = %+v", one)
	}
	if len(none) != 0 || len(over) != len(all) || len(dropOldest) != len(all)-1 {
		t.Fatalf("none %d over %d dropOldest %d of %d", len(none), len(over), len(dropOldest), len(all))
	}
	if _, err := r.store.ReadRevisions(bg, "../x.md", 1); err == nil {
		t.Fatal("an escaping path was read")
	}
}

func TestReadRevisionAtAnswersEmptyForWhatIsNoRevision(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "v1")
	for _, revision := range []string{"", "nonesuch", "+", "-"} {
		got, err := r.store.ReadRevisionAt(bg, "note.md", revision)
		if err != nil || len(got) != 0 {
			t.Fatalf("revision %q: %v, %v", revision, got, err)
		}
	}
	if _, err := r.store.ReadRevisionAt(bg, "bad.png", "1"); err == nil {
		t.Fatal("a non-markdown path was read")
	}
}

func TestParseIntReadsTheLeadingInteger(t *testing.T) {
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
	r := newRig(t, quiet())
	r.write(t, "seeded.md", "was here first")
	r.write(t, "sub/deeper.md", "nested")
	r.write(t, ".hidden/skip.md", "hidden")
	r.write(t, "notes.txt", "not a body")
	r.store.Scan(bg)
	if _, found, _ := r.blobs.FindByContent(bg, "was here first"); !found {
		t.Fatal("seeded.md was not ingested")
	}
	if _, found, _ := r.blobs.FindByContent(bg, "nested"); !found {
		t.Fatal("sub/deeper.md was not ingested")
	}
	for _, skipped := range []string{"hidden", "not a body"} {
		if _, found, _ := r.blobs.FindByContent(bg, skipped); found {
			t.Fatalf("%q was ingested", skipped)
		}
	}
	wantTexts(t, r.body(t, "seeded.md"), "was here first")
}

func TestAScanThatIsCancelledStopsAtOnce(t *testing.T) {
	r := newRig(t, quiet())
	r.write(t, "a.md", "never ingested")
	ctx, cancel := context.WithCancel(bg)
	cancel()
	r.store.Scan(ctx)
	if _, found, _ := r.blobs.FindByContent(bg, "never ingested"); found {
		t.Fatal("a cancelled scan ingested a file")
	}
}

func TestPathsThatEscapeOrAreNotMarkdownAreRefused(t *testing.T) {
	r := newRig(t, quiet())
	for id, want := range map[string]string{
		"../escape.md": CodeInvalidPath,
		"/abs.md":      CodeInvalidPath,
		"":             CodeInvalidPath,
		"nul\x00.md":   CodeInvalidPath,
		"binary.png":   CodeUnsupportedFile,
		".md":          CodeUnsupportedFile,
		"noext":        CodeUnsupportedFile,
		"a/..":         CodeUnsupportedFile,
	} {
		_, err := r.store.ReadBody(bg, id)
		wantRefusal(t, err, want, "")
	}
	for _, id := range []string{"a/b.md", "a/b.MARKDOWN", ".a.md", "x.md."} {
		_, err := resolve(r.root, id)
		if id == "x.md." && err == nil {
			t.Errorf("%q resolved", id)
		}
		if id != "x.md." && err != nil {
			t.Errorf("%q: %v", id, err)
		}
	}
	if _, err := resolve(r.root, "a/../../x.md"); err == nil {
		t.Error("an id climbing out of the root resolved")
	}
}

func TestTagsAreComputedFromTheWorkingTree(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "a.md", "hello #focus")
	r.save(t, "sub/b.md", "#focus #calm")
	tags, err := r.store.ListTags(bg)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags.Tags) != 2 || tags.Tags[0].Tag != "#calm" || tags.Tags[1].Tag != "#focus" || tags.Tags[1].Count != 2 {
		t.Fatalf("tags = %+v", tags.Tags)
	}
	calm, err := r.store.ListByTag(bg, "calm")
	if err != nil {
		t.Fatal(err)
	}
	if calm.Tag != "#calm" || !equalStrings(calm.NodeIDs, []string{"sub/b.md"}) {
		t.Fatalf("calm = %+v", calm)
	}
	none, _ := r.store.ListByTag(bg, "")
	if none.Tag != "#" || none.NodeIDs == nil || len(none.NodeIDs) != 0 {
		t.Fatalf("none = %+v", none)
	}
}

func TestAnEmptyTreeHasNoTagsAndABodyUnderAFileIsRefused(t *testing.T) {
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
	r := newRig(t, quiet())
	if r.store.Root() != r.root || r.store.Facet().Dial == nil {
		t.Fatalf("root %q facet %+v", r.store.Root(), r.store.Facet())
	}
}
