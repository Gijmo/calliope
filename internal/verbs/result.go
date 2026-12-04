package verbs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"unicode/utf16"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/tree"
)

// answer is a verb's success: its one-line text and its structured form.
func answer(text string, structured any) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: text}},
		StructuredContent: structured,
	}
}

// refusalResult is a refusal on the wire: the text "code: detail" and the
// structured {code, detail}.
func refusalResult(r chaosdial.RefusalLike) *mcp.CallToolResult {
	body := r.Body()
	slog.Info("verb refused", "code", body.Code, "detail", body.Detail)
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: body.Code + ": " + body.Detail}},
		StructuredContent: body,
		IsError:           true,
	}
}

func refuse(code, detail string) *mcp.CallToolResult {
	return refusalResult(chaosdial.RefusalLike{Code: code, Detail: detail})
}

// failure turns an error a verb did not expect into the refusal that names it.
func failure(err error) *mcp.CallToolResult {
	var ce *chaosdial.Error
	if errors.As(err, &ce) {
		return refusalResult(chaosdial.RefusalLike{Code: ce.Code, Detail: ce.Msg, Violations: ce.Violations})
	}
	slog.Warn("verb failed", "err", err.Error())
	return refuse("internal", err.Error())
}

// writeFailure is failure for the container write verbs, which name their
// structured misses.
func writeFailure(err error) *mcp.CallToolResult {
	var slotFact *tree.SlotFactError
	var placement *tree.PlacementError
	var move *tree.MoveBlocksError
	var patch *tree.PatchError
	switch {
	case errors.As(err, &slotFact):
		return refuse(tree.CodeBadArgs, slotFact.Msg)
	case errors.As(err, &placement):
		return refuse(placement.Code, placement.Msg)
	case errors.As(err, &move):
		return refuse(move.Code, move.Msg)
	case errors.As(err, &patch):
		return refuse(patch.Code, patch.Detail)
	}
	return failure(err)
}

// noteFailure is failure for the note verbs, whose packages name their misses.
func noteFailure(err error) *mcp.CallToolResult {
	var create *notes.CreateNoteError
	var props *notes.SetPropertiesError
	var del *notes.DeleteNotesError
	switch {
	case errors.As(err, &create):
		return refusalResult(chaosdial.RefusalLike{Code: create.Code, Detail: create.Detail, Violations: create.Violations})
	case errors.As(err, &props):
		return refusalResult(chaosdial.RefusalLike{Code: props.Code, Detail: props.Detail, Violations: props.Violations})
	case errors.As(err, &del):
		like := chaosdial.RefusalLike{Code: del.Code, Detail: del.Detail, Violations: del.Violations}
		for _, r := range del.Refused {
			like.Refused = append(like.Refused, chaosdial.RefusedItem{Code: r.Code, Detail: r.Detail})
		}
		for _, n := range del.Notes {
			like.Notes = append(like.Notes, chaosdial.LandedNote{NodeID: n.NodeID})
		}
		return refusalResult(like)
	}
	return writeFailure(err)
}

// jsLen is the length JavaScript reports for s: UTF-16 code units.
func jsLen(s string) int { return len(utf16.Encode([]rune(s))) }

// withExtras is v's JSON object with extra keys laid over it. v is one of this
// package's result types, which always marshal to an object: any other v is a
// verb defect and panics.
func withExtras(v any, extra map[string]any) map[string]any {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("verbs: marshalling result: %v", err))
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	out := map[string]any{}
	if err := dec.Decode(&out); err != nil {
		panic(fmt.Sprintf("verbs: reading result: %v", err))
	}
	for k, e := range extra {
		out[k] = e
	}
	return out
}
