package blobs

import (
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

func mustMint(t *testing.T, s *FixtureStore, text string) string {
	t.Helper()
	id, err := s.Mint(bg(), text)
	asserts.NoErr(t, err)

	return id
}

func TestFixtureNumbersBlobsFromOneAndDedupsByBytes(t *testing.T) {
	t.Parallel()
	fixtureStore := NewFixtureStore()
	a, b := mustMint(t, fixtureStore, "alpha"), mustMint(t, fixtureStore, "beta")
	if a != "1" || b != "2" {
		t.Fatalf("ids = %q, %q; want 1, 2", a, b)
	}
	if again := mustMint(t, fixtureStore, "alpha"); again != "1" || fixtureStore.Size() != 2 {
		t.Fatalf("a repeated mint = %q with %d blobs; want 1 and 2", again, fixtureStore.Size())
	}
	nfc, nfd := mustMint(t, fixtureStore, "café"), mustMint(t, fixtureStore, "café")
	if nfc == nfd {
		t.Fatal("NFC and NFD forms are one blob; identity is bytes")
	}
}

func TestFixtureReadsBackByIDAndByContent(t *testing.T) {
	t.Parallel()
	fixtureStore := NewFixtureStore()
	ident := mustMint(t, fixtureStore, "kept")
	if text, ok, _ := fixtureStore.GetText(bg(), ident); !ok || text != "kept" {
		t.Fatalf("GetText = %q, %v", text, ok)
	}
	if _, ok, _ := fixtureStore.GetText(bg(), "999"); ok {
		t.Fatal("GetText of an unknown id found a row")
	}
	if got, ok, _ := fixtureStore.FindByContent(bg(), "kept"); !ok || got != ident {
		t.Fatalf("FindByContent = %q, %v", got, ok)
	}
	if _, ok, _ := fixtureStore.FindByContent(bg(), "never"); ok {
		t.Fatal("FindByContent of unseen text found a row")
	}
	empty := mustMint(t, fixtureStore, "")
	if text, ok, _ := fixtureStore.GetText(bg(), empty); !ok || text != "" {
		t.Fatal("the empty blob does not round-trip")
	}
}

func TestFixtureGetTextsAnswersOnlyTheIDsItHolds(t *testing.T) {
	t.Parallel()
	s := NewFixtureStore()
	a := mustMint(t, s, "alpha")
	got, _ := s.GetTexts(bg(), []string{a, "999"})
	if len(got) != 1 || got[a] != "alpha" {
		t.Fatalf("GetTexts = %v, want only %s", got, a)
	}
}

func TestFixtureSearchAnswersMatchesUnrankedInIDOrder(t *testing.T) {
	t.Parallel()
	fixtureStore := NewFixtureStore()
	a := mustMint(t, fixtureStore, "alpha beta")
	mustMint(t, fixtureStore, "gamma")
	c := mustMint(t, fixtureStore, "beta delta")
	hits, _ := fixtureStore.Search(bg(), "beta", DefaultSearchLimit)
	if len(hits) != 2 || hits[0] != (SearchHit{ID: a}) || hits[1] != (SearchHit{ID: c}) {
		t.Fatalf("Search = %v", hits)
	}
	if hits, _ := fixtureStore.Search(bg(), "zzz", DefaultSearchLimit); len(hits) != 0 {
		t.Fatalf("a query no text holds answered %v", hits)
	}
	if hits, _ := fixtureStore.Search(bg(), "", DefaultSearchLimit); len(hits) != 0 || hits == nil {
		t.Fatalf("an empty query answered %v, want an empty list", hits)
	}
	if hits, _ := NewFixtureStore().Search(bg(), "x", DefaultSearchLimit); len(hits) != 0 {
		t.Fatalf("an empty store answered %v", hits)
	}
}

func TestFixtureReapCountsForgetsAndSkipsUnknownIDs(t *testing.T) {
	t.Parallel()
	fixtureStore := NewFixtureStore()
	arg, b := mustMint(t, fixtureStore, "alpha"), mustMint(t, fixtureStore, "beta")
	if n := fixtureStore.ReapIDs([]string{arg, "999", b}); n != 2 {
		t.Fatalf("ReapIDs = %d, want 2", n)
	}
	if n := fixtureStore.ReapIDs([]string{arg}); n != 0 || fixtureStore.Size() != 0 {
		t.Fatalf("a second reap = %d with %d blobs left", n, fixtureStore.Size())
	}
	if _, ok, _ := fixtureStore.FindByContent(bg(), "alpha"); ok {
		t.Fatal("a reaped text is still found")
	}
	again := mustMint(t, fixtureStore, "alpha")
	if again == arg {
		t.Fatalf("a re-minted text reused the reaped id %s", arg)
	}
	if text, _, _ := fixtureStore.GetText(bg(), again); text != "alpha" {
		t.Fatalf("the re-minted text reads %q", text)
	}
}

func TestCompareIDsIsNumeric(t *testing.T) {
	t.Parallel()
	ids := []string{"100", "9", "10", "2"}
	slices.SortFunc(ids, CompareIDs)
	if !slices.Equal(ids, []string{"2", "9", "10", "100"}) {
		t.Fatalf("sorted = %v", ids)
	}
	if CompareIDs("007", "7") != 0 || CompareIDs("1", "1") != 0 {
		t.Fatal("equal ids do not compare equal")
	}
}
