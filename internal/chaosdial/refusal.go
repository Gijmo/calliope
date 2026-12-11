package chaosdial

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"git.notusmi.com/rob/stellar-core-go/result"
)

// RefusedItem is what a batch refused: one id's own code and sentence.
type RefusedItem struct {
	Code   string
	Detail string
}

// LandedNote names a note that landed before an admit refusal.
type LandedNote struct {
	NodeID string
}

// RefusalLike is a refusal as the verbs build it; the extras are folded into
// the detail.
type RefusalLike struct {
	Code   string
	Detail string
	// Violations are the gate's violations on an admit refusal.
	Violations []any
	// Refused is what a batch refused, each id with its own code and sentence.
	Refused []RefusedItem
	// Notes are the notes that landed before an admit refusal.
	Notes []LandedNote
}

// RefusalBody is the wire body of a refusal: {code, detail}, nothing else.
type RefusalBody struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// Body folds a refusal's extras into its detail, in a fixed order: the refused
// ids, the notes that landed first, the violations as JSON.
func (r RefusalLike) Body() RefusalBody {
	detail := r.Detail
	if len(r.Refused) > 0 {
		parts := make([]string, len(r.Refused))
		for i, x := range r.Refused {
			parts[i] = x.Code + ": " + x.Detail
		}
		detail += " (" + strings.Join(parts, "; ") + ")"
	}
	if len(r.Notes) > 0 {
		ids := make([]string, len(r.Notes))
		for i, n := range r.Notes {
			ids[i] = n.NodeID
		}
		detail += " (landed first: " + strings.Join(ids, ", ") + ")"
	}
	if len(r.Violations) > 0 {
		detail += " (violations: " + compactJSON(r.Violations) + ")"
	}

	return RefusalBody{Code: r.Code, Detail: detail}
}

// Err is the refusal as the error a verb returns: a result.RefusalError carrying the
// folded body.
func (r RefusalLike) Err() error {
	b := r.Body()

	return result.RefusalError{Code: b.Code, Detail: b.Detail}
}

// Refuse refuses a call: Refuse("bad_args", "send exactly one of ops or
// replacements").
func Refuse(code, detail string) error {
	return RefusalLike{Code: code, Detail: detail}.Err()
}

func compactJSON(val any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(val)
	if err != nil {
		return fmt.Sprint(val)
	}

	return strings.TrimRight(buf.String(), "\n")
}
