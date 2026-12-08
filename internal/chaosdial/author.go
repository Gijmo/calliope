package chaosdial

import (
	"context"
	"fmt"
)

// Author is a verified assertion's human, as the write path sees it.
type Author struct {
	// AuthoredBy is human/<handle>, the full form, as recorded.
	AuthoredBy string
	// Subject is the verified human's SPIFFE id, spiffe://<td>/human/<handle>:
	// what a chaos capture made for this request records as on_behalf_of.
	Subject string
	// Via is star/charon.
	Via string
	JTI string
	// Verb is the REST path's verb, e.g. write_container.
	Verb string
}

type ctxKey int

const (
	authorKey ctxKey = iota
	callerKey
)

// WithAuthor carries a verified author on ctx. Only the act gate calls it.
func WithAuthor(ctx context.Context, a Author) context.Context {
	return context.WithValue(ctx, authorKey, a)
}

// AuthorFrom is the verified author of the current request, or false
// (unattributed).
func AuthorFrom(ctx context.Context) (Author, bool) {
	a, ok := ctx.Value(authorKey).(Author)

	return a, ok
}

// WithCallerSubject carries a verified non-human caller (a session, a star) on
// ctx: no authorship row, but chaos still records who the write was for. Only
// the act gate calls it.
func WithCallerSubject(ctx context.Context, subject string) context.Context {
	return context.WithValue(ctx, callerKey, subject)
}

// OnBehalfOf is who a chaos write made now is for: the verified human author's
// SPIFFE id, else the verified caller's, else "" (unattributed: nothing rides).
func OnBehalfOf(ctx context.Context) string {
	if a, ok := AuthorFrom(ctx); ok {
		return a.Subject
	}
	subject, _ := ctx.Value(callerKey).(string)

	return subject
}

// Authorship is who a graph transaction was written for: calliope's own record
// beside the graph's.
type Authorship struct {
	Tx         int64  `json:"tx"`
	Scope      string `json:"scope"`
	AuthoredBy string `json:"authored_by"`
	Via        string `json:"via"`
	Verb       string `json:"verb"`
	JTI        string `json:"jti"`
}

// AuthorshipSink is where authorship rows go.
type AuthorshipSink interface {
	RecordAuthorship(ctx context.Context, row Authorship) error
}

// Attributed records the verified author of every admitted batch.
type Attributed struct {
	Dial

	sink AuthorshipSink
}

// Attributing wraps dial so that an admitted batch written under a verified
// author on ctx leaves one authorship row in sink. A sink failure after the
// batch landed is an Error of code wire_error naming the transaction.
func Attributing(dial Dial, sink AuthorshipSink) *Attributed {
	return &Attributed{Dial: dial, sink: sink}
}

// Admit admits through the wrapped dial and records the verified author of an
// admitted batch.
func (a *Attributed) Admit(ctx context.Context, ops []Op, scope string, expect []Expect) (AdmitResult, error) {
	res, err := a.Dial.Admit(ctx, ops, scope, expect)
	if err != nil {
		return res, fmt.Errorf("%w", err)
	}
	author, ok := AuthorFrom(ctx)
	if !ok || !res.Admitted || res.Tx == nil {
		return res, nil
	}
	row := Authorship{
		Tx: *res.Tx, Scope: scope, AuthoredBy: author.AuthoredBy,
		Via: author.Via, Verb: author.Verb, JTI: author.JTI,
	}
	err = a.sink.RecordAuthorship(ctx, row)
	if err != nil {
		return res, newError(CodeWireError, fmt.Sprintf(
			"admit: tx %d landed but its authorship could not be recorded: %v", *res.Tx, err))
	}

	return res, nil
}
