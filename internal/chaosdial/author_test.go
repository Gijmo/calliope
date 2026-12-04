package chaosdial

import (
	"context"
	"errors"
	"testing"
)

type sinkFunc func(context.Context, Authorship) error

func (f sinkFunc) RecordAuthorship(ctx context.Context, row Authorship) error { return f(ctx, row) }

var rob = Author{
	AuthoredBy: "human/robfischer1",
	Subject:    "spiffe://notusmi.com/human/robfischer1",
	Via:        "star/charon",
	JTI:        "j1",
	Verb:       "write_container",
}

func TestContextAccessors(t *testing.T) {
	if _, ok := AuthorFrom(bg); ok {
		t.Error("an unattributed context has an author")
	}
	if OnBehalfOf(bg) != "" {
		t.Error("an unattributed context is on behalf of someone")
	}
	withAuthor := WithAuthor(bg, rob)
	if got, ok := AuthorFrom(withAuthor); !ok || got != rob {
		t.Errorf("AuthorFrom = %+v, %v", got, ok)
	}
	if OnBehalfOf(withAuthor) != rob.Subject {
		t.Errorf("OnBehalfOf(author) = %q", OnBehalfOf(withAuthor))
	}
	session := "spiffe://notusmi.com/session/abc"
	withSession := WithCallerSubject(bg, session)
	if OnBehalfOf(withSession) != session {
		t.Errorf("OnBehalfOf(session) = %q", OnBehalfOf(withSession))
	}
	if _, ok := AuthorFrom(withSession); ok {
		t.Error("a caller subject is no author")
	}
	both := WithCallerSubject(withAuthor, session)
	if OnBehalfOf(both) != rob.Subject {
		t.Errorf("the verified human wins over the caller, got %q", OnBehalfOf(both))
	}
}

func TestAttributingRecordsTheAuthorOfAnAdmittedBatch(t *testing.T) {
	var rows []Authorship
	f := NewFixture()
	d := Attributing(f, sinkFunc(func(_ context.Context, row Authorship) error { rows = append(rows, row); return nil }))
	res, err := d.Admit(WithAuthor(bg, rob), []Op{OpCreate("Note", "n")}, scope, nil)
	if err != nil || !res.Admitted {
		t.Fatalf("admit = %+v, %v", res, err)
	}
	same(t, "rows", rows, []Authorship{{
		Tx: 1, Scope: scope, AuthoredBy: "human/robfischer1", Via: "star/charon", Verb: "write_container", JTI: "j1",
	}})
}

func TestAttributingRecordsNothingWithoutAnAuthorOrAnAdmit(t *testing.T) {
	var rows []Authorship
	f := NewFixture()
	d := Attributing(f, sinkFunc(func(_ context.Context, row Authorship) error { rows = append(rows, row); return nil }))
	if _, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, nil); err != nil {
		t.Fatal(err)
	}
	f.RefuseAll([]any{1})
	if _, err := d.Admit(WithAuthor(bg, rob), []Op{OpCreate("Note", "m")}, scope, nil); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Errorf("rows = %+v", rows)
	}
}

func TestAttributingPassesAConflictThrough(t *testing.T) {
	f := NewFixture()
	d := Attributing(f, sinkFunc(func(context.Context, Authorship) error { return nil }))
	_, err := d.Admit(WithAuthor(bg, rob), nil, scope, []Expect{{S: "s", Predicate: "p", Held: []Held{HeldLiteral("x")}}})
	if !IsConflict(err) {
		t.Errorf("err = %v", err)
	}
}

func TestAttributingNamesTheTransactionWhenTheSinkFails(t *testing.T) {
	d := Attributing(NewFixture(), sinkFunc(func(context.Context, Authorship) error { return errors.New("disk full") }))
	_, err := d.Admit(WithAuthor(bg, rob), []Op{OpCreate("Note", "n")}, scope, nil)
	wantErr(t, err, CodeWireError, "admit: tx 1 landed but its authorship could not be recorded: disk full")
}

func TestAttributingKeepsThePlacedReads(t *testing.T) {
	f := NewFixture()
	d := Attributing(f, sinkFunc(func(context.Context, Authorship) error { return nil }))
	reader, ok := AsPlaced(d)
	if !ok || reader == nil {
		t.Fatal("AsPlaced lost the placed reads behind the wrapper")
	}
	if _, ok := AsPlaced(&scripted{}); ok {
		t.Error("a dial without placed reads answered one")
	}
}
