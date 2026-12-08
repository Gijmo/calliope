package tree

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// The codes a PlacementError carries.
const (
	CodeNotFound             = "not_found"
	CodeBadArgs              = "bad_args"
	CodeHasPlacements        = "has_placements"
	CodeCrossTenantPlacement = "cross_tenant_placement"
)

// PlacementError is a transclusion refusal with its wire code.
type PlacementError struct {
	Code string
	Msg  string
}

func (e *PlacementError) Error() string { return e.Msg }

func placementErr(code, format string, args ...any) *PlacementError {
	return &PlacementError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// SlotFactError is a caller error in the facts of an op: surfaced as bad_args,
// nothing written.
type SlotFactError struct{ Msg string }

func (e *SlotFactError) Error() string { return e.Msg }

// Code is the wire code, always bad_args.
func (e *SlotFactError) Code() string { return CodeBadArgs }

// MoveBlocksError is a caller error in a move: surfaced as bad_args or
// not_found, nothing written.
type MoveBlocksError struct {
	Code string
	Msg  string
}

func (e *MoveBlocksError) Error() string { return e.Msg }

func moveErr(code, format string, args ...any) *MoveBlocksError {
	return &MoveBlocksError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// The codes a PatchError carries.
const (
	PatchEmptyContainerCode = "empty_container"
	PatchBadArgsCode        = "bad_args"
	PatchDanglingSlotCode   = "dangling_slot"
	PatchCountMismatchCode  = "count_mismatch"
)

// PatchCount is one replacement's tally.
type PatchCount struct {
	Expected int `json:"expected"`
	Found    int `json:"found"`
}

// PatchError is a refused patch: a structured refusal, not a failure of the
// wire. Counts is present on a count_mismatch and carries every replacement's
// tally.
type PatchError struct {
	Code   string       `json:"code"`
	Detail string       `json:"detail"`
	Counts []PatchCount `json:"counts,omitempty"`
}

func (e *PatchError) Error() string { return e.Code + ": " + e.Detail }

// jsString spells s as JSON.stringify does for the strings the wire carries:
// quoted, with markup characters left alone.
func jsString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)

	return strings.TrimSuffix(b.String(), "\n")
}
