package notes

import "testing"

func TestExtractInlineTags(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"normalized deduped sorted", "a #Journal note with #brain-soup and #journal", []string{testBrainSoup, testJournal}},
		{"path segments", "#a/b nested", []string{testAB}},
		{"no mid-word hit", "x#not-a-tag", []string{}},
		{"leading digit", "#9nope leading digit", []string{}},
		{"double hash", "##nope double hash", []string{}},
		{"parens are not a boundary", "(#no) parens aren't boundaries", []string{}},
		{"line start", "line one\n#yes at line start", []string{"#yes"}},
		{"url fragment", "From <https://mail.google.com/mail/u/0/#inbox/FMfcgzGrblhftmnGmMDXhFFlnVnRqHxL>", []string{}},
		{"hex colors", "swatch #fff and accent #deadbeef and #cafe", []string{}},
		{"digit-led hex", "css var #4a90d9 unchanged", []string{}},
		{"real word at a hex length", "#deadline is not a color", []string{"#deadline"}},
		{"span closes", "merge on `closes #issue` mapping", []string{}},
		{"span join", "the leg holds `JOIN #forge` always", []string{}},
		{"span two tags", "inline `#Alpha #beta` extract", []string{}},
		{"double span", "``a ` #nope`` then #yes", []string{"#yes"}},
		{"span then tag", "`x` #after", []string{"#after"}},
		{"unpaired run", "a stray ` then #real", []string{"#real"}},
		{"double run closes late", "``open ` #still-code ` x``", []string{}},
		{"double run never closes", "``never closed ` #live", []string{"#live"}},
		{"fenced block", "#before\n```bash\n #comment\n```\n#after", []string{"#after", "#before"}},
		{"tilde fence indented", "   ~~~\n #in\n   ~~~\n #out", []string{testOut}},
		{"other fence char does not close", "~~~\n```\n #in\n~~~\n #out", []string{testOut}},
		{"shorter fence does not close", "````\n```\n #in\n`````\n #out", []string{testOut}},
		{"fence with text does not close", "```\n``` x\n #in\n```\n #out", []string{testOut}},
		{"trailing space closes", "```\n #in\n```  \n #out", []string{testOut}},
		{"four spaces is not a fence", "    ```\n #live", []string{"#live"}},
		{"unclosed fence", "```\n #in\n #also-in", []string{}},
		{"span of unequal runs", "`` #x ` ``", []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			same(t, ExtractInlineTags(c.text), c.want)
		})
	}
}

func TestMaskCode(t *testing.T) {
	t.Parallel()
	cases := [][2]string{
		{"a `b` c", "a     c"},
		{"x\n```\ncode\n```\ny", "x\n\n\n\ny"},
		{"no code", "no code"},
		{"a ` b", "a ` b"},
		{"a`b`a", "a   a"},
		{"`x`q`q", "   q`q"},
		{"`é` z", "    z"},
	}
	for _, c := range cases {
		if got := MaskCode(c[0]); got != c[1] {
			t.Errorf("MaskCode(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestNormalizeTag(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]string{
		"Journal":     testJournal,
		"#Brain-Soup": testBrainSoup,
		"#brainsoup/": "#brainsoup",
		"brainsoup//": "#brainsoup",
	} {
		if got := NormalizeTag(input); got != want {
			t.Errorf("NormalizeTag(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestIsJunkTag(t *testing.T) {
	t.Parallel()
	for _, junk := range []string{testA6d189, testFff, "#cafe", "#deadbeef", "fff"} {
		if !IsJunkTag(junk) {
			t.Errorf("IsJunkTag(%q) = false, want true", junk)
		}
	}
	for _, fine := range []string{testBrainSoup, "#f9", "#abcde", testJournal, "#cafes"} {
		if IsJunkTag(fine) {
			t.Errorf("IsJunkTag(%q) = true, want false", fine)
		}
	}
}

func TestComputeTagDelta(t *testing.T) {
	t.Parallel()
	t.Run("inline replaces inline, explicit is untouchable", func(t *testing.T) {
		t.Parallel()
		standing := []TagRow{{"#a", SourceInline}, {"#b", SourceInline}, {testJournal, SourceExplicit}}
		delta := ComputeTagDelta(standing, TagNext{Inline: []string{"#b", "#c"}})
		same(t, delta.ToAdd, []TagRow{{"#c", SourceInline}})
		same(t, delta.ToRemove, []string{"#a"})
	})
	t.Run("explicit is additive and never demotes or removes", func(t *testing.T) {
		t.Parallel()
		delta := ComputeTagDelta([]TagRow{{"#x", SourceInline}}, TagNext{Explicit: []string{"#x", testJournal}})
		same(t, delta.ToAdd, []TagRow{{testJournal, SourceExplicit}})
		same(t, delta.ToRemove, []string{})
	})
	t.Run("a standing explicit tag survives an empty inline set", func(t *testing.T) {
		t.Parallel()
		delta := ComputeTagDelta([]TagRow{{testJournal, SourceExplicit}}, TagNext{Inline: []string{}})
		same(t, delta.ToAdd, []TagRow{})
		same(t, delta.ToRemove, []string{})
	})
	t.Run("junk is dropped on both provenance paths", func(t *testing.T) {
		t.Parallel()
		delta := ComputeTagDelta(nil, TagNext{
			Explicit: []string{testA6d189, "#keepme"},
			Inline:   []string{"#babbf1", testAlsokeep, testAlsokeep},
		})
		same(t, delta.ToAdd, []TagRow{{testAlsokeep, SourceInline}, {"#keepme", SourceExplicit}})
		heal := ComputeTagDelta([]TagRow{{"#ca9ee6", SourceInline}}, TagNext{Inline: []string{"#fine"}})
		same(t, heal.ToRemove, []string{"#ca9ee6"})
	})
	t.Run("nothing asserted changes nothing", func(t *testing.T) {
		t.Parallel()
		delta := ComputeTagDelta([]TagRow{{"#a", SourceInline}, {"#a", SourceInline}}, TagNext{})
		same(t, delta.ToAdd, []TagRow{})
		same(t, delta.ToRemove, []string{})
	})
	t.Run("additions are ordered by collation", func(t *testing.T) {
		t.Parallel()
		delta := ComputeTagDelta(nil, TagNext{Explicit: []string{testAb, testAB2, testAB3, testA1, testAB}})
		got := make([]string, 0, len(delta.ToAdd))
		for _, r := range delta.ToAdd {
			got = append(got, r.Tag)
		}
		same(t, got, []string{testAB3, testAB2, testAB, testA1, testAb})
	})
}

func TestCollate(t *testing.T) {
	t.Parallel()
	sign := func(n int) int {
		switch {
		case n < 0:
			return -1
		case n > 0:
			return 1
		}

		return 0
	}
	cases := []struct {
		a, b string
		want int
	}{
		{testAB3, testAB2, -1},
		{testAB2, testAB, -1},
		{testAB, testA1, -1},
		{testA1, testAb, -1},
		{testAb, testA1, 1},
		{"#a", testAb, -1},
		{testAb, "#a", 1},
		{"#same", "#same", 0},
		{"#é", "#e", 1},
	}
	for _, c := range cases {
		if got := sign(Collate(c.a, c.b)); got != c.want {
			t.Errorf("Collate(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

const testAB = "#a/b"

const testOut = "#out"

const testAlsokeep = "#alsokeep"

const testAb = "#ab"

const testAB2 = "#a-b"

const testAB3 = "#a_b"

const testA1 = "#a1"
