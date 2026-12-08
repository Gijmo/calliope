package desktop

import (
	"errors"
	"reflect"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/tree"
)

func TestDecodeSectionOpsNamesTheFirstMissingFieldOfEachKind(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		op   WireSectionOp
		want string
	}{
		{WireSectionOp{Op: testAdd}, "apply_section_ops: op[0] (add) is missing text."},
		{WireSectionOp{Op: testAdd, Text: new("x")}, "apply_section_ops: op[0] (add) is missing order_key."},
		{WireSectionOp{Op: testUpdate}, "apply_section_ops: op[0] (update) is missing section_id."},
		{WireSectionOp{Op: testUpdate, SectionID: new("s")}, "apply_section_ops: op[0] (update) is missing text."},
		{WireSectionOp{Op: testDelete}, "apply_section_ops: op[0] (delete) is missing section_id."},
		{WireSectionOp{Op: testReorder}, "apply_section_ops: op[0] (reorder) is missing section_id."},
		{WireSectionOp{Op: testReorder, SectionID: new("s")}, "apply_section_ops: op[0] (reorder) is missing order_key."},
		{WireSectionOp{Op: "bogus", SectionID: new("s")}, "apply_section_ops: op[0] (bogus) is missing order_key."},
	} {
		_, err := DecodeSectionOps([]WireSectionOp{testCase.op})
		var field *OpFieldError
		if !errors.As(err, &field) || err.Error() != testCase.want {
			t.Errorf("%+v: err = %v, want %s", testCase.op, err, testCase.want)
		}
	}
	_, err := DecodeSectionOps([]WireSectionOp{{Op: testDelete, SectionID: new("s")}, {Op: testAdd}})
	if err == nil || err.Error() != "apply_section_ops: op[1] (add) is missing text." {
		t.Fatalf("err = %v", err)
	}
}

func TestDecodeSectionOpsKeepsWhatEachKindReads(t *testing.T) {
	t.Parallel()
	got, err := DecodeSectionOps([]WireSectionOp{
		{Op: testAdd, Text: new("t"), OrderKey: new("k")},
		{Op: testUpdate, SectionID: new("s"), Text: new("u"), OrderKey: new("m")},
		{Op: testUpdate, SectionID: new("s"), Text: new("u")},
		{Op: testDelete, SectionID: new("d")},
		{Op: "bogus", SectionID: new("r"), OrderKey: new("z")},
	})
	asserts.NoErr(t, err)
	want := []SectionOp{
		{Op: OpAdd, Text: "t", OrderKey: new("k")},
		{Op: OpUpdate, SectionID: "s", Text: "u", OrderKey: new("m")},
		{Op: OpUpdate, SectionID: "s", Text: "u"},
		{Op: OpDelete, SectionID: "d"},
		{Op: OpReorder, SectionID: "r", OrderKey: new("z")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ops = %+v", got)
	}
}

func TestTheBodyVerbsAnswerTheirWireShapes(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	written, err := WriteBody(bg(), rig.store, testNoteMd, []tree.SectionInput{{Text: "a"}, {Text: "b"}})
	if err != nil || written != (WriteBodyResult{OK: true, Count: 2}) {
		t.Fatalf("write = %+v, %v", written, err)
	}
	read, err := ReadBody(bg(), rig.store, testNoteMd)
	if err != nil || len(read.Sections) != 2 {
		t.Fatalf("read = %+v, %v", read, err)
	}
	applied, err := ApplySectionOps(
		bg(),
		rig.store,
		testNoteMd,
		[]WireSectionOp{{Op: testUpdate, SectionID: &read.Sections[0].ID, Text: new("A")}},
	)
	if err != nil || applied.Sections[0].Text != "A" {
		t.Fatalf("apply = %+v, %v", applied, err)
	}
}

func TestTheBodyRevisionsAnswerTheirWireShapes(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	_, err := WriteBody(bg(), rig.store, testNoteMd, []tree.SectionInput{{Text: "a"}, {Text: "b"}})
	asserts.NoErr(t, err)
	read, err := ReadBody(bg(), rig.store, testNoteMd)
	asserts.NoErr(t, err)
	_, err = ApplySectionOps(
		bg(),
		rig.store,
		testNoteMd,
		[]WireSectionOp{{Op: testUpdate, SectionID: &read.Sections[0].ID, Text: new("A")}},
	)
	asserts.NoErr(t, err)
	revisions, err := ReadBodyRevisions(bg(), rig.store, testNoteMd, nil)
	if err != nil || len(revisions.Revisions) == 0 {
		t.Fatalf("revisions = %+v, %v", revisions, err)
	}
	one := 1
	limited, err := ReadBodyRevisions(bg(), rig.store, testNoteMd, &one)
	if err != nil || len(limited.Revisions) != 1 {
		t.Fatalf("limited = %+v, %v", limited, err)
	}
	at, err := ReadBodyAt(bg(), rig.store, testNoteMd, testNonesuch)
	if err != nil || at.Revision != testNonesuch || at.Sections == nil || len(at.Sections) != 0 {
		t.Fatalf("at = %+v, %v", at, err)
	}
}

func TestTheBodyVerbsPassARefusalThrough(t *testing.T) {
	t.Parallel()
	rig := newRig(t, quiet())
	_, err := ReadBody(bg(), rig.store, "bad.png")
	if err == nil {
		t.Error("read_body of a non-markdown path answered")
	}
	_, err = WriteBody(bg(), rig.store, "bad.png", nil)
	if err == nil {
		t.Error("write_body of a non-markdown path answered")
	}
	_, err = ApplySectionOps(bg(), rig.store, "bad.png", nil)
	if err == nil {
		t.Error("apply_section_ops of a non-markdown path answered")
	}
	_, err = ReadBodyRevisions(bg(), rig.store, "bad.png", nil)
	if err == nil {
		t.Error("read_body_revisions of a non-markdown path answered")
	}
	_, err = ReadBodyAt(bg(), rig.store, "bad.png", "1")
	if err == nil {
		t.Error("read_body_at of a non-markdown path answered")
	}
}

func TestFormatCompoundReferenceStripsLineBreaksFromTheTitleOnly(t *testing.T) {
	t.Parallel()
	got := FormatCompoundReference("two\r\nlines\n\nhere ", "id/with (parens).md")
	want := CompoundReference{
		Compound: "[[two lines here]] (id/with (parens).md)", Wikilink: "[[two lines here]]",
		ID: "id/with (parens).md", Title: "two lines here",
	}
	if got != want {
		t.Fatalf("reference = %+v", got)
	}
}

const testAdd = "add"

const testUpdate = "update"

const testDelete = "delete"

const testReorder = "reorder"

const testNonesuch = "nonesuch"

const testNoteMd = "note.md"
