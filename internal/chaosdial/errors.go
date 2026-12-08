// Package chaosdial is calliope's dial onto the chaos graph: the Dial
// interface the verbs write and read through, Live over chaos's and themis's
// REST doors, and Fixture, the deterministic in-memory stand-in whose id
// minting the contract tape is recorded against.
package chaosdial

import "errors"

// The codes of an Error.
const (
	// CodeWireError is a failure of the wire: a refusal that is not a conflict,
	// a transport fault, a write whose outcome is in doubt.
	CodeWireError = "wire_error"
	// CodeAdmitRefused is the gate refusing a batch.
	CodeAdmitRefused = "admit_refused"
	// CodeBadResult is an answer that does not have the shape the verb promises.
	CodeBadResult = "bad_result"
	// CodeConflict is a failed slot expectation: nothing was written.
	CodeConflict = "conflict"
)

// Error is a structured chaos or themis failure: the wire's error, never
// swallowed.
type Error struct {
	Code       string
	Msg        string
	Violations []any
}

func (e *Error) Error() string { return e.Msg }

func newError(code, msg string) *Error {
	return &Error{Code: code, Msg: msg, Violations: []any{}}
}

// CodeOf is the Code of the first Error in err's chain, or "" when there is
// none.
func CodeOf(err error) string {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Code
	}

	return ""
}

// IsConflict reports whether err is a failed slot expectation.
func IsConflict(err error) bool { return CodeOf(err) == CodeConflict }
