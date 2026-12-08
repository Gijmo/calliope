package desktop

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// sectionSep is the editor's block separator: the join seam of the projection.
const sectionSep = "\n\n"

// servedExt reports whether a file name is a body: markdown, by extension.
func servedExt(name string) bool {
	switch extname(strings.ToLower(name)) {
	case ".md", ".markdown":
		return true
	}

	return false
}

// extname is the extension of the last slash-separated segment of p: from its
// last dot, none when that dot opens the segment or there is none.
func extname(p string) string {
	base := p[strings.LastIndex(p, "/")+1:]
	dot := strings.LastIndex(base, ".")
	if dot <= 0 {
		return ""
	}

	return base[dot:]
}

// resolve is the absolute path of a node id under root. An id that is empty,
// holds a NUL, is not markdown or escapes the root is refused.
func resolve(root, nodeID string) (string, error) {
	if nodeID == "" || strings.ContainsRune(nodeID, 0) {
		return "", refuse(CodeInvalidPath, "empty or malformed node id.")
	}
	if !servedExt(nodeID) {
		return "", refuse(CodeUnsupportedFile, nodeID+" is not a markdown body (.md/.markdown).")
	}
	abs := filepath.Join(root, filepath.FromSlash(nodeID))
	if rooted(nodeID) {
		abs = filepath.Clean(filepath.FromSlash(nodeID))
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == "" || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", refuse(CodeInvalidPath, nodeID+" escapes the served root.")
	}

	return abs, nil
}

// rooted reports whether an id names an absolute path on any platform: a
// leading slash or backslash, or a drive.
func rooted(nodeID string) bool {
	backslash := filepath.Separator == '\\' && strings.HasPrefix(nodeID, `\`)

	return strings.HasPrefix(nodeID, "/") || backslash || filepath.IsAbs(filepath.FromSlash(nodeID))
}

// nodeIDOf is the root-relative slash path of abs.
func nodeIDOf(root, abs string) string {
	rel, _ := filepath.Rel(root, abs)

	return filepath.ToSlash(rel)
}

// walkTree lists every served file under dir, skipping dot-named entries,
// sorted.
func walkTree(dir string) []string {
	var out []string
	collect(dir, &out)
	slices.Sort(out)

	return out
}

func collect(dir string, out *[]string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		abs := filepath.Join(dir, name)
		switch {
		case entry.IsDir():
			collect(abs, out)
		case entry.Type() == 0 && servedExt(name):
			*out = append(*out, abs)
		}
	}
}

// isNotExist reports a missing file.
func isNotExist(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
