package chaosdial

import (
	"context"
	"errors"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

func chaosAnswering(t *testing.T, v any) (*Live, *fakeDoor) {
	t.Helper()
	door := &fakeDoor{t: t, answer: structured(v)}

	return liveOn(t, door, nil, false), door
}

func liveSteps(live *Live) []func() error {
	return append(nodeSteps(live), historySteps(live)...)
}

func nodeSteps(live *Live) []func() error {
	token := hex64("a")

	return []func() error{
		func() error {
			_, err := live.FindByName(bg(), "k", "l")

			return err
		},
		func() error {
			_, err := live.ResolveNodes(bg(), []string{token})

			return err
		},
		func() error {
			_, err := live.ResolveNodeRefs(bg(), []string{token})

			return err
		},
		func() error {
			_, err := live.ResolveRefsEcho(bg(), []string{token})

			return err
		},
		func() error {
			_, err := live.FindByValue(bg(), "g", "p", "v")

			return err
		},
		func() error {
			_, err := live.Edges(bg(), token)

			return err
		},
		func() error {
			_, err := live.PlacedEdges(bg(), token)

			return err
		},
		func() error {
			_, err := live.Referrers(bg(), token)

			return err
		},
		func() error { return live.RegisterGraph(bg(), "g") },
	}
}

func historySteps(live *Live) []func() error {
	token := hex64("a")

	return []func() error{
		func() error {
			_, err := live.QuadsFrom(bg(), []string{token}, nil, nil, "")

			return err
		},
		func() error {
			_, err := live.ResolveScalars(bg(), []string{token})

			return err
		},
		func() error {
			_, err := live.History(bg(), []string{token}, nil, "")

			return err
		},
		func() error {
			_, err := live.HeldBlobs(bg(), "")

			return err
		},
	}
}

func TestLiveSendsEveryVerbByName(t *testing.T) {
	t.Parallel()
	chaos := &fakeDoor{t: t, answer: func(verb string, args map[string]any) (mcpclient.Reply, error) {
		switch {
		case verb == "held_blobs":
			return replyOf(map[string]any{held: []any{}}), nil
		case verb == resolveNodeRefs && args["missing_ok"] == true:
			return replyOf(map[string]any{refs2: []any{}, missing: []any{}}), nil
		case verb == resolveNodeRefs:
			return replyOf(map[string]any{}), nil
		}

		return replyOf([]any{}), nil
	}}
	themis := &fakeDoor{t: t, answer: structured(map[string]any{admitted: true})}
	live := liveOn(t, chaos, themis, false)
	steps := append([]func() error{
		func() error {
			_, err := live.Admit(bg(), nil, "s", nil)

			return err
		},
	}, liveSteps(live)...)
	for i, step := range steps {
		err := step()
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	same(t, "themis verbs", themis.verbs(), []string{"admit"})
	same(t, "chaos verbs", chaos.verbs(), []string{
		"find_by_name", "resolve_nodes", resolveNodeRefs, resolveNodeRefs, "find_by_value",
		materializeEdges, materializeEdges, "quads_to", "register_graph", "quads_from",
		"resolve_scalars", "history", "held_blobs",
	})
}

func TestLiveResultWrapper(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		structured any
		want       map[string]string
	}{
		{"unwraps a lone {result}", map[string]any{result2: map[string]any{"k": "v"}}, map[string]string{"k": "v"}},
		{"keeps a {result} that has company", map[string]any{result2: 1, "x": 2}, map[string]string{result2: "1", "x": "2"}},
		{"keeps a lone key that is not result", map[string]any{"a": 1}, map[string]string{"a": "1"}},
		{"leaves null as null", nil, map[string]string{}},
		{"leaves a bare string alone", "a", map[string]string{}},
	}
	for _, client := range cases {
		t.Run(client.name, func(t *testing.T) {
			t.Parallel()
			d, _ := chaosAnswering(t, client.structured)
			got, err := d.ResolveNodes(bg(), []string{hex64("a")})
			asserts.NoErr(t, err)
			same(t, "answer", got, client.want)
		})
	}
}

func TestLiveTextBlocksStandInForStructuredContent(t *testing.T) {
	t.Parallel()
	door := &fakeDoor{t: t, answer: func(string, map[string]any) (mcpclient.Reply, error) {
		return mcpclient.Reply{Texts: []string{`{"k":"v"}`}}, nil
	}}
	got, err := liveOn(t, door, nil, false).ResolveNodes(bg(), []string{hex64("a")})
	asserts.NoErr(t, err)
	same(t, "answer", got, map[string]string{"k": "v"})
}

func TestLiveRefusals(t *testing.T) {
	t.Parallel()
	door := &fakeDoor{t: t, answer: refusedWith("denied", "d")}
	_, err := liveOn(t, door, nil, false).FindByName(bg(), "k", "l")
	wantErr(t, err, CodeWireError, `find_by_name: {"code":"denied","detail":"d"}`)

	door = &fakeDoor{t: t, answer: refusedWith("conflict", held)}
	_, err = liveOn(t, door, nil, false).FindByName(bg(), "k", "l")
	wantErr(t, err, CodeConflict, "find_by_name: conflict: held")
}

func TestLiveTransportFailureIsReturnedAsItself(t *testing.T) {
	t.Parallel()
	boom := errBoom
	door := &fakeDoor{
		t:      t,
		answer: func(string, map[string]any) (mcpclient.Reply, error) { return mcpclient.Reply{}, boom },
	}
	_, err := liveOn(t, door, nil, false).FindByName(bg(), "k", "l")
	if !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
}

func TestLiveEndpoints(t *testing.T) {
	t.Parallel()
	env := func(vars map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vars[k]

			return v, ok
		}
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
			EnvThemisRESTURL: "http://themis-r:8203/", EnvChaosRESTURL: testHTTPChaosR8209,
		})}, "http://themis-r:8203", testHTTPChaosR8209},
		{"an explicit chaos URL never inherits the cluster's chaos base", Options{
			ChaosURL: testHTTPChaos8209, Lookup: env(map[string]string{EnvChaosRESTURL: testHTTPChaosR8209}),
		}, DefaultThemisURL, testHTTPChaos8209},
		{"an explicit themis URL never inherits the themis base", Options{
			ThemisURL: testHTTPThemis8203, Lookup: env(map[string]string{EnvThemisRESTURL: "http://themis-r:8203"}),
		}, testHTTPThemis8203, DefaultChaosURL},
		{"a blank REST base is no REST base", Options{ThemisRESTURL: "   "}, DefaultThemisURL, DefaultChaosURL},
		{
			"every trailing slash of a REST base is dropped",
			Options{ThemisRESTURL: "  http://themis-r2:8203///  "},
			"http://themis-r2:8203",
			DefaultChaosURL,
		},
		{
			"the REST URL wins over the themis URL",
			Options{ThemisURL: testHTTPThemis8200, ThemisRESTURL: "http://themis:8203/"},
			testHTTPThemis8203,
			DefaultChaosURL,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ep := c.opts.endpoints()
			if ep.themis != c.themis || ep.chaos != c.chaos {
				t.Errorf("endpoints = %q, %q; want %q, %q", ep.themis, ep.chaos, c.themis, c.chaos)
			}
		})
	}
}

func TestLiveDirectCaptureFlag(t *testing.T) {
	t.Parallel()
	enabled := func(string) (string, bool) { return "on", true }
	for _, v := range []string{"off", testTrue, "1", "yes", "", "ON"} {
		o := Options{Lookup: func(string) (string, bool) { return v, true }}
		if o.endpoints().direct {
			t.Errorf("CALLIOPE_DIRECT_CAPTURE=%q enabled it; only the word on does", v)
		}
	}
	if !(Options{Lookup: enabled}).endpoints().direct {
		t.Error("CALLIOPE_DIRECT_CAPTURE=on did not enable it")
	}
	if (Options{Lookup: enabled, ThemisURL: testHTTPThemis8200}).endpoints().direct ||
		(Options{Lookup: enabled, ChaosURL: testHTTPChaos8209}).endpoints().direct {
		t.Error("a dial built for another engine inherited the cluster's flip")
	}
	no := false
	if (Options{Lookup: enabled, DirectCapture: &no}).endpoints().direct {
		t.Error("DirectCapture=false lost to the environment")
	}
	yes := true
	if !(Options{DirectCapture: &yes, ThemisURL: testHTTPThemis8200, ChaosURL: testHTTPChaos8209}).endpoints().direct {
		t.Error("DirectCapture=true was ignored")
	}
}

func ops1() []Op {
	return []Op{{"op": createnode, kind2: testNote, label2: "n"}}
}

func TestLiveAdmitArguments(t *testing.T) {
	t.Parallel()
	themis := &fakeDoor{t: t, answer: structured(map[string]any{admitted: true})}
	d := liveOn(t, nil, themis, false)
	exp := []Expect{{S: "a", Predicate: "p", Held: []Held{HeldLiteral("x")}}}
	for _, e := range [][]Expect{nil, {}, exp} {
		_, err := d.Admit(bg(), ops1(), "s", e)
		asserts.NoErr(t, err)
	}
	opsWire := asJSON(t, ops1())
	same(t, "no expect", themis.calls[0].args, map[string]any{ops2: opsWire, scope2: "s"})
	same(t, "empty expect", themis.calls[1].args, map[string]any{ops2: opsWire, scope2: "s"})
	same(t, "expect", themis.calls[2].args, map[string]any{ops2: opsWire, scope2: "s", "expect": asJSON(t, exp)})
}

func admitFrom(t *testing.T, v any) (AdmitResult, error) {
	t.Helper()
	themis := &fakeDoor{t: t, answer: structured(v)}

	return liveOn(t, nil, themis, false).Admit(bg(), ops1(), "s", nil)
}

func TestLiveAdmitResultsReadTheAdmittedFlag(t *testing.T) {
	t.Parallel()
	empty, err := admitFrom(t, map[string]any{})
	if err != nil || empty.Admitted || len(empty.Minted) != 0 || len(empty.Violations) != 0 || empty.Tx != nil {
		t.Errorf("an answer naming nothing = %+v, %v", empty, err)
	}
	if res, _ := admitFrom(t, map[string]any{"ok": true}); !res.Admitted {
		t.Error("ok stands in for admitted")
	}
	if res, _ := admitFrom(t, map[string]any{admitted: false, "ok": true}); res.Admitted {
		t.Error("admitted wins when both are stated")
	}
}

func TestLiveAdmitResultsCarryTheirMintsViolationsAndTx(t *testing.T) {
	t.Parallel()
	full, _ := admitFrom(t, map[string]any{
		admitted:     true,
		minted2:      []any{1, "b"},
		"violations": []any{map[string]any{"v": 1}},
		"tx":         5,
	})
	if !full.Admitted || len(full.Minted) != 2 || full.Minted[0] != "1" || full.Minted[1] != "b" ||
		len(full.Violations) != 1 || full.Tx == nil || *full.Tx != 5 {
		t.Errorf("full answer = %+v", full)
	}
	stringTx, _ := admitFrom(t, map[string]any{admitted: true, "tx": "5"})
	if stringTx.Tx != nil {
		t.Error("tx is read only when a number")
	}
}

func TestLiveAdmitRefusesAnEmptyResult(t *testing.T) {
	t.Parallel()
	for _, raw := range []any{nil, "x"} {
		_, err := admitFrom(t, raw)
		wantErr(t, err, CodeBadResult, "admit: empty result")
	}
}

func TestLiveAdmitTextStandsInForStructuredContent(t *testing.T) {
	t.Parallel()
	themis := &fakeDoor{t: t, answer: func(string, map[string]any) (mcpclient.Reply, error) {
		return mcpclient.Reply{Structured: []byte("null"), Texts: []string{`{"admitted":true,"minted":[7]}`}}, nil
	}}
	res, err := liveOn(t, nil, themis, false).Admit(bg(), ops1(), "s", nil)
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
		_, err := liveOn(t, nil, themis, false).Admit(bg(), ops1(), "s", nil)
		wantErr(t, err, CodeBadResult, "admit: empty result")
	}
}

func TestLiveAdmitUnwrapsALoneResultOnly(t *testing.T) {
	t.Parallel()
	admit := func(v any) AdmitResult {
		themis := &fakeDoor{t: t, answer: structured(v)}
		res, _ := liveOn(t, nil, themis, false).Admit(bg(), ops1(), "s", nil)

		return res
	}
	if res := admit(map[string]any{result2: map[string]any{admitted: true, minted2: []any{"m"}}}); len(res.Minted) != 1 ||
		res.Minted[0] != "m" {
		t.Errorf("lone result = %+v", res)
	}
	if res := admit(map[string]any{result2: map[string]any{admitted: true}, "extra": 1}); res.Admitted {
		t.Error("a result with company was unwrapped")
	}
}

func TestLiveAdmitRefusals(t *testing.T) {
	t.Parallel()
	themis := &fakeDoor{t: t, answer: refusedWith("conflict", "slot held")}
	_, err := liveOn(t, nil, themis, false).Admit(bg(), ops1(), "s", nil)
	wantErr(t, err, CodeConflict, "admit: conflict: slot held")
	themis = &fakeDoor{t: t, answer: refusedWith("denied", "no grant")}
	_, err = liveOn(t, nil, themis, false).Admit(bg(), ops1(), "s", nil)
	wantErr(t, err, CodeWireError, `admit: {"code":"denied","detail":"no grant"}`)
	boom := errBoom
	themis = &fakeDoor{
		t:      t,
		answer: func(string, map[string]any) (mcpclient.Reply, error) { return mcpclient.Reply{}, boom },
	}
	_, err = liveOn(t, nil, themis, false).Admit(bg(), ops1(), "s", nil)
	if !errors.Is(err, boom) || CodeOf(err) != "" {
		t.Errorf("a transport failure is rethrown as itself: %v", err)
	}
}

func TestLiveFlagOffNeverCaptures(t *testing.T) {
	t.Parallel()
	chaos := &fakeDoor{t: t, answer: structured(map[string]any{})}
	themis := &fakeDoor{t: t, answer: structured(map[string]any{admitted: true})}
	_, err := liveOn(t, chaos, themis, false).Admit(bg(), ops1(), notes, nil)
	asserts.NoErr(t, err)
	if len(chaos.calls) != 0 || len(themis.calls) != 1 {
		t.Errorf("chaos %d calls, themis %d", len(chaos.calls), len(themis.calls))
	}
}

func TestLiveReadArgumentsAndShaping(t *testing.T) {
	t.Parallel()
	d, door := chaosAnswering(t, []any{})
	_, err := d.QuadsFrom(bg(), []string{"s"}, new(int64(5)), []string{"p"}, "g")
	asserts.NoErr(t, err)
	_, err = d.QuadsFrom(bg(), []string{"s"}, nil, nil, "")
	asserts.NoErr(t, err)
	same(t, "quadsFrom named", door.calls[0].args,
		map[string]any{subjects2: []any{"s"}, "as_of_tx": float64(5), "predicates": []any{"p"}, graph2: "g"})
	same(t, "quadsFrom absent", door.calls[1].args,
		map[string]any{subjects2: []any{"s"}, "as_of_tx": nil, "predicates": nil, graph2: nil})

	rows, _ := chaosAnswering(t, []any{
		[]any{1, "p", true, nil}, []any{"a", "b", "c"}, "abcd", []any{"s", "p", "o", "g", "extra"},
	})
	got, err := rows.QuadsFrom(bg(), []string{"s"}, nil, nil, "")
	asserts.NoErr(t, err)
	same(t, "four-wide rows only", got, []QuadRow{{S: "1", P: "p", O: testTrue, G: ""}, {S: "s", P: "p", O: "o", G: "g"}})
	notRows, _ := chaosAnswering(t, map[string]any{})
	if got, _ := notRows.QuadsFrom(bg(), []string{"s"}, nil, nil, ""); len(got) != 0 {
		t.Errorf("a reply that is not a row list = %+v", got)
	}
}

func TestLiveQuadsFromAcceptsBareAndItemsShapes(t *testing.T) {
	t.Parallel()
	row := []any{hex64("a"), testRelated, hex64("b"), hex64("c")}
	want := []QuadRow{{S: hex64("a"), P: testRelated, O: hex64("b"), G: hex64("c")}}
	for _, v := range []any{[]any{row}, map[string]any{items: []any{row}}} {
		d, _ := chaosAnswering(t, v)
		got, _ := d.QuadsFrom(bg(), []string{hex64("a")}, nil, nil, "")
		same(t, "rows", got, want)
	}
	d, _ := chaosAnswering(t, map[string]any{items: []any{}})
	if got, _ := d.QuadsFrom(bg(), []string{hex64("a")}, nil, nil, ""); len(got) != 0 {
		t.Errorf("empty items = %+v", got)
	}
}

func TestLiveFindByNameAndValueKeepOnlyTokens(t *testing.T) {
	t.Parallel()
	token := hex64("d")
	for name, find := range map[string]func(*Live) ([]string, error){
		"name": func(l *Live) ([]string, error) { return l.FindByName(bg(), note, "x") },
		value2: func(l *Live) ([]string, error) { return l.FindByValue(bg(), notes, "hasType", testNote) },
	} {
		for _, client := range []struct {
			reply any
			want  []string
		}{
			{[]any{token, "not-a-token"}, []string{token}},
			{map[string]any{items: []any{token, "not-a-token"}}, []string{token}},
			{map[string]any{items: []any{}}, []string{}},
			{map[string]any{items: []any{token}, "more": 1}, []string{}},
			{map[string]any{"rows": []any{token}}, []string{}},
			{nil, []string{}},
		} {
			d, _ := chaosAnswering(t, client.reply)
			got, err := find(d)
			asserts.NoErr(t, err)
			same(t, name+" of "+string(asJSONBytes(client.reply)), got, client.want)
		}
	}
	d, door := chaosAnswering(t, []any{})
	_, _ = d.FindByValue(bg(), notes, "hasType", testNote)
	same(
		t,
		"find_by_value args",
		door.calls[0].args,
		map[string]any{graph2: notes, predicate2: "hasType", value2: testNote},
	)
}

func TestLivePlacedEdges(t *testing.T) {
	t.Parallel()
	node, other, graph := hex64("a"), hex64("b"), hex64("c")
	d, door := chaosAnswering(t, map[string]any{edges: []any{
		map[string]any{predicate2: hasname, value2: "A", isNode: false, graph2: notes},
		map[string]any{predicate2: testParent, value2: other, isNode: true, graph2: graph},
		map[string]any{predicate2: testTreeContent, value2: "17", isNode: false, "domain": testBlob, graph2: graph},
	}})
	got, err := d.PlacedEdges(bg(), node)
	asserts.NoErr(t, err)
	same(t, "placed", got, []PlacedEdge{
		{Subject: node, Predicate: hasname, Value: "A", IsNode: false, Domain: testScalar, Graph: ScopeHash(notes)},
		{Subject: node, Predicate: testParent, Value: other, IsNode: true, Domain: node2, Graph: graph},
		{Subject: node, Predicate: testTreeContent, Value: "17", IsNode: false, Domain: testBlob, Graph: graph},
	})
	same(t, "call", door.calls, []call{{verb: materializeEdges, args: map[string]any{node2: node, "full": true}}})

	keep, _ := chaosAnswering(t, map[string]any{edges: []any{
		map[string]any{predicate2: hasname, value2: "A", isNode: false, graph2: ""},
	}})
	if edges, _ := keep.PlacedEdges(bg(), node); len(edges) != 1 || edges[0].Graph != "" {
		t.Errorf("an empty graph stays empty: %+v", edges)
	}
	for _, reply := range []any{map[string]any{testNope: true}, nil} {
		d, _ := chaosAnswering(t, reply)
		edges, err := d.PlacedEdges(bg(), node)
		if err != nil || len(edges) != 0 {
			t.Errorf("a reply without edges = %+v, %v", edges, err)
		}
	}
}

func TestLiveEdgesDomains(t *testing.T) {
	t.Parallel()
	d, door := chaosAnswering(t, map[string]any{edges: []any{
		map[string]any{predicate2: "a", value2: "x", isNode: false},
		map[string]any{predicate2: "b", value2: "n", isNode: true},
		map[string]any{predicate2: "c", value2: "9", isNode: false, "domain": testBlob},
	}})
	got, _ := d.Edges(bg(), hex64("a"))
	same(t, edges, got, []NodeEdge{
		{Predicate: "a", Value: "x", IsNode: false, Domain: testScalar},
		{Predicate: "b", Value: "n", IsNode: true, Domain: node2},
		{Predicate: "c", Value: "9", IsNode: false, Domain: testBlob},
	})
	same(t, "edges args", door.calls[0].args, map[string]any{node2: hex64("a")})
}

func TestLiveReferrers(t *testing.T) {
	t.Parallel()
	node, other, gph := hex64("a"), hex64("b"), hex64("c")
	quad := map[string]any{"s": other, predicate2: testRelated, "o": node, oDomain: node2, "g": gph}
	want := []PlacedEdge{{Subject: other, Predicate: testRelated, Value: node, IsNode: true, Domain: node2, Graph: gph}}
	for _, reply := range []any{[]any{quad}, map[string]any{items: []any{quad}}} {
		d, _ := chaosAnswering(t, reply)
		got, _ := d.Referrers(bg(), node)
		same(t, "referrers", got, want)
	}
	live, door := chaosAnswering(t, []any{
		quad,
		map[string]any{"s": other, predicate2: "x", "o": node, oDomain: testScalar, "g": gph},
		map[string]any{"s": other, predicate2: "y", "o": other, oDomain: node2, "g": gph},
		map[string]any{"s": other, predicate2: testRelated, "o": node, oDomain: node2, "g": ""},
	})
	got, _ := live.Referrers(bg(), node)
	if len(got) != 2 || got[1].Graph != "" {
		t.Errorf("only node facts onto the node, an empty g stays empty: %+v", got)
	}
	same(t, "quads_to args", door.calls[0].args, map[string]any{"objects": []any{node}, "full": true})
	notList, _ := chaosAnswering(t, map[string]any{"rows": []any{}})
	if got, _ := notList.Referrers(bg(), node); len(got) != 0 {
		t.Errorf("a non-array reply = %+v", got)
	}
}

func TestLiveResolveScalars(t *testing.T) {
	t.Parallel()
	d, door := chaosAnswering(t, map[string]any{"a": 1, "b": true, "c": "s", "d": nil, "e": map[string]any{}})
	if got, _ := d.ResolveScalars(bg(), nil); len(got) != 0 || len(door.calls) != 0 {
		t.Error("no hashes asks nothing")
	}
	got, _ := d.ResolveScalars(bg(), []string{"h"})
	same(t, "scalars", got, map[string]string{"a": "1", "b": testTrue, "c": "s", "d": "", "e": ""})
	for _, reply := range []any{nil, testAbc} {
		d, _ := chaosAnswering(t, reply)
		if got, _ := d.ResolveScalars(bg(), []string{"h"}); len(got) != 0 {
			t.Errorf("a null or non-object reply = %+v", got)
		}
	}
}

func TestLiveNodeRefs(t *testing.T) {
	t.Parallel()
	live, _ := chaosAnswering(t, map[string]any{
		"t1": map[string]any{label2: "L", kind2: "K", ref: "r1"},
		"t2": map[string]any{label2: "L2", kind2: "K2"},
		"t3": map[string]any{label2: "L3", kind2: "K3", ref: 7},
		"t4": testNope,
	})
	got, _ := live.ResolveNodeRefs(bg(), []string{"t1"})
	same(t, "rows", got, map[string]NodeRefRow{
		"t1": {Ref: "r1", Label: "L", Kind: "K"},
		"t2": {Label: "L2", Kind: "K2"},
		"t3": {Label: "L3", Kind: "K3"},
	})
	echo, _ := chaosAnswering(t, map[string]any{
		refs2:   []any{map[string]any{label2: "L", kind2: "K"}, map[string]any{ref: 7, label2: "M", kind2: "K"}},
		missing: []any{},
	})
	e, err := echo.ResolveRefsEcho(bg(), []string{"x"})
	asserts.NoErr(t, err)
	same(t, "echo", e, RefsEcho{
		Refs:    []NodeRefRow{{Ref: "", Label: "L", Kind: "K"}, {Ref: "7", Label: "M", Kind: "K"}},
		Missing: []string{},
	})
	for _, bad := range []any{nil, map[string]any{}, map[string]any{refs2: "x", missing: []any{}}} {
		d, _ := chaosAnswering(t, bad)
		_, err := d.ResolveRefsEcho(bg(), []string{"x"})
		wantErr(t, err, CodeBadResult, "resolve_node_refs: missing_ok answered no {refs, missing}")
	}
}

func TestLiveHistory(t *testing.T) {
	t.Parallel()
	live, door := chaosAnswering(t, map[string]any{"transactions": []any{
		map[string]any{"tx": 5, "at": "2026-08-01T09:15:00Z", author: "a", note: "n"},
		map[string]any{"tx": "7", "at": nil, author: 3, note: nil},
		map[string]any{"tx": 8, author: "b", note: "m"},
		nil,
	}})
	got, err := live.History(bg(), []string{"s"}, []string{"f"}, "")
	asserts.NoErr(t, err)
	at := "2026-08-01T09:15:00Z"
	same(t, "history", got, []HistoryEntry{
		{Tx: 5, At: &at, Author: "a", Note: "n"},
		{Tx: 7, At: nil, Author: "3", Note: ""},
		{Tx: 8, At: nil, Author: "b", Note: "m"},
		{Tx: 0, At: nil, Author: "", Note: ""},
	})
	_, err = live.History(bg(), []string{"s"}, []string{"f"}, "g")
	asserts.NoErr(t, err)
	same(t, "null graph", door.calls[0].args, map[string]any{subjects2: []any{"s"}, "follow": []any{"f"}, graph2: nil})
	same(t, "named graph", door.calls[1].args, map[string]any{subjects2: []any{"s"}, "follow": []any{"f"}, graph2: "g"})
	for _, reply := range []any{nil, map[string]any{}, map[string]any{"transactions": "x"}} {
		d, _ := chaosAnswering(t, reply)
		if got, _ := d.History(bg(), []string{"s"}, []string{"f"}, ""); len(got) != 0 {
			t.Errorf("a null reply, a missing list or a non-list = %+v", got)
		}
	}
}

func TestLiveHeldBlobs(t *testing.T) {
	t.Parallel()
	d, door := chaosAnswering(t, map[string]any{held: []any{1, "2"}})
	got, _ := d.HeldBlobs(bg(), "")
	same(t, held, got, []string{"1", "2"})
	_, _ = d.HeldBlobs(bg(), "g")
	same(t, "null graph", door.calls[0].args, map[string]any{graph2: nil})
	same(t, "named graph", door.calls[1].args, map[string]any{graph2: "g"})
	for _, reply := range []any{nil, map[string]any{}, map[string]any{held: "x"}} {
		d, _ := chaosAnswering(t, reply)
		_, err := d.HeldBlobs(bg(), "")
		wantErr(t, err, CodeBadResult, "held_blobs: malformed report")
	}
}

func TestLiveRegisterGraph(t *testing.T) {
	t.Parallel()
	d, door := chaosAnswering(t, map[string]any{})
	err := d.RegisterGraph(bg(), notes)
	asserts.NoErr(t, err)
	same(t, "register_graph", door.calls, []call{{verb: "register_graph", args: map[string]any{
		graph2: notes, "name": notes, author: "calliope",
	}}})
}

func TestLiveDoorsHonourTheContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(bg())
	cancel()
	door := &fakeDoor{
		t:      t,
		answer: func(string, map[string]any) (mcpclient.Reply, error) { return mcpclient.Reply{}, ctx.Err() },
	}
	_, err := liveOn(t, door, nil, false).FindByName(ctx, "k", "l")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

const testHTTPChaosR8209 = "http://chaos-r:8209"

const testHTTPChaos8209 = "http://chaos:8209"

const testHTTPThemis8203 = "http://themis:8203"

const testHTTPThemis8200 = "http://themis:8200"

const testRelated = "related"

var errBoom = errors.New("boom")
