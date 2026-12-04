package desktop

import (
	"errors"
	"reflect"
	"testing"

	"git.notusmi.com/rob/calliope/internal/tree"
)

func TestDecodeSectionOpsNamesTheFirstMissingFieldOfEachKind(t *testing.T) {
	for _, tc := range []struct {
		op   WireSectionOp
		want string
	}{
		{WireSectionOp{Op: "add"}, "apply_section_ops: op[0] (add) is missing text."},
		{WireSectionOp{Op: "add", Text: ptr("x")}, "apply_section_ops: op[0] (add) is missing order_key."},
		{WireSectionOp{Op: "update"}, "apply_section_ops: op[0] (update) is missing section_id."},
		{WireSectionOp{Op: "update", SectionID: ptr("s")}, "apply_section_ops: op[0] (update) is missing text."},
		{WireSectionOp{Op: "delete"}, "apply_section_ops: op[0] (delete) is missing section_id."},
		{WireSectionOp{Op: "reorder"}, "apply_section_ops: op[0] (reorder) is missing section_id."},
		{WireSectionOp{Op: "reorder", SectionID: ptr("s")}, "apply_section_ops: op[0] (reorder) is missing order_key."},
		{WireSectionOp{Op: "bogus", SectionID: ptr("s")}, "apply_section_ops: op[0] (bogus) is missing order_key."},
	} {
		_, err := DecodeSectionOps([]WireSectionOp{tc.op})
		var field *OpFieldError
		if !errors.As(err, &field) || err.Error() != tc.want {
			t.Errorf("%+v: err = %v, want %s", tc.op, err, tc.want)
		}
	}
	_, err := DecodeSectionOps([]WireSectionOp{{Op: "delete", SectionID: ptr("s")}, {Op: "add"}})
	if err == nil || err.Error() != "apply_section_ops: op[1] (add) is missing text." {
		t.Fatalf("err = %v", err)
	}
}

func TestDecodeSectionOpsKeepsWhatEachKindReads(t *testing.T) {
	got, err := DecodeSectionOps([]WireSectionOp{
		{Op: "add", Text: ptr("t"), OrderKey: ptr("k")},
		{Op: "update", SectionID: ptr("s"), Text: ptr("u"), OrderKey: ptr("m")},
		{Op: "update", SectionID: ptr("s"), Text: ptr("u")},
		{Op: "delete", SectionID: ptr("d")},
		{Op: "bogus", SectionID: ptr("r"), OrderKey: ptr("z")},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []SectionOp{
		{Op: OpAdd, Text: "t", OrderKey: ptr("k")},
		{Op: OpUpdate, SectionID: "s", Text: "u", OrderKey: ptr("m")},
		{Op: OpUpdate, SectionID: "s", Text: "u"},
		{Op: OpDelete, SectionID: "d"},
		{Op: OpReorder, SectionID: "r", OrderKey: ptr("z")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ops = %+v", got)
	}
}

func TestTheBodyVerbsAnswerTheirWireShapes(t *testing.T) {
	r := newRig(t, quiet())
	written, err := WriteBody(bg, r.store, "note.md", []tree.SectionInput{{Text: "a"}, {Text: "b"}})
	if err != nil || written != (WriteBodyResult{OK: true, Count: 2}) {
		t.Fatalf("write = %+v, %v", written, err)
	}
	read, err := ReadBody(bg, r.store, "note.md")
	if err != nil || len(read.Sections) != 2 {
		t.Fatalf("read = %+v, %v", read, err)
	}
	applied, err := ApplySectionOps(bg, r.store, "note.md", []WireSectionOp{{Op: "update", SectionID: &read.Sections[0].ID, Text: ptr("A")}})
	if err != nil || applied.Sections[0].Text != "A" {
		t.Fatalf("apply = %+v, %v", applied, err)
	}
	revisions, err := ReadBodyRevisions(bg, r.store, "note.md", nil)
	if err != nil || len(revisions.Revisions) == 0 {
		t.Fatalf("revisions = %+v, %v", revisions, err)
	}
	one := 1
	limited, err := ReadBodyRevisions(bg, r.store, "note.md", &one)
	if err != nil || len(limited.Revisions) != 1 {
		t.Fatalf("limited = %+v, %v", limited, err)
	}
	at, err := ReadBodyAt(bg, r.store, "note.md", "nonesuch")
	if err != nil || at.Revision != "nonesuch" || at.Sections == nil || len(at.Sections) != 0 {
		t.Fatalf("at = %+v, %v", at, err)
	}
}

func TestTheBodyVerbsPassARefusalThrough(t *testing.T) {
	r := newRig(t, quiet())
	if _, err := ReadBody(bg, r.store, "bad.png"); err == nil {
		t.Error("read_body of a non-markdown path answered")
	}
	if _, err := WriteBody(bg, r.store, "bad.png", nil); err == nil {
		t.Error("write_body of a non-markdown path answered")
	}
	if _, err := ApplySectionOps(bg, r.store, "bad.png", nil); err == nil {
		t.Error("apply_section_ops of a non-markdown path answered")
	}
	if _, err := ReadBodyRevisions(bg, r.store, "bad.png", nil); err == nil {
		t.Error("read_body_revisions of a non-markdown path answered")
	}
	if _, err := ReadBodyAt(bg, r.store, "bad.png", "1"); err == nil {
		t.Error("read_body_at of a non-markdown path answered")
	}
}

func TestFormatCompoundReferenceStripsLineBreaksFromTheTitleOnly(t *testing.T) {
	got := FormatCompoundReference("two\r\nlines\n\nhere ", "id/with (parens).md")
	want := CompoundReference{
		Compound: "[[two lines here]] (id/with (parens).md)", Wikilink: "[[two lines here]]",
		ID: "id/with (parens).md", Title: "two lines here",
	}
	if got != want {
		t.Fatalf("reference = %+v", got)
	}
}
