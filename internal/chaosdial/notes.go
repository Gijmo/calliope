package chaosdial

import (
	"context"
	"fmt"
	"os"
	"slices"
)

// The notes root's identity: a distinct kind so a user note titled "Notes" can
// never be the root (the by-name key is kind and label).
const (
	NoteRootKind  = "NoteRoot"
	NoteRootLabel = "Notes"
	// AnchorsRole is the GHOST anchor predicate (urania U9): the fleet's one
	// root marker.
	AnchorsRole = "anchorsRole"
)

// Tenants are the graphs calliope owns, one per tenant. Notes predates the
// tenant split; the others are registered idempotently at first use. threads is
// the seventh: each signed thread segment is a Block slot under the Thread's
// node, its metadata facts on the slot, scoped to graph:threads.
func Tenants() []string {
	return []string{notes, "documents", "comments", "governance", issues2, "threads"}
}

// tenantEnv is the environment knob that overrides each tenant's scope.
func tenantEnv() map[string]string {
	return map[string]string{
		notes:        "CALLIOPE_NOTES_SCOPE",
		"documents":  "CALLIOPE_DOCUMENTS_SCOPE",
		"comments":   "CALLIOPE_COMMENTS_SCOPE",
		"governance": "CALLIOPE_GOVERNANCE_SCOPE",
		issues2:      "CALLIOPE_ISSUES_SCOPE",
		"threads":    "CALLIOPE_THREADS_SCOPE",
	}
}

// TenantScope is the bare-scope convention (the chaos guard registers graphs
// bare), generalised per tenant. lookup is os.LookupEnv when nil; a variable
// that is set, even to the empty string, is the scope.
func TenantScope(tenant string, lookup func(string) (string, bool)) string {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if name, ok := tenantEnv()[tenant]; ok {
		if v, set := lookup(name); set {
			return v
		}
	}

	return tenant
}

// NotesScope is the notes tenant's scope.
func NotesScope(lookup func(string) (string, bool)) string { return TenantScope(notes, lookup) }

// lowest is the deterministic pick when a mint race twins a node: the lowest
// token wins. tokens is not empty.
func lowest(tokens []string) string { return slices.Min(tokens) }

// EnsureNotesRoot finds or mints the invisible "All Notes" anchor on scope,
// singleton-safe: a re-find follows the mint, so two racing ensures converge on
// the lowest token (the loser's twin is logged loudly, never silently adopted).
// log is stderr when nil.
func EnsureNotesRoot(ctx context.Context, dial Dial, scope string, log func(string)) (string, error) {
	if log == nil {
		log = func(msg string) { fmt.Fprintln(os.Stderr, msg) }
	}
	standing, err := dial.FindByName(ctx, NoteRootKind, NoteRootLabel)
	if err != nil {
		return "", fmt.Errorf("chaosdial.Dial.FindByName: %w", err)
	}
	if len(standing) > 0 {
		winner := lowest(standing)
		if len(standing) > 1 {
			log(fmt.Sprintf("ensureNotesRoot: %d root twins on the dictionary — using lowest %s", len(standing), winner))
		}

		return winner, nil
	}
	token, err := mintNotesRoot(ctx, dial, scope)
	if err != nil {
		return "", err
	}
	settled, err := dial.FindByName(ctx, NoteRootKind, NoteRootLabel)
	if err != nil {
		return "", fmt.Errorf("chaosdial.Dial.FindByName: %w", err)
	}
	winner := token
	if len(settled) > 0 {
		winner = lowest(settled)
	}
	if len(settled) > 1 {
		log(fmt.Sprintf("ensureNotesRoot: mint race — %d twins; winner %s, this mint %s", len(settled), winner, token))
	}

	return winner, nil
}

func mintNotesRoot(ctx context.Context, dial Dial, scope string) (string, error) {
	mint, err := dial.Admit(ctx, []Op{OpCreate(NoteRootKind, NoteRootLabel)}, scope, nil)
	if err != nil {
		return "", fmt.Errorf("%w", err)
	}
	if !mint.Admitted || len(mint.Minted) != 1 {
		return "", &Error{Code: CodeAdmitRefused, Msg: "ensureNotesRoot: mint refused", Violations: mint.Violations}
	}
	token := mint.Minted[0]
	if token == "" {
		return "", newError(CodeBadResult, "ensureNotesRoot: no minted token")
	}
	edges, err := dial.Admit(ctx, []Op{
		OpAdd(token, hasname, Literal(NoteRootLabel)),
		OpAdd(token, AnchorsRole, Literal(NoteRootLabel)),
	}, scope, nil)
	if err != nil {
		return "", fmt.Errorf("%w", err)
	}
	if !edges.Admitted {
		return "", &Error{Code: CodeAdmitRefused, Msg: "ensureNotesRoot: edge admit refused", Violations: edges.Violations}
	}

	return token, nil
}
