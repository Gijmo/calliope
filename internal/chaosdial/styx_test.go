package chaosdial

import (
	"context"
	"testing"
)

func TestStyxGrammar(t *testing.T) {
	for _, ok := range []string{"able-frost-casual", "styx://able-frost-casual"} {
		if !IsStyx(ok) || !IsNodeRef(ok) {
			t.Errorf("%q should be a styx address and a node ref", ok)
		}
	}
	if !IsNodeRef(hex64("a")) || IsStyx(hex64("a")) {
		t.Error("a token is a node ref and no styx")
	}
	for _, bad := range []string{
		"able-frost", "able-frost-casual-extra", "Able-frost-casual", "ab-frost-casual", "styx://", hex64("a")[1:], "",
	} {
		if IsNodeRef(bad) {
			t.Errorf("%q should not be a node ref", bad)
		}
	}
}

// countingDial counts the resolution calls a Fixture answers.
type countingDial struct {
	*Fixture
	echo, legacy int
	preEcho      bool
}

func (c *countingDial) ResolveRefsEcho(ctx context.Context, refs []string) (RefsEcho, error) {
	c.echo++
	return c.Fixture.ResolveRefsEcho(ctx, refs)
}

func (c *countingDial) ResolveNodeRefs(ctx context.Context, tokens []string) (map[string]NodeRefRow, error) {
	c.legacy++
	rows, err := c.Fixture.ResolveNodeRefs(ctx, tokens)
	if c.preEcho {
		for token, row := range rows {
			row.Ref = ""
			rows[token] = row
		}
	}
	return rows, err
}

type made struct{ token, styx string }

func twins(t *testing.T, c *countingDial) []made {
	t.Helper()
	var out []made
	for _, styx := range []string{"alpha-bravo-charli", "delta-echoes-foxtro"} {
		token := mustAdmit(t, c, []Op{OpCreate("Note", "twin")}).Minted[0]
		c.AssignStyx(token, styx)
		out = append(out, made{token, styx})
	}
	c.echo, c.legacy = 0, 0
	return out
}

func styxes(m []made) []string {
	out := []string{}
	for _, x := range m {
		out = append(out, x.styx)
	}
	return out
}

func TestResolveStyxMapsTwinsToTheRightNodes(t *testing.T) {
	c := &countingDial{Fixture: NewFixture()}
	m := twins(t, c)
	r, err := ResolveStyx(bg, c, styxes(m))
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range m {
		if r.Tokens[x.styx] != x.token {
			t.Errorf("%s resolved to %q, want %q", x.styx, r.Tokens[x.styx], x.token)
		}
	}
	reversed, _ := ResolveStyx(bg, c, []string{m[1].styx, m[0].styx})
	if reversed.Tokens[m[0].styx] != m[0].token || reversed.Tokens[m[1].styx] != m[1].token {
		t.Errorf("a reversed ask resolved to %v", reversed.Tokens)
	}
}

func TestResolveStyxJoinsOnTheEchoedRef(t *testing.T) {
	c := &countingDial{Fixture: NewFixture()}
	m := twins(t, c)
	r, err := ResolveStyx(bg, c, styxes(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.echo != 1 || c.legacy != 1 {
		t.Errorf("calls: echo %d, legacy %d; want 1 and 1", c.echo, c.legacy)
	}
	if r.Tokens[m[0].styx] != m[0].token || r.Tokens[m[1].styx] != m[1].token {
		t.Errorf("tokens = %v", r.Tokens)
	}
}

func TestResolveStyxAsksSinglyWhenChaosPredatesTheEcho(t *testing.T) {
	c := &countingDial{Fixture: NewFixture(), preEcho: true}
	m := twins(t, c)
	r, err := ResolveStyx(bg, c, styxes(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.legacy != 3 {
		t.Errorf("legacy calls = %d, want 3", c.legacy)
	}
	if r.Tokens[m[0].styx] != m[0].token || r.Tokens[m[1].styx] != m[1].token {
		t.Errorf("tokens = %v", r.Tokens)
	}
}

func TestResolveStyxMissingAndEmpty(t *testing.T) {
	c := &countingDial{Fixture: NewFixture()}
	m := twins(t, c)
	r, err := ResolveStyx(bg, c, []string{"never-minted-ghost", m[0].styx, "another-missing-one", "never-minted-ghost"})
	if err != nil {
		t.Fatal(err)
	}
	same(t, "missing, in the order sent", r.Missing, []string{"never-minted-ghost", "another-missing-one"})
	if len(r.Tokens) != 1 || r.Tokens[m[0].styx] != m[0].token {
		t.Errorf("tokens = %v", r.Tokens)
	}
	c.echo, c.legacy = 0, 0
	empty, _ := ResolveStyx(bg, c, nil)
	if c.echo+c.legacy != 0 || len(empty.Tokens) != 0 || len(empty.Missing) != 0 {
		t.Error("no refs asks nothing")
	}
	c.echo, c.legacy = 0, 0
	only, _ := ResolveStyx(bg, c, []string{"never-minted-ghost"})
	if c.echo != 1 || c.legacy != 0 || len(only.Missing) != 1 {
		t.Errorf("only unknown styx: echo %d, legacy %d, missing %v", c.echo, c.legacy, only.Missing)
	}
}

func TestResolveStyxCallsStayFixedWhateverTheBatch(t *testing.T) {
	c := &countingDial{Fixture: NewFixture()}
	refs := []string{}
	words := []string{"river", "mango", "cedar", "lunar", "ember"}
	for i := range 25 {
		token := mustAdmit(t, c, []Op{OpCreate("Note", "n")}).Minted[0]
		styx := words[i%5] + "-" + words[(i/5)%5] + "-" + "tide"
		if i >= 5 {
			styx = words[i%5] + "-" + words[(i/5)%5] + "-moss"
		}
		c.AssignStyx(token, styx)
		refs = append(refs, styx)
	}
	c.echo, c.legacy = 0, 0
	if _, err := ResolveStyx(bg, c, refs); err != nil {
		t.Fatal(err)
	}
	if c.echo+c.legacy > 2 {
		t.Errorf("resolution calls = %d, want at most 2", c.echo+c.legacy)
	}
	c.echo, c.legacy = 0, 0
	if _, err := ResolveStyx(bg, c, refs[:1]); err != nil {
		t.Fatal(err)
	}
	if c.echo+c.legacy > 2 {
		t.Errorf("resolution calls for one ref = %d, want at most 2", c.echo+c.legacy)
	}
}
