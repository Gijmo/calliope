package chaosdial

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestJSONTextMatchesTheStandardEncoderWithoutMarkupEscaping(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"", "plain", `quote " and back \ slash`, "tab\tnl\ncr\rbs\bff\f", "bell\x07 del\x7f unit\x1f",
		"markup <b>&amp;</b>", "sep   and  ", "ünïcode ✓ \U0001F600", "bad \xff byte", "kept � char",
	} {
		var want bytes.Buffer
		enc := json.NewEncoder(&want)
		enc.SetEscapeHTML(false)
		err := enc.Encode(text)
		if err != nil {
			t.Fatalf("encode %q: %v", text, err)
		}
		if got := JSONText(text); got+"\n" != want.String() {
			t.Errorf("JSONText(%q) = %s, want %s", text, got, want.String())
		}
	}
}
