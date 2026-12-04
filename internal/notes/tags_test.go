package notes

import "testing"

func TestExtractInlineTags(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"normalized deduped sorted", "a #Journal note with #brain-soup and #journal", []string{"#brain-soup", "#journal"}},
		{"path segments", "#a/b nested", []string{"#a/b"}},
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
		{"tilde fence indented", "   ~~~\n #in\n   ~~~\n #out", []string{"#out"}},
		{"other fence char does not close", "~~~\n```\n #in\n~~~\n #out", []string{"#out"}},
		{"shorter fence does not close", "````\n```\n #in\n`````\n #out", []string{"#out"}},
		{"fence with text does not close", "```\n``` x\n #in\n```\n #out", []string{"#out"}},
		{"trailing space closes", "```\n #in\n```  \n #out", []string{"#out"}},
		{"four spaces is not a fence", "    ```\n #live", []string{"#live"}},
		{"unclosed fence", "```\n #in\n #also-in", []string{}},
		{"span of unequal runs", "`` #x ` ``", []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { same(t, ExtractInlineTags(c.text), c.want) })
	}
}

func TestMaskCode(t *testing.T) {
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
	for in, want := range map[string]string{
		"Journal":     "#journal",
		"#Brain-Soup": "#brain-soup",
		"#brainsoup/": "#brainsoup",
		"brainsoup//": "#brainsoup",
	} {
		if got := NormalizeTag(in); got != want {
			t.Errorf("NormalizeTag(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsJunkTag(t *testing.T) {
	for _, junk := range []string{"#a6d189", "#fff", "#cafe", "#deadbeef", "fff"} {
		if !IsJunkTag(junk) {
			t.Errorf("IsJunkTag(%q) = false, want true", junk)
		}
	}
	for _, fine := range []string{"#brain-soup", "#f9", "#abcde", "#journal", "#cafes"} {
		if IsJunkTag(fine) {
			t.Errorf("IsJunkTag(%q) = true, want false", fine)
		}
	}
}

func TestComputeTagDelta(t *testing.T) {
	t.Run("inline replaces inline, explicit is untouchable", func(t *testing.T) {
		standing := []TagRow{{"#a", SourceInline}, {"#b", SourceInline}, {"#journal", SourceExplicit}}
		delta := ComputeTagDelta(standing, TagNext{Inline: []string{"#b", "#c"}})
		same(t, delta.ToAdd, []TagRow{{"#c", SourceInline}})
		same(t, delta.ToRemove, []string{"#a"})
	})
	t.Run("explicit is additive and never demotes or removes", func(t *testing.T) {
		delta := ComputeTagDelta([]TagRow{{"#x", SourceInline}}, TagNext{Explicit: []string{"#x", "#journal"}})
		same(t, delta.ToAdd, []TagRow{{"#journal", SourceExplicit}})
		same(t, delta.ToRemove, []string{})
	})
	t.Run("a standing explicit tag survives an empty inline set", func(t *testing.T) {
		delta := ComputeTagDelta([]TagRow{{"#journal", SourceExplicit}}, TagNext{Inline: []string{}})
		same(t, delta.ToAdd, []TagRow{})
		same(t, delta.ToRemove, []string{})
	})
	t.Run("junk is dropped on both provenance paths", func(t *testing.T) {
		delta := ComputeTagDelta(nil, TagNext{
			Explicit: []string{"#a6d189", "#keepme"},
			Inline:   []string{"#babbf1", "#alsokeep", "#alsokeep"},
		})
		same(t, delta.ToAdd, []TagRow{{"#alsokeep", SourceInline}, {"#keepme", SourceExplicit}})
		heal := ComputeTagDelta([]TagRow{{"#ca9ee6", SourceInline}}, TagNext{Inline: []string{"#fine"}})
		same(t, heal.ToRemove, []string{"#ca9ee6"})
	})
	t.Run("nothing asserted changes nothing", func(t *testing.T) {
		delta := ComputeTagDelta([]TagRow{{"#a", SourceInline}, {"#a", SourceInline}}, TagNext{})
		same(t, delta.ToAdd, []TagRow{})
		same(t, delta.ToRemove, []string{})
	})
	t.Run("additions are ordered by collation", func(t *testing.T) {
		delta := ComputeTagDelta(nil, TagNext{Explicit: []string{"#ab", "#a-b", "#a_b", "#a1", "#a/b"}})
		got := []string{}
		for _, r := range delta.ToAdd {
			got = append(got, r.Tag)
		}
		same(t, got, []string{"#a_b", "#a-b", "#a/b", "#a1", "#ab"})
	})
}

func TestCollate(t *testing.T) {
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
		{"#a_b", "#a-b", -1},
		{"#a-b", "#a/b", -1},
		{"#a/b", "#a1", -1},
		{"#a1", "#ab", -1},
		{"#ab", "#a1", 1},
		{"#a", "#ab", -1},
		{"#ab", "#a", 1},
		{"#same", "#same", 0},
		{"#é", "#e", 1},
	}
	for _, c := range cases {
		if got := sign(Collate(c.a, c.b)); got != c.want {
			t.Errorf("Collate(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}
