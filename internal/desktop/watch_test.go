package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const settle = 20 * time.Millisecond

func watched(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, Options{Debounce: settle})
	if r.store.watcher == nil {
		t.Fatal("the platform cannot watch a directory here")
	}
	return r
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never saw %s", what)
}

func (r *rig) holds(text string) bool {
	_, found, _ := r.blobs.FindByContent(bg, text)
	return found
}

func TestAnExternalEditIsIngestedWhenItSettles(t *testing.T) {
	r := watched(t)
	r.write(t, "note.md", "first draft")
	r.write(t, "note.md", "second draft")
	eventually(t, "the settled edit", func() bool { return r.holds("second draft") })
	if r.holds("first draft") {
		t.Fatal("a superseded draft was ingested")
	}
}

func TestAFileInANewDirectoryIsIngested(t *testing.T) {
	r := watched(t)
	r.write(t, "deep/er/note.md", "in a new place")
	eventually(t, "the nested file", func() bool { return r.holds("in a new place") })
}

func TestTheStoresOwnWriteComingBackAsAnEventIsSkipped(t *testing.T) {
	r := watched(t)
	r.save(t, "note.md", "mine")
	reads := r.dial.count()
	time.Sleep(20 * settle)
	if got := r.dial.count(); got != reads {
		t.Fatalf("the echo of the store's own write cost %d reads", got-reads)
	}
}

func TestHiddenAndNonMarkdownPathsAreNotIngested(t *testing.T) {
	r := watched(t)
	r.write(t, ".hidden/note.md", "hidden body")
	r.write(t, "plain.txt", "text body")
	r.write(t, "visible.md", "visible body")
	eventually(t, "the visible file", func() bool { return r.holds("visible body") })
	time.Sleep(10 * settle)
	if r.holds("hidden body") || r.holds("text body") {
		t.Fatal("a path the store does not serve was ingested")
	}
}

func TestAChangeAfterCloseIsNotIngested(t *testing.T) {
	r := watched(t)
	r.store.Close()
	r.write(t, "late.md", "too late")
	r.store.noteChanged("late.md")
	time.Sleep(10 * settle)
	if r.holds("too late") {
		t.Fatal("a closed store ingested")
	}
	r.store.Close()
}

func TestAStoreWithoutAWatcherNeverIngestsOnItsOwn(t *testing.T) {
	r := newRig(t, Options{NoWatch: true, Debounce: settle})
	if r.store.watcher != nil {
		t.Fatal("a watcher was started")
	}
	r.write(t, "note.md", "unwatched")
	time.Sleep(10 * settle)
	if r.holds("unwatched") {
		t.Fatal("an unwatched file was ingested")
	}
}

func TestAWatchThatCannotStartLeavesTheStoreUnwatched(t *testing.T) {
	if w := startWatch(filepath.Join(t.TempDir(), "missing"), func(string) {}); w != nil {
		t.Fatal("a watcher started over a missing directory")
	}
}

func TestANewDirectoryFilesAreReportedAndHiddenOnesSkipped(t *testing.T) {
	r := watched(t)
	dir := filepath.Join(r.root, "fresh")
	for _, f := range []string{"fresh/a.md", "fresh/.hid/b.md", "fresh/.dot.md", "fresh/c.txt"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(r.root, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.root, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var seen []string
	addTree(r.store.watcher, r.root, dir, func(rel string) { seen = append(seen, rel) })
	if !equalStrings(seen, []string{"fresh/a.md"}) {
		t.Fatalf("reported = %v", seen)
	}
}

func TestIngestChangedOfAVanishedFileEmptiesItsContainer(t *testing.T) {
	r := newRig(t, Options{NoWatch: true})
	r.save(t, "note.md", "going")
	if err := os.Remove(r.path("note.md")); err != nil {
		t.Fatal(err)
	}
	r.store.ingestChanged("note.md")
	if got, _ := r.store.HasBody(bg, []string{"note.md"}); got["note.md"] != 0 {
		t.Fatalf("blocks = %v", got)
	}
	r.store.Close()
	r.store.ingestChanged("note.md")
}
