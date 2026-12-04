package blobs

import (
	"slices"
	"testing"
)

func mustMint(t *testing.T, s *FixtureStore, text string) string {
	t.Helper()
	id, err := s.Mint(bg, text)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestFixtureNumbersBlobsFromOneAndDedupsByBytes(t *testing.T) {
	s := NewFixtureStore()
	a, b := mustMint(t, s, "alpha"), mustMint(t, s, "beta")
	if a != "1" || b != "2" {
		t.Fatalf("ids = %q, %q; want 1, 2", a, b)
	}
	if again := mustMint(t, s, "alpha"); again != "1" || s.Size() != 2 {
		t.Fatalf("a repeated mint = %q with %d blobs; want 1 and 2", again, s.Size())
	}
	nfc, nfd := mustMint(t, s, "café"), mustMint(t, s, "café")
	if nfc == nfd {
		t.Fatal("NFC and NFD forms are one blob; identity is bytes")
	}
}

func TestFixtureReadsBackByIDAndByContent(t *testing.T) {
	s := NewFixtureStore()
	id := mustMint(t, s, "kept")
	if text, ok, _ := s.GetText(bg, id); !ok || text != "kept" {
		t.Fatalf("GetText = %q, %v", text, ok)
	}
	if _, ok, _ := s.GetText(bg, "999"); ok {
		t.Fatal("GetText of an unknown id found a row")
	}
	if got, ok, _ := s.FindByContent(bg, "kept"); !ok || got != id {
		t.Fatalf("FindByContent = %q, %v", got, ok)
	}
	if _, ok, _ := s.FindByContent(bg, "never"); ok {
		t.Fatal("FindByContent of unseen text found a row")
	}
	empty := mustMint(t, s, "")
	if text, ok, _ := s.GetText(bg, empty); !ok || text != "" {
		t.Fatal("the empty blob does not round-trip")
	}
}

func TestFixtureGetTextsAnswersOnlyTheIDsItHolds(t *testing.T) {
	s := NewFixtureStore()
	a := mustMint(t, s, "alpha")
	got, _ := s.GetTexts(bg, []string{a, "999"})
	if len(got) != 1 || got[a] != "alpha" {
		t.Fatalf("GetTexts = %v, want only %s", got, a)
	}
}

func TestFixtureSearchAnswersMatchesUnrankedInIDOrder(t *testing.T) {
	s := NewFixtureStore()
	a := mustMint(t, s, "alpha beta")
	mustMint(t, s, "gamma")
	c := mustMint(t, s, "beta delta")
	hits, _ := s.Search(bg, "beta", DefaultSearchLimit)
	if len(hits) != 2 || hits[0] != (SearchHit{ID: a}) || hits[1] != (SearchHit{ID: c}) {
		t.Fatalf("Search = %v", hits)
	}
	if hits, _ := s.Search(bg, "zzz", DefaultSearchLimit); len(hits) != 0 {
		t.Fatalf("a query no text holds answered %v", hits)
	}
	if hits, _ := s.Search(bg, "", DefaultSearchLimit); len(hits) != 0 || hits == nil {
		t.Fatalf("an empty query answered %v, want an empty list", hits)
	}
	if hits, _ := NewFixtureStore().Search(bg, "x", DefaultSearchLimit); len(hits) != 0 {
		t.Fatalf("an empty store answered %v", hits)
	}
}

func TestFixtureReapCountsForgetsAndSkipsUnknownIDs(t *testing.T) {
	s := NewFixtureStore()
	a, b := mustMint(t, s, "alpha"), mustMint(t, s, "beta")
	if n := s.ReapIDs([]string{a, "999", b}); n != 2 {
		t.Fatalf("ReapIDs = %d, want 2", n)
	}
	if n := s.ReapIDs([]string{a}); n != 0 || s.Size() != 0 {
		t.Fatalf("a second reap = %d with %d blobs left", n, s.Size())
	}
	if _, ok, _ := s.FindByContent(bg, "alpha"); ok {
		t.Fatal("a reaped text is still found")
	}
	again := mustMint(t, s, "alpha")
	if again == a {
		t.Fatalf("a re-minted text reused the reaped id %s", a)
	}
	if text, _, _ := s.GetText(bg, again); text != "alpha" {
		t.Fatalf("the re-minted text reads %q", text)
	}
}

func TestCompareIDsIsNumeric(t *testing.T) {
	ids := []string{"100", "9", "10", "2"}
	slices.SortFunc(ids, CompareIDs)
	if !slices.Equal(ids, []string{"2", "9", "10", "100"}) {
		t.Fatalf("sorted = %v", ids)
	}
	if CompareIDs("007", "7") != 0 || CompareIDs("1", "1") != 0 {
		t.Fatal("equal ids do not compare equal")
	}
}
