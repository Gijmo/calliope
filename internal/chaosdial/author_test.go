package chaosdial

import (
	"context"
	"errors"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

type sinkFunc func(context.Context, Authorship) error

func (f sinkFunc) RecordAuthorship(ctx context.Context, row Authorship) error { return f(ctx, row) }

func rob() Author {
	return Author{
		AuthoredBy: testHumanRobfischer1,
		Subject:    "spiffe://notusmi.com/human/robfischer1",
		Via:        testStarCharon,
		JTI:        "j1",
		Verb:       testWriteContainer,
	}
}

func TestContextAccessors(t *testing.T) {
	t.Parallel()
	if _, ok := AuthorFrom(bg()); ok {
		t.Error("an unattributed context has an author")
	}
	if OnBehalfOf(bg()) != "" {
		t.Error("an unattributed context is on behalf of someone")
	}
	withAuthor := WithAuthor(bg(), rob())
	if got, ok := AuthorFrom(withAuthor); !ok || got != rob() {
		t.Errorf("AuthorFrom = %+v, %v", got, ok)
	}
	if OnBehalfOf(withAuthor) != rob().Subject {
		t.Errorf("OnBehalfOf(author) = %q", OnBehalfOf(withAuthor))
	}
	session := "spiffe://notusmi.com/session/abc"
	withSession := WithCallerSubject(bg(), session)
	if OnBehalfOf(withSession) != session {
		t.Errorf("OnBehalfOf(session) = %q", OnBehalfOf(withSession))
	}
	if _, ok := AuthorFrom(withSession); ok {
		t.Error("a caller subject is no author")
	}
	both := WithCallerSubject(withAuthor, session)
	if OnBehalfOf(both) != rob().Subject {
		t.Errorf("the verified human wins over the caller, got %q", OnBehalfOf(both))
	}
}

func TestAttributingRecordsTheAuthorOfAnAdmittedBatch(t *testing.T) {
	t.Parallel()
	var rows []Authorship
	f := NewFixture()
	d := Attributing(f, sinkFunc(func(_ context.Context, row Authorship) error {
		rows = append(rows, row)

		return nil
	}))
	res, err := d.Admit(WithAuthor(bg(), rob()), []Op{OpCreate(testNote, "n")}, scope, nil)
	if err != nil || !res.Admitted {
		t.Fatalf("admit = %+v, %v", res, err)
	}
	same(t, "rows", rows, []Authorship{{
		Tx: 1, Scope: scope, AuthoredBy: testHumanRobfischer1, Via: testStarCharon, Verb: testWriteContainer, JTI: "j1",
	}})
}

func TestAttributingRecordsNothingWithoutAnAuthorOrAnAdmit(t *testing.T) {
	t.Parallel()
	var rows []Authorship
	fixture := NewFixture()
	dial := Attributing(fixture, sinkFunc(func(_ context.Context, row Authorship) error {
		rows = append(rows, row)

		return nil
	}))
	_, err := dial.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, nil)
	asserts.NoErr(t, err)
	fixture.RefuseAll([]any{1})
	_, err = dial.Admit(WithAuthor(bg(), rob()), []Op{OpCreate(testNote, "m")}, scope, nil)
	asserts.NoErr(t, err)
	if len(rows) != 0 {
		t.Errorf("rows = %+v", rows)
	}
}

func TestAttributingPassesAConflictThrough(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	d := Attributing(f, sinkFunc(func(context.Context, Authorship) error { return nil }))
	expect := []Expect{{S: "s", Predicate: "p", Held: []Held{HeldLiteral("x")}}}
	_, err := d.Admit(WithAuthor(bg(), rob()), nil, scope, expect)
	if !IsConflict(err) {
		t.Errorf("err = %v", err)
	}
}

func TestAttributingNamesTheTransactionWhenTheSinkFails(t *testing.T) {
	t.Parallel()
	d := Attributing(NewFixture(), sinkFunc(func(context.Context, Authorship) error { return errDiskFull }))
	_, err := d.Admit(WithAuthor(bg(), rob()), []Op{OpCreate(testNote, "n")}, scope, nil)
	wantErr(t, err, CodeWireError, "admit: tx 1 landed but its authorship could not be recorded: disk full")
}

func TestAttributingKeepsThePlacedReads(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	d := Attributing(f, sinkFunc(func(context.Context, Authorship) error { return nil }))
	reader, ok := AsPlaced(d)
	if !ok || reader.PlacedReader == nil {
		t.Fatal("AsPlaced lost the placed reads behind the wrapper")
	}
	if _, ok := AsPlaced(&scripted{}); ok {
		t.Error("a dial without placed reads answered one")
	}
}

const testHumanRobfischer1 = "human/robfischer1"

const testStarCharon = "star/charon"

const testWriteContainer = "write_container"

const testNote = "Note"

var errDiskFull = errors.New("disk full")
