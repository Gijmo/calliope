package notes

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

// same fails the test unless got deep-equals want.
func same(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

// admitStub is a Fixture whose Admit answers fn's override when it gives one.
type admitStub struct {
	*chaosdial.Fixture

	fn func(ops []chaosdial.Op) (chaosdial.AdmitResult, bool)
}

func (d *admitStub) Admit(
	ctx context.Context,
	ops []chaosdial.Op,
	scope string,
	expect []chaosdial.Expect,
) (chaosdial.AdmitResult, error) {
	if res, ok := d.fn(ops); ok {
		return res, nil
	}

	return d.Fixture.Admit(ctx, ops, scope, expect)
}

// refsStub is a Fixture whose ResolveNodeRefs answers fixed rows.
type refsStub struct {
	*chaosdial.Fixture

	rows map[string]chaosdial.NodeRefRow
}

func (d *refsStub) ResolveNodeRefs(context.Context, []string) (map[string]chaosdial.NodeRefRow, error) {
	return d.rows, nil
}

// stubMinter answers a fixed blob id, or err.
type stubMinter struct {
	id  string
	err error
}

func (m *stubMinter) Mint(context.Context, string) (string, error) { return m.id, m.err }

// distinctErrStore is a TagStore whose Distinct fails.
type distinctErrStore struct{ TagStore }

func (distinctErrStore) Distinct(context.Context, IDSet) ([]TagCount, error) {
	return nil, errFault
}

// sweepTagFaults runs run once per tag store call it makes, failing that call,
// until a run reaches no fault.
func sweepTagFaults(t *testing.T, build func() TagStore, run func(TagStore) error) {
	t.Helper()
	for key := 1; key < 50; key++ {
		ft := &faultTags{TagStore: build(), failAt: key}
		err := run(ft)
		if ft.calls < key {
			return
		}
		if !errors.Is(err, errFault) {
			t.Fatalf("fault at tag store call %d: error = %v, want errFault", key, err)
		}
	}
	t.Fatal("sweepTagFaults: no run completed within 50 calls")
}

// mintNote creates a note by title and answers its token.
func mintNote(t *testing.T, d chaosdial.Dial, title string, tags TagStore) string {
	t.Helper()
	r, err := CreateNote(bg(), d, scope, CreateNoteInput{Title: title}, tags, nil)
	if err != nil {
		t.Fatalf("CreateNote(%q): %v", title, err)
	}

	return r.NodeID
}

// valuesOf is the sorted values of a node's edges under predicate.
func valuesOf(t *testing.T, d chaosdial.Dial, id, predicate string) []string {
	t.Helper()
	edges, err := d.Edges(bg(), id)
	asserts.NoErr(t, err)
	out := []string{}
	for _, e := range edges {
		if e.Predicate == predicate {
			out = append(out, e.Value)
		}
	}
	slices.Sort(out)

	return out
}

func asCreateMiss(t *testing.T, err error) *CreateNoteError {
	t.Helper()
	var miss *CreateNoteError
	if !errors.As(err, &miss) {
		t.Fatalf("error = %v, want a *CreateNoteError", err)
	}

	return miss
}

func asPropsMiss(t *testing.T, err error) *SetPropertiesError {
	t.Helper()
	var miss *SetPropertiesError
	if !errors.As(err, &miss) {
		t.Fatalf("error = %v, want a *SetPropertiesError", err)
	}

	return miss
}
