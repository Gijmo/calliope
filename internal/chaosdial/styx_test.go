package chaosdial

import (
	"context"
	"testing"
)

func TestStyxGrammar(t *testing.T) {
	t.Parallel()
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

func twins(t *testing.T, client *countingDial) []made {
	t.Helper()
	out := make([]made, 0, 2)
	for _, styx := range []string{testAlphaBravoCharli, "delta-echoes-foxtro"} {
		token := mustAdmit(t, client, []Op{OpCreate(testNote, "twin")}).Minted[0]
		client.AssignStyx(token, styx)
		out = append(out, made{token, styx})
	}
	client.echo, client.legacy = 0, 0

	return out
}

func styxes(m []made) []string {
	out := make([]string, 0, len(m))
	for _, x := range m {
		out = append(out, x.styx)
	}

	return out
}

func TestResolveStyxMapsTwinsToTheRightNodes(t *testing.T) {
	t.Parallel()
	client := &countingDial{Fixture: NewFixture()}
	made := twins(t, client)
	resolved, err := ResolveStyx(bg, client, styxes(made))
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range made {
		if resolved.Tokens[x.styx] != x.token {
			t.Errorf("%s resolved to %q, want %q", x.styx, resolved.Tokens[x.styx], x.token)
		}
	}
	reversed, _ := ResolveStyx(bg, client, []string{made[1].styx, made[0].styx})
	if reversed.Tokens[made[0].styx] != made[0].token || reversed.Tokens[made[1].styx] != made[1].token {
		t.Errorf("a reversed ask resolved to %v", reversed.Tokens)
	}
}

func TestResolveStyxJoinsOnTheEchoedRef(t *testing.T) {
	t.Parallel()
	client := &countingDial{Fixture: NewFixture()}
	made := twins(t, client)
	resolved, err := ResolveStyx(bg, client, styxes(made))
	if err != nil {
		t.Fatal(err)
	}
	if client.echo != 1 || client.legacy != 1 {
		t.Errorf("calls: echo %d, legacy %d; want 1 and 1", client.echo, client.legacy)
	}
	if resolved.Tokens[made[0].styx] != made[0].token || resolved.Tokens[made[1].styx] != made[1].token {
		t.Errorf("tokens = %v", resolved.Tokens)
	}
}

func TestResolveStyxAsksSinglyWhenChaosPredatesTheEcho(t *testing.T) {
	t.Parallel()
	client := &countingDial{Fixture: NewFixture(), preEcho: true}
	made := twins(t, client)
	resolved, err := ResolveStyx(bg, client, styxes(made))
	if err != nil {
		t.Fatal(err)
	}
	if client.legacy != 3 {
		t.Errorf("legacy calls = %d, want 3", client.legacy)
	}
	if resolved.Tokens[made[0].styx] != made[0].token || resolved.Tokens[made[1].styx] != made[1].token {
		t.Errorf("tokens = %v", resolved.Tokens)
	}
}

func TestResolveStyxMissingAndEmpty(t *testing.T) {
	t.Parallel()
	client := &countingDial{Fixture: NewFixture()}
	made := twins(t, client)
	resolved, err := ResolveStyx(
		bg,
		client,
		[]string{testNeverMintedGhost, made[0].styx, "another-missing-one", testNeverMintedGhost},
	)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "missing, in the order sent", resolved.Missing, []string{testNeverMintedGhost, "another-missing-one"})
	if len(resolved.Tokens) != 1 || resolved.Tokens[made[0].styx] != made[0].token {
		t.Errorf("tokens = %v", resolved.Tokens)
	}
	client.echo, client.legacy = 0, 0
	empty, _ := ResolveStyx(bg, client, nil)
	if client.echo+client.legacy != 0 || len(empty.Tokens) != 0 || len(empty.Missing) != 0 {
		t.Error("no refs asks nothing")
	}
	client.echo, client.legacy = 0, 0
	only, _ := ResolveStyx(bg, client, []string{testNeverMintedGhost})
	if client.echo != 1 || client.legacy != 0 || len(only.Missing) != 1 {
		t.Errorf("only unknown styx: echo %d, legacy %d, missing %v", client.echo, client.legacy, only.Missing)
	}
}

func TestResolveStyxCallsStayFixedWhateverTheBatch(t *testing.T) {
	t.Parallel()
	client := &countingDial{Fixture: NewFixture()}
	refs := make([]string, 0, 25)
	words := []string{"river", "mango", "cedar", "lunar", "ember"}
	for i := range 25 {
		token := mustAdmit(t, client, []Op{OpCreate(testNote, "n")}).Minted[0]
		styx := words[i%5] + "-" + words[(i/5)%5] + "-" + "tide"
		if i >= 5 {
			styx = words[i%5] + "-" + words[(i/5)%5] + "-moss"
		}
		client.AssignStyx(token, styx)
		refs = append(refs, styx)
	}
	client.echo, client.legacy = 0, 0
	_, err := ResolveStyx(bg, client, refs)
	if err != nil {
		t.Fatal(err)
	}
	if client.echo+client.legacy > 2 {
		t.Errorf("resolution calls = %d, want at most 2", client.echo+client.legacy)
	}
	client.echo, client.legacy = 0, 0
	_, err = ResolveStyx(bg, client, refs[:1])
	if err != nil {
		t.Fatal(err)
	}
	if client.echo+client.legacy > 2 {
		t.Errorf("resolution calls for one ref = %d, want at most 2", client.echo+client.legacy)
	}
}

const testNeverMintedGhost = "never-minted-ghost"
