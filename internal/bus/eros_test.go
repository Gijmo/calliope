package bus

import (
	"context"
	"reflect"
	"testing"

	"git.notusmi.com/rob/calliope/internal/search"
	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

// fakeCaller answers every call with reply, or err.
type fakeCaller struct {
	reply mcpclient.Reply
	err   error
	verb  string
	args  map[string]any
}

func (c *fakeCaller) CallReply(_ context.Context, verb string, args map[string]any) (mcpclient.Reply, error) {
	c.verb, c.args = verb, args
	return c.reply, c.err
}

func structuredReply(t *testing.T, body any) mcpclient.Reply {
	t.Helper()
	return mcpclient.Reply{Structured: mustJSON(t, body)}
}

func TestErosHitsMapToTheRuledEnvelopeWithTheSourceFilterOnTheWire(t *testing.T) {
	caller := &fakeCaller{reply: structuredReply(t, map[string]any{"results": []map[string]any{
		{"doc_id": 1, "source_id": 42, "title": "The Note", "snippet": "matched text", "score": 0.031, "source_table": "calliope_documents"},
		{"doc_id": 2, "source_id": 43, "title": nil, "snippet": "bare", "score": 0.02},
	}})}
	res, err := NewErosSearchProvider(caller).Search(bg, "heron", "ignored", 7)
	if err != nil {
		t.Fatal(err)
	}
	want := search.SearchResponse{
		Hits: []search.SearchHit{
			{ID: "42", Snippet: "The Note — matched text", Score: 0.031, Arms: []search.SearchArm{search.ArmEros}},
			{ID: "43", Snippet: "bare", Score: 0.02, Arms: []search.SearchArm{search.ArmEros}},
		},
		ArmsQueried: []search.SearchArm{search.ArmEros},
		ArmsDark:    []search.SearchArm{},
	}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("response = %+v, want %+v", res, want)
	}
	wantArgs := map[string]any{"query": "heron", "k": 7, "source": "calliope_documents", "since": "1900"}
	if caller.verb != "search" || !reflect.DeepEqual(caller.args, wantArgs) {
		t.Errorf("call = %s %v, want search %v", caller.verb, caller.args, wantArgs)
	}
}

func TestErosAsksForTheDefaultKWhenGivenNone(t *testing.T) {
	caller := &fakeCaller{reply: structuredReply(t, map[string]any{"results": []any{}})}
	res, _ := NewErosSearchProvider(caller).Search(bg, "x", "", 0)
	if caller.args["k"] != DefaultK || len(res.Hits) != 0 || len(res.ArmsDark) != 0 {
		t.Errorf("k = %v, response = %+v", caller.args["k"], res)
	}
}

func TestErosReadsTheTextWhenNoStructuredBodyRode(t *testing.T) {
	for name, reply := range map[string]mcpclient.Reply{
		"texts":     {Texts: []string{`{"results":[{"source_id":9,"title":"T","snippet":"s","score":0.5}]}`}},
		"null body": {Structured: []byte("null"), Texts: []string{`{"results":[{"source_id":9,"title":"T","snippet":"s","score":0.5}]}`}},
	} {
		res, _ := NewErosSearchProvider(&fakeCaller{reply: reply}).Search(bg, "x", "", 0)
		want := []search.SearchHit{{ID: "9", Snippet: "T — s", Score: 0.5, Arms: []search.SearchArm{search.ArmEros}}}
		if !reflect.DeepEqual(res.Hits, want) || len(res.ArmsDark) != 0 {
			t.Errorf("%s: response = %+v", name, res)
		}
	}
}

func TestErosReportsADarkArmNotZeroHits(t *testing.T) {
	cases := map[string]*fakeCaller{
		"not json":        {reply: mcpclient.Reply{Texts: []string{"<html>not json</html>"}}},
		"no content":      {reply: mcpclient.Reply{}},
		"null text":       {reply: mcpclient.Reply{Texts: []string{"null"}}},
		"array body":      {reply: mcpclient.Reply{Structured: []byte("[]")}},
		"call refused":    {err: errBoom},
		"unreachable too": {err: context.DeadlineExceeded},
	}
	for name, caller := range cases {
		res, err := NewErosSearchProvider(caller).Search(bg, "x", "", 0)
		if err != nil {
			t.Fatalf("%s: error = %v", name, err)
		}
		want := search.SearchResponse{Hits: []search.SearchHit{}, ArmsQueried: []search.SearchArm{}, ArmsDark: []search.SearchArm{search.ArmEros}}
		if !reflect.DeepEqual(res, want) {
			t.Errorf("%s: response = %+v, want %+v", name, res, want)
		}
	}
}

func TestErosChunkIdentitiesArriveAsNumbersOrStrings(t *testing.T) {
	caller := &fakeCaller{reply: structuredReply(t, map[string]any{"results": []map[string]any{
		{"source_id": "abc"},
		{"source_id": "", "doc_id": 9},
		{"source_id": true, "doc_id": "d"},
		{"source_id": map[string]any{}, "doc_id": true},
		{},
		{"source_id": nil, "doc_id": nil, "title": 5, "snippet": 6, "score": "high"},
	}})}
	res, _ := NewErosSearchProvider(caller).Search(bg, "x", "", 0)
	ids := []string{}
	for _, h := range res.Hits {
		ids = append(ids, h.ID)
	}
	if want := []string{"abc", "9", "d", "", "", ""}; !reflect.DeepEqual(ids, want) {
		t.Errorf("ids = %v, want %v", ids, want)
	}
	last := res.Hits[5]
	if last.Snippet != "" || last.Score != 0 {
		t.Errorf("last = %+v, want an empty snippet and a zero score", last)
	}
}

func TestErosConfiguration(t *testing.T) {
	if got := ErosURL(env(map[string]string{})); got != "" {
		t.Errorf("ErosURL(unset) = %q", got)
	}
	if got := ErosURL(env(map[string]string{"CALLIOPE_EROS_URL": "http://eros:8080/"})); got != "http://eros:8080" {
		t.Errorf("ErosURL = %q", got)
	}
	if MakeErosProvider(env(map[string]string{"CALLIOPE_EROS_URL": ""})) != nil {
		t.Error("an unset URL made an arm")
	}
	if p := MakeErosProvider(env(map[string]string{"CALLIOPE_EROS_URL": "http://eros:8080"})); p == nil || p.caller == nil {
		t.Errorf("a set URL made no arm: %v", p)
	}
}
