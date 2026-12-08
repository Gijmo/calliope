package desktop

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/fsnotify/fsnotify"

	"git.notusmi.com/rob/aiws-lib/resilience/debounce"
)

// startWatch watches root and every directory under it, calling onChange with
// the root-relative path of each file an event names. A directory created later
// is watched from then on. It answers nil when the watch cannot start; a watcher
// that fails later simply stops reporting.
func startWatch(
	root string,
	newWatcher func() (*fsnotify.Watcher, error),
	onChange func(rel string),
) *fsnotify.Watcher {
	watcher, err := newWatcher()
	if err != nil {
		return nil
	}
	err = watcher.Add(root)
	if err != nil {
		_ = watcher.Close()

		return nil
	}
	addTree(watcher, root, root, nil)
	go func() {
		for ev := range watcher.Events {
			if ev.Has(fsnotify.Create) && isDir(ev.Name) {
				addTree(watcher, root, ev.Name, onChange)
			}
			if ev.Op != fsnotify.Chmod {
				onChange(nodeIDOf(root, ev.Name))
			}
		}
	}()
	go func() {
		for range watcher.Errors {
		}
	}()

	return watcher
}

func isDir(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.IsDir()
}

// addTree watches every directory under dir (dot-named ones excepted) and
// reports the served files already in them to onChange when it is not nil: a
// file can land in a new directory before its watch is in place.
func addTree(watcher *fsnotify.Watcher, root, dir string, onChange func(rel string)) {
	_ = filepath.WalkDir(dir, func(path string, dirEntry fs.DirEntry, err error) error {
		if err != nil {
			slog.Debug("calliope-watch: skipping an unreadable path", "path", path, "err", err)

			return nil
		}
		if path != dir && strings.HasPrefix(dirEntry.Name(), ".") {
			if dirEntry.IsDir() {
				return filepath.SkipDir
			}

			return nil
		}
		switch {
		case dirEntry.IsDir():
			if path != root {
				_ = watcher.Add(path)
			}
		case onChange != nil && servedExt(dirEntry.Name()):
			onChange(nodeIDOf(root, path))
		}

		return nil
	})
}

// noteChanged is the watcher's callback: a served file's change is settled for
// the debounce window, per path, then ingested.
func (s *Store) noteChanged(rel string) {
	nodeID := filepath.ToSlash(rel)
	for seg := range strings.SplitSeq(nodeID, "/") {
		if strings.HasPrefix(seg, ".") {
			return
		}
	}
	if !servedExt(nodeID) {
		return
	}
	s.mu.Lock()
	debouncer := s.settlers[nodeID]
	if debouncer == nil && !s.closed.Load() {
		debouncer, _ = debounce.New(func(struct{}) struct{} {
			s.ingestChanged(nodeID)

			return struct{}{}
		}, s.debounce)
		s.settlers[nodeID] = debouncer
	}
	s.mu.Unlock()
	if debouncer != nil {
		debouncer.Call(struct{}{})
	}
}

// ingestChanged ingests a file whose change settled. A file whose content is
// what the store last projected or ingested is skipped: that is the store's own
// write coming back as an event.
func (s *Store) ingestChanged(nodeID string) {
	if s.closed.Load() {
		return
	}
	abs := filepath.Join(s.root, filepath.FromSlash(nodeID))
	raw, err := os.ReadFile(filepath.Clean(abs))
	if err == nil && s.unchanged(nodeID, string(raw)) {
		return
	}
	unlock := s.lock(abs)
	defer unlock()
	_, _ = s.ingest(context.Background(), nodeID, abs)
}

func (s *Store) unchanged(nodeID, text string) bool {
	s.mu.Lock()
	known, ok := s.projected[nodeID]
	s.mu.Unlock()

	return ok && (known == sha(text) || known == sha(lineFeeds(text)))
}
