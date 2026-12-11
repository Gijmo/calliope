package chaosdial

import (
	"errors"
	"testing"

	"git.notusmi.com/rob/stellar-core-go/result"
)

func TestRefusalBodyIsExactlyCodeAndDetail(t *testing.T) {
	t.Parallel()
	got := RefusalLike{Code: testBadArgs, Detail: "x"}.Body()
	if got != (RefusalBody{Code: testBadArgs, Detail: "x"}) {
		t.Errorf("body = %+v", got)
	}
}

func TestRefusalBodyLeavesEmptyExtrasOut(t *testing.T) {
	t.Parallel()
	got := RefusalLike{
		Code: testAdmitRefused, Detail: "d",
		Violations: []any{}, Refused: []RefusedItem{}, Notes: []LandedNote{},
	}.Body()
	if got != (RefusalBody{Code: testAdmitRefused, Detail: "d"}) {
		t.Errorf("body = %+v", got)
	}
}

func TestRefusalBodyFoldsTheExtras(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   RefusalLike
		want string
	}{
		{"the ids a batch refused, each with its own code", RefusalLike{
			Code: "batch_refused", Detail: "2 of 3 id(s) refused",
			Refused: []RefusedItem{{"protected", "a is archived"}, {"not_a_note", "b is no note"}},
		}, "2 of 3 id(s) refused (protected: a is archived; not_a_note: b is no note)"},
		{"the notes that landed before the refusal", RefusalLike{
			Code: testAdmitRefused, Detail: "d", Notes: []LandedNote{{"n1"}, {"n2"}},
		}, "d (landed first: n1, n2)"},
		{"the gate's violations as JSON", RefusalLike{
			Code: testAdmitRefused, Detail: "d", Violations: []any{map[string]any{"rule": "r"}},
		}, `d (violations: [{"rule":"r"}])`},
		{"all three in a fixed order", RefusalLike{
			Code: testAdmitRefused, Detail: "d", Refused: []RefusedItem{{"c", "e"}},
			Notes: []LandedNote{{"n"}}, Violations: []any{1},
		}, "d (c: e) (landed first: n) (violations: [1])"},
		{"markup in a violation is not escaped", RefusalLike{
			Code: testAdmitRefused, Detail: "d", Violations: []any{"a<b&c"},
		}, `d (violations: ["a<b&c"])`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := c.in.Body().Detail; got != c.want {
				t.Errorf("detail = %q, want %q", got, c.want)
			}
		})
	}
}

func TestRefusalErrIsAResultRefusal(t *testing.T) {
	t.Parallel()
	err := RefusalLike{Code: testAdmitRefused, Detail: "d", Violations: []any{1}}.Err()
	var ref result.RefusalError
	if !errors.As(err, &ref) || ref.Code != testAdmitRefused || ref.Detail != "d (violations: [1])" {
		t.Errorf("err = %#v", err)
	}
	if err.Error() != "admit_refused: d (violations: [1])" {
		t.Errorf("text = %q", err.Error())
	}
	two := Refuse("not_found", "gone")
	var gone result.RefusalError
	if !errors.As(two, &gone) || gone.Code != "not_found" || gone.Detail != "gone" || two.Error() != "not_found: gone" {
		t.Errorf("Refuse = %#v", two)
	}
}

const testAdmitRefused = "admit_refused"
