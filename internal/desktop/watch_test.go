package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"github.com/fsnotify/fsnotify"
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
	_, found, _ := r.blobs.FindByContent(bg(), text)

	return found
}

func TestAnExternalEditIsIngestedWhenItSettles(t *testing.T) {
	t.Parallel()
	r := watched(t)
	r.write(t, testNoteMd, "first draft")
	r.write(t, testNoteMd, "second draft")
	eventually(t, "the settled edit", func() bool { return r.holds("second draft") })
	if r.holds("first draft") {
		t.Fatal("a superseded draft was ingested")
	}
}

func TestAFileInANewDirectoryIsIngested(t *testing.T) {
	t.Parallel()
	r := watched(t)
	r.write(t, "deep/er/note.md", "in a new place")
	eventually(t, "the nested file", func() bool { return r.holds("in a new place") })
}

func TestTheStoresOwnWriteComingBackAsAnEventIsSkipped(t *testing.T) {
	t.Parallel()
	r := watched(t)
	r.save(t, testNoteMd, "mine")
	reads := r.dial.count()
	time.Sleep(20 * settle)
	if got := r.dial.count(); got != reads {
		t.Fatalf("the echo of the store's own write cost %d reads", got-reads)
	}
}

func TestHiddenAndNonMarkdownPathsAreNotIngested(t *testing.T) {
	t.Parallel()
	rig := watched(t)
	rig.write(t, ".hidden/note.md", "hidden body")
	rig.write(t, "plain.txt", "text body")
	rig.write(t, "visible.md", "visible body")
	eventually(t, "the visible file", func() bool { return rig.holds("visible body") })
	time.Sleep(10 * settle)
	if rig.holds("hidden body") || rig.holds("text body") {
		t.Fatal("a path the store does not serve was ingested")
	}
}

func TestAChangeAfterCloseIsNotIngested(t *testing.T) {
	t.Parallel()
	rig := watched(t)
	rig.store.Close()
	rig.write(t, "late.md", "too late")
	rig.store.noteChanged("late.md")
	time.Sleep(10 * settle)
	if rig.holds("too late") {
		t.Fatal("a closed store ingested")
	}
	rig.store.Close()
}

func TestAStoreWithoutAWatcherNeverIngestsOnItsOwn(t *testing.T) {
	t.Parallel()
	rig := newRig(t, Options{NoWatch: true, Debounce: settle})
	if rig.store.watcher != nil {
		t.Fatal("a watcher was started")
	}
	rig.write(t, testNoteMd, "unwatched")
	time.Sleep(10 * settle)
	if rig.holds("unwatched") {
		t.Fatal("an unwatched file was ingested")
	}
}

func TestAWatchThatCannotStartLeavesTheStoreUnwatched(t *testing.T) {
	t.Parallel()
	if w := startWatch(filepath.Join(t.TempDir(), "missing"), fsnotify.NewWatcher, func(string) {}); w != nil {
		t.Fatal("a watcher started over a missing directory")
	}
}

func TestANewDirectoryFilesAreReportedAndHiddenOnesSkipped(t *testing.T) {
	t.Parallel()
	rig := watched(t)
	dir := filepath.Join(rig.root, "fresh")
	for _, f := range []string{"fresh/a.md", "fresh/.hid/b.md", "fresh/.dot.md", "fresh/c.txt"} {
		err := os.MkdirAll(filepath.Dir(filepath.Join(rig.root, f)), 0o755)
		asserts.NoErr(t, err)
		err = os.WriteFile(filepath.Join(rig.root, f), []byte("x"), 0o644)
		asserts.NoErr(t, err)
	}
	var seen []string
	addTree(rig.store.watcher, rig.root, dir, func(rel string) { seen = append(seen, rel) })
	if !equalStrings(seen, []string{"fresh/a.md"}) {
		t.Fatalf("reported = %v", seen)
	}
}

func TestIngestChangedOfAVanishedFileEmptiesItsContainer(t *testing.T) {
	t.Parallel()
	rig := newRig(t, Options{NoWatch: true})
	rig.save(t, testNoteMd, "going")
	err := os.Remove(rig.path(testNoteMd))
	asserts.NoErr(t, err)
	rig.store.ingestChanged(testNoteMd)
	if got, _ := rig.store.HasBody(bg(), []string{testNoteMd}); got[testNoteMd] != 0 {
		t.Fatalf("blocks = %v", got)
	}
	rig.store.Close()
	rig.store.ingestChanged(testNoteMd)
}
