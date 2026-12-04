package tree

import (
	"context"
	"errors"
	"testing"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

var errBoom = errors.New("boom")

// failer fails the call numbered at.
type failer struct{ at, n int }

func (f *failer) hit() error {
	f.n++
	if f.n == f.at {
		return errBoom
	}
	return nil
}

// flakyPlain is a Dial that cannot say where an edge lives and fails one of its
// calls.
type flakyPlain struct {
	chaosdial.Dial
	f *failer
}

func (d flakyPlain) Admit(ctx context.Context, ops []chaosdial.Op, scope string, expect []chaosdial.Expect) (chaosdial.AdmitResult, error) {
	if err := d.f.hit(); err != nil {
		return chaosdial.AdmitResult{}, err
	}
	return d.Dial.Admit(ctx, ops, scope, expect)
}

func (d flakyPlain) Edges(ctx context.Context, token string) ([]chaosdial.NodeEdge, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Dial.Edges(ctx, token)
}

func (d flakyPlain) QuadsFrom(ctx context.Context, subjects []string, asOfTx *int64, preds []string, graph string) ([]chaosdial.QuadRow, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Dial.QuadsFrom(ctx, subjects, asOfTx, preds, graph)
}

func (d flakyPlain) ResolveScalars(ctx context.Context, hashes []string) (map[string]string, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Dial.ResolveScalars(ctx, hashes)
}

func (d flakyPlain) History(ctx context.Context, subjects, follow []string, graph string) ([]chaosdial.HistoryEntry, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Dial.History(ctx, subjects, follow, graph)
}

// flakyDial is flakyPlain that can also say where an edge lives.
type flakyDial struct {
	flakyPlain
	placed chaosdial.PlacedReader
}

func (d flakyDial) PlacedEdges(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.placed.PlacedEdges(ctx, token)
}

func (d flakyDial) Referrers(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.placed.Referrers(ctx, token)
}

// flakyBlobs is a prose store that fails one of its calls.
type flakyBlobs struct {
	blobs.ProseStore
	f *failer
}

func (b flakyBlobs) Mint(ctx context.Context, text string) (string, error) {
	if err := b.f.hit(); err != nil {
		return "", err
	}
	return b.ProseStore.Mint(ctx, text)
}

func (b flakyBlobs) GetTexts(ctx context.Context, ids []string) (map[string]string, error) {
	if err := b.f.hit(); err != nil {
		return nil, err
	}
	return b.ProseStore.GetTexts(ctx, ids)
}

// everyFailure runs scenario once per dial or store call it makes, failing that
// call each time, and asserts every run answers the failure; it ends with the
// run that makes fewer calls than the one it failed at. The scenario's setup
// returns the rig and what to run on it; a fresh rig backs every run.
func everyFailure(t *testing.T, plain bool, scenario func(t *testing.T) (*rig, func(f *Facet) error)) {
	t.Helper()
	for at := 1; ; at++ {
		r, run := scenario(t)
		f := &failer{at: at}
		facet := *r.facet
		facet.Blobs = flakyBlobs{ProseStore: r.facet.Blobs, f: f}
		base := flakyPlain{Dial: r.dial, f: f}
		if plain {
			facet.Dial = base
		} else {
			facet.Dial = flakyDial{flakyPlain: base, placed: r.dial}
		}
		err := run(&facet)
		if f.n < at {
			if err != nil {
				t.Fatalf("a run that made %d calls failed: %v", f.n, err)
			}
			return
		}
		if !errors.Is(err, errBoom) {
			t.Fatalf("failing call %d: err = %v, want the failure", at, err)
		}
	}
}

// placedWorld is an origin container, a container placing its block, a block
// carrying facts, and a plain one, all laid in notes.
type placedWorld struct {
	*rig
	a, b, c           string
	origin, p         string
	hashed, plain, q  string
	hashedSlot, other Slot
}

func newPlacedWorld(t *testing.T) placedWorld {
	r := newRig(t)
	w := placedWorld{rig: r, a: r.note("a"), b: r.note("b"), c: r.note("c")}
	w.origin = r.write(w.a, []Op{add("shared", "a0")}).Minted[0]
	w.p = r.place(w.b, w.origin, "b0")
	r.write(w.c, []Op{
		addFacts("hashed", "c0", SlotFact{Predicate: "contentHash"}, lit("spanFrom", "0"), lit("spanTo", "5"), lit("authorKind", "ai")),
		add("plain", "c1"),
		add("tail", "c2"),
	})
	tree := r.tree(w.c)
	w.hashedSlot, w.other = tree[0], tree[1]
	w.hashed, w.plain = tree[0].Slot, tree[1].Slot
	w.q = r.place(w.c, w.origin, "c3")
	return w
}

func TestEveryReadFailureIsAnswered(t *testing.T) {
	scenarios := map[string]func(w placedWorld, f *Facet) error{
		"head": func(w placedWorld, f *Facet) error {
			_, err := ReadContainer(bg, f, w.c, ReadOpts{Facts: true, Placements: true})
			return err
		},
		"as of": func(w placedWorld, f *Facet) error {
			tx := w.dial.lastTx()
			_, err := ReadContainer(bg, f, w.c, ReadOpts{AsOfTx: &tx, Facts: true})
			return err
		},
		"batch": func(w placedWorld, f *Facet) error {
			_, err := ReadContainers(bg, f, []string{w.a, w.b, w.c}, BatchOpts{Texts: true, Facts: true})
			return err
		},
		"history": func(w placedWorld, f *Facet) error {
			_, err := ContainerHistory(bg, f, w.b)
			return err
		},
		"tree": func(w placedWorld, f *Facet) error {
			_, err := ReadTree(bg, f.Dial, w.c, true)
			return err
		},
		"orphans": func(w placedWorld, f *Facet) error {
			_, err := OrphanedPlacements(bg, f.Dial, []string{w.origin})
			return err
		},
		"fan out": func(w placedWorld, f *Facet) error {
			_, err := FanOutContainers(bg, f.Dial, []string{w.p, w.origin}, w.b)
			return err
		},
		"held graphs": func(w placedWorld, f *Facet) error {
			if _, err := HeldGraphs(bg, f.Dial, w.hashed, w.c, "c0", ContentFact("1")); err != nil {
				return err
			}
			_, err := ContentHeldGraphs(bg, f.Dial, w.hashed, "1")
			return err
		},
		"tenant of slot": func(w placedWorld, f *Facet) error {
			_, err := TenantOfSlot(bg, f.Dial, w.origin, "notes", f.scopeOf)
			return err
		},
		"patch": func(w placedWorld, f *Facet) error {
			_, err := PatchContainer(bg, f, PatchInput{Container: w.c, Replacements: []Replacement{{Find: "plain", Replace: "plainer", ExpectedCount: 1}}}, "")
			return err
		},
		"body": func(w placedWorld, f *Facet) error {
			if _, err := ReadContainerBody(bg, f, w.c); err != nil {
				return err
			}
			return SaveContainerBody(bg, f, w.c, secs("x", "y"), "")
		},
	}
	for name, run := range scenarios {
		t.Run(name, func(t *testing.T) {
			everyFailure(t, false, func(t *testing.T) (*rig, func(f *Facet) error) {
				w := newPlacedWorld(t)
				return w.rig, func(f *Facet) error { return run(w, f) }
			})
		})
	}
}

func TestEveryWriteFailureIsAnswered(t *testing.T) {
	for _, plain := range []bool{false, true} {
		everyFailure(t, plain, func(t *testing.T) (*rig, func(f *Facet) error) {
			w := newPlacedWorld(t)
			second := w.write(w.a, []Op{add("second origin", "a1")}).Minted[0]
			orphanMe := w.write(w.a, []Op{add("orphan me", "a2")}).Minted[0]
			w.place(w.b, orphanMe, "b1")
			tail := w.tree(w.c)[2]
			return w.rig, func(f *Facet) error {
				_, err := WriteContainer(bg, f, w.c, []Op{
					addRef(second, "d0"),
					add("fresh", "d1"),
					update(w.hashed, blobOf(t, w.hashedSlot), "hashed, rewritten", lit("spanFrom", "1")),
					update(w.p, deref(w.block(w.a, w.origin).BlobID), "through the placement"),
					{Kind: KindReorder, Slot: w.plain, OldPosition: "c1", Position: "c1x", Guard: true},
					remove(tail.Slot, "c2", blobOf(t, tail)),
					remove(w.q, "c3", ""),
					{Kind: KindRemove, Slot: orphanMe, Position: "a2", BlobID: deref(w.block(w.a, orphanMe).BlobID), Placements: PlacementsOrphan},
				}, "")
				return err
			}
		})
	}
}

func TestEveryMoveFailureIsAnswered(t *testing.T) {
	everyFailure(t, false, func(t *testing.T) (*rig, func(f *Facet) error) {
		w := newWorld(t, []string{"01", "02"}, []string{"9998", "9999"})
		return w.rig, func(f *Facet) error {
			_, err := MoveBlocks(bg, f, MoveArgs{From: w.from, To: w.to, Slots: w.slots(w.src)[:1]}, "")
			return err
		}
	})
}

func TestEveryRoutingFailureIsAnswered(t *testing.T) {
	everyFailure(t, false, func(t *testing.T) (*rig, func(f *Facet) error) {
		w := newPlacedWorld(t)
		return w.rig, func(f *Facet) error {
			_, err := PlanRouting(bg, f, w.b, []Op{
				addRef(w.origin, "z0"),
				update(w.p, "1", "x"),
				remove(w.p, "b0", ""),
				remove(w.origin, "a0", "1"),
			}, "notes")
			var pe *PlacementError
			if errors.As(err, &pe) {
				return nil
			}
			return err
		}
	})
}
