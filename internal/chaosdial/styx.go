package chaosdial

import (
	"context"
	"fmt"
	"regexp"
	"slices"
)

const styxWords = `[a-z]{3,6}-[a-z]{3,6}-[a-z]{3,6}`

// The styx grammar chaos pins on the wire (stellar-core kafkatopics
// source_ref): three lowercase 3-6 letter words, bare or styx://.
const (
	// NodeHexPattern is a graph node token: 64 lowercase hex.
	NodeHexPattern = `^[0-9a-f]{64}$`
	// NodeRefPattern is a container ref, a 64-hex token or a styx address, as
	// the JSON-schema pattern the advertised input schema carries.
	NodeRefPattern = `^(?:[0-9a-f]{64}|(?:styx://)?` + styxWords + `)$`
)

var (
	styxRE    = regexp.MustCompile(`^(?:styx://)?` + styxWords + `$`)
	nodeRefRE = regexp.MustCompile(NodeRefPattern)
)

// IsStyx reports whether ref is a styx address rather than a token: it needs
// resolving.
func IsStyx(ref string) bool { return styxRE.MatchString(ref) }

// IsNodeRef reports whether ref is a token or a styx address.
func IsNodeRef(ref string) bool { return nodeRefRE.MatchString(ref) }

// Resolved is what ResolveStyx found: each ref as sent mapped to its token,
// and the refs that name no live node, in the order sent.
type Resolved struct {
	Tokens  map[string]string
	Missing []string
}

// ResolveStyx resolves styx addresses (as sent) to tokens. It makes two chaos
// calls for any number of refs and none for an empty list. A ref is joined to
// its token on the ref the dictionary echoes; a chaos that predates the echo is
// asked one ref at a time.
func ResolveStyx(ctx context.Context, dial Dial, refs []string) (Resolved, error) {
	out := Resolved{Tokens: map[string]string{}, Missing: []string{}}
	asked := dedupe(refs)
	if len(asked) == 0 {
		return out, nil
	}
	echo, err := dial.ResolveRefsEcho(ctx, asked)
	if err != nil {
		return out, fmt.Errorf("chaosdial.Dial.ResolveRefsEcho: %w", err)
	}
	out.Missing = append(out.Missing, echo.Missing...)
	found := foundRefs(echo, out.Missing)
	if len(found) == 0 {
		return out, nil
	}
	tokenOf, err := tokensByRef(ctx, dial, found)
	if err != nil {
		return out, err
	}
	for _, ref := range found {
		token, ok, err := tokenFor(ctx, dial, tokenOf, ref)
		if err != nil {
			return out, err
		}
		if !ok {
			out.Missing = append(out.Missing, ref)

			continue
		}
		out.Tokens[ref] = token
	}

	return out, nil
}

func foundRefs(echo RefsEcho, missing []string) []string {
	var found []string
	for _, row := range echo.Refs {
		if !slices.Contains(missing, row.Ref) {
			found = append(found, row.Ref)
		}
	}

	return found
}

func tokensByRef(ctx context.Context, dial Dial, found []string) (map[string]string, error) {
	byToken, err := dial.ResolveNodeRefs(ctx, found)
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.ResolveNodeRefs: %w", err)
	}
	tokenOf := map[string]string{}
	for token, row := range byToken {
		if row.Ref != "" {
			tokenOf[row.Ref] = token
		}
	}

	return tokenOf, nil
}

// tokenFor is the token a ref names: the joined one, else the one a lone ask
// for the ref answers.
func tokenFor(ctx context.Context, dial Dial, tokenOf map[string]string, ref string) (string, bool, error) {
	if token, ok := tokenOf[ref]; ok {
		return token, true, nil
	}
	single, err := dial.ResolveNodeRefs(ctx, []string{ref})
	if err != nil {
		return "", false, fmt.Errorf("chaosdial.Dial.ResolveNodeRefs: %w", err)
	}
	for t := range single {
		return t, true, nil
	}

	return "", false, nil
}

func dedupe(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}

	return out
}
