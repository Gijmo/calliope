package blobs

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// CompareIDs orders two decimal blob ids numerically.
func CompareIDs(arg, buf string) int {
	arg, buf = strings.TrimLeft(arg, "0"), strings.TrimLeft(buf, "0")
	if len(arg) != len(buf) {
		return len(arg) - len(buf)
	}

	return strings.Compare(arg, buf)
}

// FixtureStore is the in-memory ProseStore for the fixture backend: byte-identical
// dedup, ids numbered 1, 2, ... in mint order, and search that answers every
// text holding the query, unranked. The zero value is not ready; use
// NewFixtureStore.
type FixtureStore struct {
	mu     sync.Mutex
	byText map[string]string
	byID   map[string]string
	seq    int
}

// NewFixtureStore is an empty FixtureStore.
func NewFixtureStore() *FixtureStore {
	return &FixtureStore{byText: map[string]string{}, byID: map[string]string{}}
}

// Mint stores text and answers its id; a text already held answers its id.
func (f *FixtureStore) Mint(_ context.Context, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.byText[text]; ok {
		return id, nil
	}
	f.seq++
	id := strconv.Itoa(f.seq)
	f.byText[text] = id
	f.byID[id] = text

	return id, nil
}

// GetText is the text an id names.
func (f *FixtureStore) GetText(_ context.Context, id string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	text, ok := f.byID[id]

	return text, ok, nil
}

// GetTexts answers the texts of the ids it holds.
func (f *FixtureStore) GetTexts(_ context.Context, ids []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, id := range ids {
		if text, ok := f.byID[id]; ok {
			out[id] = text
		}
	}

	return out, nil
}

// FindByContent is the id of byte-identical held text.
func (f *FixtureStore) FindByContent(_ context.Context, text string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.byText[text]

	return id, ok, nil
}

// Search answers every blob whose text holds query, unranked, in id order; an
// empty query matches nothing.
func (f *FixtureStore) Search(_ context.Context, query string, _ int) ([]SearchHit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	hits := []SearchHit{}
	if query == "" {
		return hits, nil
	}
	for _, id := range f.sortedIDs() {
		if strings.Contains(f.byID[id], query) {
			hits = append(hits, SearchHit{ID: id})
		}
	}

	return hits, nil
}

// Size is how many blobs exist.
func (f *FixtureStore) Size() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.byID)
}

// AllIDs is every id, ascending: the census's candidate universe.
func (f *FixtureStore) AllIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.sortedIDs()
}

// ReapIDs deletes the blobs the ids name and answers how many existed: the
// census's one sanctioned deletion.
func (f *FixtureStore) ReapIDs(ids []string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, id := range ids {
		text, ok := f.byID[id]
		if !ok {
			continue
		}
		delete(f.byID, id)
		delete(f.byText, text)
		count++
	}

	return count
}

func (f *FixtureStore) sortedIDs() []string {
	ids := make([]string, 0, len(f.byID))
	for id := range f.byID {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, CompareIDs)

	return ids
}

var _ ProseStore = (*FixtureStore)(nil)
