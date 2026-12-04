package chaosdial

import (
	"context"
	"errors"
	"testing"

	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

func chaosAnswering(t *testing.T, v any) (*Live, *fakeDoor) {
	t.Helper()
	door := &fakeDoor{t: t, answer: structured(v)}
	return liveOn(t, door, nil, false), door
}

func TestLiveSendsEveryVerbByName(t *testing.T) {
	chaos := &fakeDoor{t: t, answer: func(verb string, args map[string]any) (mcpclient.Reply, error) {
		switch {
		case verb == "held_blobs":
			return replyOf(map[string]any{"held": []any{}}), nil
		case verb == "resolve_node_refs" && args["missing_ok"] == true:
			return replyOf(map[string]any{"refs": []any{}, "missing": []any{}}), nil
		case verb == "resolve_node_refs":
			return replyOf(map[string]any{}), nil
		}
		return replyOf([]any{}), nil
	}}
	themis := &fakeDoor{t: t, answer: structured(map[string]any{"admitted": true})}
	d := liveOn(t, chaos, themis, false)
	token := hex64("a")
	steps := []func() error{
		func() error { _, err := d.Admit(bg, nil, "s", nil); return err },
		func() error { _, err := d.FindByName(bg, "k", "l"); return err },
		func() error { _, err := d.ResolveNodes(bg, []string{token}); return err },
		func() error { _, err := d.ResolveNodeRefs(bg, []string{token}); return err },
		func() error { _, err := d.ResolveRefsEcho(bg, []string{token}); return err },
		func() error { _, err := d.FindByValue(bg, "g", "p", "v"); return err },
		func() error { _, err := d.Edges(bg, token); return err },
		func() error { _, err := d.PlacedEdges(bg, token); return err },
		func() error { _, err := d.Referrers(bg, token); return err },
		func() error { return d.RegisterGraph(bg, "g") },
		func() error { _, err := d.QuadsFrom(bg, []string{token}, nil, nil, ""); return err },
		func() error { _, err := d.ResolveScalars(bg, []string{token}); return err },
		func() error { _, err := d.History(bg, []string{token}, nil, ""); return err },
		func() error { _, err := d.HeldBlobs(bg, ""); return err },
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	same(t, "themis verbs", themis.verbs(), []string{"admit"})
	same(t, "chaos verbs", chaos.verbs(), []string{
		"find_by_name", "resolve_nodes", "resolve_node_refs", "resolve_node_refs", "find_by_value",
		"materialize_edges", "materialize_edges", "quads_to", "register_graph", "quads_from",
		"resolve_scalars", "history", "held_blobs",
	})
}

func TestLiveResultWrapper(t *testing.T) {
	cases := []struct {
		name       string
		structured any
		want       map[string]string
	}{
		{"unwraps a lone {result}", map[string]any{"result": map[string]any{"k": "v"}}, map[string]string{"k": "v"}},
		{"keeps a {result} that has company", map[string]any{"result": 1, "x": 2}, map[string]string{"result": "1", "x": "2"}},
		{"keeps a lone key that is not result", map[string]any{"a": 1}, map[string]string{"a": "1"}},
		{"leaves null as null", nil, map[string]string{}},
		{"leaves a bare string alone", "a", map[string]string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, _ := chaosAnswering(t, c.structured)
			got, err := d.ResolveNodes(bg, []string{hex64("a")})
			if err != nil {
				t.Fatal(err)
			}
			same(t, "answer", got, c.want)
		})
	}
}

func TestLiveTextBlocksStandInForStructuredContent(t *testing.T) {
	door := &fakeDoor{t: t, answer: func(string, map[string]any) (mcpclient.Reply, error) {
		return mcpclient.Reply{Texts: []string{`{"k":"v"}`}}, nil
	}}
	got, err := liveOn(t, door, nil, false).ResolveNodes(bg, []string{hex64("a")})
	if err != nil {
		t.Fatal(err)
	}
	same(t, "answer", got, map[string]string{"k": "v"})
}

func TestLiveRefusals(t *testing.T) {
	door := &fakeDoor{t: t, answer: refusedWith("denied", "d")}
	_, err := liveOn(t, door, nil, false).FindByName(bg, "k", "l")
	wantErr(t, err, CodeWireError, `find_by_name: {"code":"denied","detail":"d"}`)

	door = &fakeDoor{t: t, answer: refusedWith("conflict", "held")}
	_, err = liveOn(t, door, nil, false).FindByName(bg, "k", "l")
	wantErr(t, err, CodeConflict, "find_by_name: conflict: held")
}

func TestLiveTransportFailureIsReturnedAsItself(t *testing.T) {
	boom := errors.New("boom")
	door := &fakeDoor{t: t, answer: func(string, map[string]any) (mcpclient.Reply, error) { return mcpclient.Reply{}, boom }}
	if _, err := liveOn(t, door, nil, false).FindByName(bg, "k", "l"); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
}

func TestLiveEndpoints(t *testing.T) {
	env := func(vars map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
	}
	cases := []struct {
		name   string
		opts   Options
		themis string
		chaos  string
	}{
		{"trailing slashes drop", Options{ThemisURL: "http://themis-x:8203///"}, "http://themis-x:8203", DefaultChaosURL},
		{"chaos base", Options{ChaosURL: "http://chaos-x:8209//"}, DefaultThemisURL, "http://chaos-x:8209"},
		{"defaults", Options{}, "http://themis", "http://chaos"},
		{"the REST env decides when no URL is given", Options{Lookup: env(map[string]string{
			EnvThemisRESTURL: "http://themis-r:8203/", EnvChaosRESTURL: "http://chaos-r:8209",
		})}, "http://themis-r:8203", "http://chaos-r:8209"},
		{"an explicit chaos URL never inherits the cluster's chaos base", Options{
			ChaosURL: "http://chaos:8209", Lookup: env(map[string]string{EnvChaosRESTURL: "http://chaos-r:8209"}),
		}, DefaultThemisURL, "http://chaos:8209"},
		{"an explicit themis URL never inherits the themis base", Options{
			ThemisURL: "http://themis:8203", Lookup: env(map[string]string{EnvThemisRESTURL: "http://themis-r:8203"}),
		}, "http://themis:8203", DefaultChaosURL},
		{"a blank REST base is no REST base", Options{ThemisRESTURL: "   "}, DefaultThemisURL, DefaultChaosURL},
		{"every trailing slash of a REST base is dropped", Options{ThemisRESTURL: "  http://themis-r2:8203///  "}, "http://themis-r2:8203", DefaultChaosURL},
		{"the REST URL wins over the themis URL", Options{ThemisURL: "http://themis:8200", ThemisRESTURL: "http://themis:8203/"}, "http://themis:8203", DefaultChaosURL},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ep := c.opts.endpoints()
			if ep.themis != c.themis || ep.chaos != c.chaos {
				t.Errorf("endpoints = %q, %q; want %q, %q", ep.themis, ep.chaos, c.themis, c.chaos)
			}
		})
	}
}

func TestLiveDirectCaptureFlag(t *testing.T) {
	on := func(string) (string, bool) { return "on", true }
	for _, v := range []string{"off", "true", "1", "yes", "", "ON"} {
		o := Options{Lookup: func(string) (string, bool) { return v, true }}
		if o.endpoints().direct {
			t.Errorf("CALLIOPE_DIRECT_CAPTURE=%q enabled it; only the word on does", v)
		}
	}
	if !(Options{Lookup: on}).endpoints().direct {
		t.Error("CALLIOPE_DIRECT_CAPTURE=on did not enable it")
	}
	if (Options{Lookup: on, ThemisURL: "http://themis:8200"}).endpoints().direct ||
		(Options{Lookup: on, ChaosURL: "http://chaos:8209"}).endpoints().direct {
		t.Error("a dial built for another engine inherited the cluster's flip")
	}
	no := false
	if (Options{Lookup: on, DirectCapture: &no}).endpoints().direct {
		t.Error("DirectCapture=false lost to the environment")
	}
	yes := true
	if !(Options{DirectCapture: &yes, ThemisURL: "http://themis:8200", ChaosURL: "http://chaos:8209"}).endpoints().direct {
		t.Error("DirectCapture=true was ignored")
	}
}

var ops1 = []Op{{"op": "createNode", "kind": "Note", "label": "n"}}

func TestLiveAdmitArguments(t *testing.T) {
	themis := &fakeDoor{t: t, answer: structured(map[string]any{"admitted": true})}
	d := liveOn(t, nil, themis, false)
	exp := []Expect{{S: "a", Predicate: "p", Held: []Held{HeldLiteral("x")}}}
	for _, e := range [][]Expect{nil, {}, exp} {
		if _, err := d.Admit(bg, ops1, "s", e); err != nil {
			t.Fatal(err)
		}
	}
	opsWire := asJSON(t, ops1)
	same(t, "no expect", themis.calls[0].args, map[string]any{"ops": opsWire, "scope": "s"})
	same(t, "empty expect", themis.calls[1].args, map[string]any{"ops": opsWire, "scope": "s"})
	same(t, "expect", themis.calls[2].args, map[string]any{"ops": opsWire, "scope": "s", "expect": asJSON(t, exp)})
}

func TestLiveAdmitResults(t *testing.T) {
	admit := func(v any) (AdmitResult, error) {
		themis := &fakeDoor{t: t, answer: structured(v)}
		return liveOn(t, nil, themis, false).Admit(bg, ops1, "s", nil)
	}
	empty, err := admit(map[string]any{})
	if err != nil || empty.Admitted || len(empty.Minted) != 0 || len(empty.Violations) != 0 || empty.Tx != nil {
		t.Errorf("an answer naming nothing = %+v, %v", empty, err)
	}
	if res, _ := admit(map[string]any{"ok": true}); !res.Admitted {
		t.Error("ok stands in for admitted")
	}
	if res, _ := admit(map[string]any{"admitted": false, "ok": true}); res.Admitted {
		t.Error("admitted wins when both are stated")
	}
	full, _ := admit(map[string]any{"admitted": true, "minted": []any{1, "b"}, "violations": []any{map[string]any{"v": 1}}, "tx": 5})
	if !full.Admitted || len(full.Minted) != 2 || full.Minted[0] != "1" || full.Minted[1] != "b" ||
		len(full.Violations) != 1 || full.Tx == nil || *full.Tx != 5 {
		t.Errorf("full answer = %+v", full)
	}
	stringTx, _ := admit(map[string]any{"admitted": true, "tx": "5"})
	if stringTx.Tx != nil {
		t.Error("tx is read only when a number")
	}
	for _, raw := range []any{nil, "x"} {
		_, err := admit(raw)
		wantErr(t, err, CodeBadResult, "admit: empty result")
	}
}

func TestLiveAdmitTextStandsInForStructuredContent(t *testing.T) {
	themis := &fakeDoor{t: t, answer: func(string, map[string]any) (mcpclient.Reply, error) {
		return mcpclient.Reply{Structured: []byte("null"), Texts: []string{`{"admitted":true,"minted":[7]}`}}, nil
	}}
	res, err := liveOn(t, nil, themis, false).Admit(bg, ops1, "s", nil)
	if err != nil || !res.Admitted || len(res.Minted) != 1 || res.Minted[0] != "7" {
		t.Errorf("text fallback = %+v, %v", res, err)
	}
	for _, reply := range []mcpclient.Reply{
		{},
		{Texts: []string{""}},
		{Structured: []byte("null")},
		{Structured: []byte(`{"result":null}`)},
	} {
		themis := &fakeDoor{t: t, answer: func(string, map[string]any) (mcpclient.Reply, error) { return reply, nil }}
		_, err := liveOn(t, nil, themis, false).Admit(bg, ops1, "s", nil)
		wantErr(t, err, CodeBadResult, "admit: empty result")
	}
}

func TestLiveAdmitUnwrapsALoneResultOnly(t *testing.T) {
	admit := func(v any) AdmitResult {
		themis := &fakeDoor{t: t, answer: structured(v)}
		res, _ := liveOn(t, nil, themis, false).Admit(bg, ops1, "s", nil)
		return res
	}
	if res := admit(map[string]any{"result": map[string]any{"admitted": true, "minted": []any{"m"}}}); len(res.Minted) != 1 || res.Minted[0] != "m" {
		t.Errorf("lone result = %+v", res)
	}
	if res := admit(map[string]any{"result": map[string]any{"admitted": true}, "extra": 1}); res.Admitted {
		t.Error("a result with company was unwrapped")
	}
}

func TestLiveAdmitRefusals(t *testing.T) {
	themis := &fakeDoor{t: t, answer: refusedWith("conflict", "slot held")}
	_, err := liveOn(t, nil, themis, false).Admit(bg, ops1, "s", nil)
	wantErr(t, err, CodeConflict, "admit: conflict: slot held")
	themis = &fakeDoor{t: t, answer: refusedWith("denied", "no grant")}
	_, err = liveOn(t, nil, themis, false).Admit(bg, ops1, "s", nil)
	wantErr(t, err, CodeWireError, `admit: {"code":"denied","detail":"no grant"}`)
	boom := errors.New("boom")
	themis = &fakeDoor{t: t, answer: func(string, map[string]any) (mcpclient.Reply, error) { return mcpclient.Reply{}, boom }}
	if _, err := liveOn(t, nil, themis, false).Admit(bg, ops1, "s", nil); !errors.Is(err, boom) || CodeOf(err) != "" {
		t.Errorf("a transport failure is rethrown as itself: %v", err)
	}
}

func TestLiveFlagOffNeverCaptures(t *testing.T) {
	chaos := &fakeDoor{t: t, answer: structured(map[string]any{})}
	themis := &fakeDoor{t: t, answer: structured(map[string]any{"admitted": true})}
	if _, err := liveOn(t, chaos, themis, false).Admit(bg, ops1, "notes", nil); err != nil {
		t.Fatal(err)
	}
	if len(chaos.calls) != 0 || len(themis.calls) != 1 {
		t.Errorf("chaos %d calls, themis %d", len(chaos.calls), len(themis.calls))
	}
}

func TestLiveReadArgumentsAndShaping(t *testing.T) {
	d, door := chaosAnswering(t, []any{})
	if _, err := d.QuadsFrom(bg, []string{"s"}, ptr(int64(5)), []string{"p"}, "g"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.QuadsFrom(bg, []string{"s"}, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	same(t, "quadsFrom named", door.calls[0].args,
		map[string]any{"subjects": []any{"s"}, "as_of_tx": float64(5), "predicates": []any{"p"}, "graph": "g"})
	same(t, "quadsFrom absent", door.calls[1].args,
		map[string]any{"subjects": []any{"s"}, "as_of_tx": nil, "predicates": nil, "graph": nil})

	rows, _ := chaosAnswering(t, []any{
		[]any{1, "p", true, nil}, []any{"a", "b", "c"}, "abcd", []any{"s", "p", "o", "g", "extra"},
	})
	got, err := rows.QuadsFrom(bg, []string{"s"}, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	same(t, "four-wide rows only", got, []QuadRow{{S: "1", P: "p", O: "true", G: ""}, {S: "s", P: "p", O: "o", G: "g"}})
	notRows, _ := chaosAnswering(t, map[string]any{})
	if got, _ := notRows.QuadsFrom(bg, []string{"s"}, nil, nil, ""); len(got) != 0 {
		t.Errorf("a reply that is not a row list = %+v", got)
	}
}

func TestLiveQuadsFromAcceptsBareAndItemsShapes(t *testing.T) {
	row := []any{hex64("a"), "related", hex64("b"), hex64("c")}
	want := []QuadRow{{S: hex64("a"), P: "related", O: hex64("b"), G: hex64("c")}}
	for _, v := range []any{[]any{row}, map[string]any{"items": []any{row}}} {
		d, _ := chaosAnswering(t, v)
		got, _ := d.QuadsFrom(bg, []string{hex64("a")}, nil, nil, "")
		same(t, "rows", got, want)
	}
	d, _ := chaosAnswering(t, map[string]any{"items": []any{}})
	if got, _ := d.QuadsFrom(bg, []string{hex64("a")}, nil, nil, ""); len(got) != 0 {
		t.Errorf("empty items = %+v", got)
	}
}

func TestLiveFindByNameAndValueKeepOnlyTokens(t *testing.T) {
	token := hex64("d")
	for name, find := range map[string]func(*Live) ([]string, error){
		"name":  func(l *Live) ([]string, error) { return l.FindByName(bg, "note", "x") },
		"value": func(l *Live) ([]string, error) { return l.FindByValue(bg, "notes", "hasType", "Note") },
	} {
		for _, c := range []struct {
			reply any
			want  []string
		}{
			{[]any{token, "not-a-token"}, []string{token}},
			{map[string]any{"items": []any{token, "not-a-token"}}, []string{token}},
			{map[string]any{"items": []any{}}, []string{}},
			{map[string]any{"items": []any{token}, "more": 1}, []string{}},
			{map[string]any{"rows": []any{token}}, []string{}},
			{nil, []string{}},
		} {
			d, _ := chaosAnswering(t, c.reply)
			got, err := find(d)
			if err != nil {
				t.Fatal(err)
			}
			same(t, name+" of "+string(asJSONBytes(c.reply)), got, c.want)
		}
	}
	d, door := chaosAnswering(t, []any{})
	_, _ = d.FindByValue(bg, "notes", "hasType", "Note")
	same(t, "find_by_value args", door.calls[0].args, map[string]any{"graph": "notes", "predicate": "hasType", "value": "Note"})
}

func TestLivePlacedEdges(t *testing.T) {
	node, other, g := hex64("a"), hex64("b"), hex64("c")
	d, door := chaosAnswering(t, map[string]any{"edges": []any{
		map[string]any{"predicate": "hasName", "value": "A", "is_node": false, "graph": "notes"},
		map[string]any{"predicate": "parent", "value": other, "is_node": true, "graph": g},
		map[string]any{"predicate": "tree_content", "value": "17", "is_node": false, "domain": "blob", "graph": g},
	}})
	got, err := d.PlacedEdges(bg, node)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "placed", got, []PlacedEdge{
		{Subject: node, Predicate: "hasName", Value: "A", IsNode: false, Domain: "scalar", Graph: ScopeHash("notes")},
		{Subject: node, Predicate: "parent", Value: other, IsNode: true, Domain: "node", Graph: g},
		{Subject: node, Predicate: "tree_content", Value: "17", IsNode: false, Domain: "blob", Graph: g},
	})
	same(t, "call", door.calls, []call{{verb: "materialize_edges", args: map[string]any{"node": node, "full": true}}})

	keep, _ := chaosAnswering(t, map[string]any{"edges": []any{
		map[string]any{"predicate": "hasName", "value": "A", "is_node": false, "graph": ""},
	}})
	if edges, _ := keep.PlacedEdges(bg, node); len(edges) != 1 || edges[0].Graph != "" {
		t.Errorf("an empty graph stays empty: %+v", edges)
	}
	for _, reply := range []any{map[string]any{"nope": true}, nil} {
		d, _ := chaosAnswering(t, reply)
		if edges, err := d.PlacedEdges(bg, node); err != nil || len(edges) != 0 {
			t.Errorf("a reply without edges = %+v, %v", edges, err)
		}
	}
}

func TestLiveEdgesDomains(t *testing.T) {
	d, door := chaosAnswering(t, map[string]any{"edges": []any{
		map[string]any{"predicate": "a", "value": "x", "is_node": false},
		map[string]any{"predicate": "b", "value": "n", "is_node": true},
		map[string]any{"predicate": "c", "value": "9", "is_node": false, "domain": "blob"},
	}})
	got, _ := d.Edges(bg, hex64("a"))
	same(t, "edges", got, []NodeEdge{
		{Predicate: "a", Value: "x", IsNode: false, Domain: "scalar"},
		{Predicate: "b", Value: "n", IsNode: true, Domain: "node"},
		{Predicate: "c", Value: "9", IsNode: false, Domain: "blob"},
	})
	same(t, "edges args", door.calls[0].args, map[string]any{"node": hex64("a")})
}

func TestLiveReferrers(t *testing.T) {
	node, other, g := hex64("a"), hex64("b"), hex64("c")
	quad := map[string]any{"s": other, "predicate": "related", "o": node, "o_domain": "node", "g": g}
	want := []PlacedEdge{{Subject: other, Predicate: "related", Value: node, IsNode: true, Domain: "node", Graph: g}}
	for _, reply := range []any{[]any{quad}, map[string]any{"items": []any{quad}}} {
		d, _ := chaosAnswering(t, reply)
		got, _ := d.Referrers(bg, node)
		same(t, "referrers", got, want)
	}
	d, door := chaosAnswering(t, []any{
		quad,
		map[string]any{"s": other, "predicate": "x", "o": node, "o_domain": "scalar", "g": g},
		map[string]any{"s": other, "predicate": "y", "o": other, "o_domain": "node", "g": g},
		map[string]any{"s": other, "predicate": "related", "o": node, "o_domain": "node", "g": ""},
	})
	got, _ := d.Referrers(bg, node)
	if len(got) != 2 || got[1].Graph != "" {
		t.Errorf("only node facts onto the node, an empty g stays empty: %+v", got)
	}
	same(t, "quads_to args", door.calls[0].args, map[string]any{"objects": []any{node}, "full": true})
	notList, _ := chaosAnswering(t, map[string]any{"rows": []any{}})
	if got, _ := notList.Referrers(bg, node); len(got) != 0 {
		t.Errorf("a non-array reply = %+v", got)
	}
}

func TestLiveResolveScalars(t *testing.T) {
	d, door := chaosAnswering(t, map[string]any{"a": 1, "b": true, "c": "s", "d": nil, "e": map[string]any{}})
	if got, _ := d.ResolveScalars(bg, nil); len(got) != 0 || len(door.calls) != 0 {
		t.Error("no hashes asks nothing")
	}
	got, _ := d.ResolveScalars(bg, []string{"h"})
	same(t, "scalars", got, map[string]string{"a": "1", "b": "true", "c": "s", "d": "", "e": ""})
	for _, reply := range []any{nil, "abc"} {
		d, _ := chaosAnswering(t, reply)
		if got, _ := d.ResolveScalars(bg, []string{"h"}); len(got) != 0 {
			t.Errorf("a null or non-object reply = %+v", got)
		}
	}
}

func TestLiveNodeRefs(t *testing.T) {
	d, _ := chaosAnswering(t, map[string]any{
		"t1": map[string]any{"label": "L", "kind": "K", "ref": "r1"},
		"t2": map[string]any{"label": "L2", "kind": "K2"},
		"t3": map[string]any{"label": "L3", "kind": "K3", "ref": 7},
		"t4": "nope",
	})
	got, _ := d.ResolveNodeRefs(bg, []string{"t1"})
	same(t, "rows", got, map[string]NodeRefRow{
		"t1": {Ref: "r1", Label: "L", Kind: "K"},
		"t2": {Label: "L2", Kind: "K2"},
		"t3": {Label: "L3", Kind: "K3"},
	})
	echo, _ := chaosAnswering(t, map[string]any{
		"refs":    []any{map[string]any{"label": "L", "kind": "K"}, map[string]any{"ref": 7, "label": "M", "kind": "K"}},
		"missing": []any{},
	})
	e, err := echo.ResolveRefsEcho(bg, []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	same(t, "echo", e, RefsEcho{
		Refs:    []NodeRefRow{{Ref: "", Label: "L", Kind: "K"}, {Ref: "7", Label: "M", Kind: "K"}},
		Missing: []string{},
	})
	for _, bad := range []any{nil, map[string]any{}, map[string]any{"refs": "x", "missing": []any{}}} {
		d, _ := chaosAnswering(t, bad)
		_, err := d.ResolveRefsEcho(bg, []string{"x"})
		wantErr(t, err, CodeBadResult, "resolve_node_refs: missing_ok answered no {refs, missing}")
	}
}

func TestLiveHistory(t *testing.T) {
	d, door := chaosAnswering(t, map[string]any{"transactions": []any{
		map[string]any{"tx": 5, "at": "2026-08-01T09:15:00Z", "author": "a", "note": "n"},
		map[string]any{"tx": "7", "at": nil, "author": 3, "note": nil},
		map[string]any{"tx": 8, "author": "b", "note": "m"},
		nil,
	}})
	got, err := d.History(bg, []string{"s"}, []string{"f"}, "")
	if err != nil {
		t.Fatal(err)
	}
	at := "2026-08-01T09:15:00Z"
	same(t, "history", got, []HistoryEntry{
		{Tx: 5, At: &at, Author: "a", Note: "n"},
		{Tx: 7, At: nil, Author: "3", Note: ""},
		{Tx: 8, At: nil, Author: "b", Note: "m"},
		{Tx: 0, At: nil, Author: "", Note: ""},
	})
	if _, err := d.History(bg, []string{"s"}, []string{"f"}, "g"); err != nil {
		t.Fatal(err)
	}
	same(t, "null graph", door.calls[0].args, map[string]any{"subjects": []any{"s"}, "follow": []any{"f"}, "graph": nil})
	same(t, "named graph", door.calls[1].args, map[string]any{"subjects": []any{"s"}, "follow": []any{"f"}, "graph": "g"})
	for _, reply := range []any{nil, map[string]any{}, map[string]any{"transactions": "x"}} {
		d, _ := chaosAnswering(t, reply)
		if got, _ := d.History(bg, []string{"s"}, []string{"f"}, ""); len(got) != 0 {
			t.Errorf("a null reply, a missing list or a non-list = %+v", got)
		}
	}
}

func TestLiveHeldBlobs(t *testing.T) {
	d, door := chaosAnswering(t, map[string]any{"held": []any{1, "2"}})
	got, _ := d.HeldBlobs(bg, "")
	same(t, "held", got, []string{"1", "2"})
	_, _ = d.HeldBlobs(bg, "g")
	same(t, "null graph", door.calls[0].args, map[string]any{"graph": nil})
	same(t, "named graph", door.calls[1].args, map[string]any{"graph": "g"})
	for _, reply := range []any{nil, map[string]any{}, map[string]any{"held": "x"}} {
		d, _ := chaosAnswering(t, reply)
		_, err := d.HeldBlobs(bg, "")
		wantErr(t, err, CodeBadResult, "held_blobs: malformed report")
	}
}

func TestLiveRegisterGraph(t *testing.T) {
	d, door := chaosAnswering(t, map[string]any{})
	if err := d.RegisterGraph(bg, "notes"); err != nil {
		t.Fatal(err)
	}
	same(t, "register_graph", door.calls, []call{{verb: "register_graph", args: map[string]any{
		"graph": "notes", "name": "notes", "author": "calliope",
	}}})
}

func TestLiveDoorsHonourTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(bg)
	cancel()
	door := &fakeDoor{t: t, answer: func(string, map[string]any) (mcpclient.Reply, error) { return mcpclient.Reply{}, ctx.Err() }}
	if _, err := liveOn(t, door, nil, false).FindByName(ctx, "k", "l"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}
