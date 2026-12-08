package bus

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"git.notusmi.com/rob/calliope/internal/search"
	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

const (
	// ErosNotesSource is the dissolved-notes source eros reports.
	ErosNotesSource = "calliope_documents"
	// sinceAll disables eros's 2018 hybrid date-skew default: notes are not
	// skewed.
	sinceAll = "1900"
	// erosTimeout bounds one search round trip.
	erosTimeout = 5 * time.Second
	// DefaultK is the hit count a search asks for when the caller names none.
	DefaultK = 20
)

// Caller is one star's door: a verb called by name. *mcpclient.Client is one.
type Caller interface {
	CallReply(ctx context.Context, verb string, args map[string]any) (mcpclient.Reply, error)
}

// ErosURL is the arm's configuration: the URL with its trailing slashes
// dropped, or "" when unset (the arm does not exist: dark).
func ErosURL(getenv func(string) string) string {
	return strings.TrimRight(getenv(calliopeErosURL), "/")
}

// ErosSearchProvider searches through Eros: calliope ports no rank fusion, the
// one arm is eros's own.
type ErosSearchProvider struct{ caller Caller }

// NewErosSearchProvider is a provider on caller.
func NewErosSearchProvider(caller Caller) *ErosSearchProvider {
	return &ErosSearchProvider{caller: caller}
}

// MakeErosProvider builds the arm from the environment, or nil (honest
// darkness).
func MakeErosProvider(getenv func(string) string) *ErosSearchProvider {
	url := ErosURL(getenv)
	if url == "" {
		return nil
	}

	return NewErosSearchProvider(mcpclient.Dial(url, "eros", nil,
		mcpclient.WithTransport(mcpclient.TransportREST), mcpclient.WithTimeout(erosTimeout)))
}

type erosHit struct {
	SourceID json.RawMessage `json:"source_id"`
	DocID    json.RawMessage `json:"doc_id"`
	Title    json.RawMessage `json:"title"`
	Snippet  json.RawMessage `json:"snippet"`
	Score    json.RawMessage `json:"score"`
}

// idOf is a chunk identity: strings and numbers arrive; anything else is no id.
func idOf(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" {
		return s
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&n) == nil && n != "" {
		return n.String()
	}

	return ""
}

func textOf(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)

	return s
}

func scoreOf(raw json.RawMessage) float64 {
	var f float64
	_ = json.Unmarshal(raw, &f)

	return f
}

// Search implements search.SearchProvider. scope is unused: the eros source is fixed.
// Any failure answers the arm dark.
func (p *ErosSearchProvider) Search(ctx context.Context, query, _ string, key int) (search.SearchResponse, error) {
	dark := search.SearchResponse{
		Hits:        []search.SearchHit{},
		ArmsQueried: []search.SearchArm{},
		ArmsDark:    []search.SearchArm{search.ArmEros},
	}
	if key <= 0 {
		key = DefaultK
	}
	hits, err := p.call(ctx, query, key)
	if err != nil {
		slog.WarnContext(ctx, "calliope-search: eros arm dark", "err", err)

		return dark, nil
	}
	out := make([]search.SearchHit, 0, len(hits))
	for _, hit := range hits {
		title, snippet := textOf(hit.Title), textOf(hit.Snippet)
		ident := idOf(hit.SourceID)
		if ident == "" {
			ident = idOf(hit.DocID)
		}
		if title != "" {
			snippet = title + " — " + snippet
		}
		out = append(
			out,
			search.SearchHit{ID: ident, Snippet: snippet, Score: scoreOf(hit.Score), Arms: []search.SearchArm{search.ArmEros}},
		)
	}

	return search.SearchResponse{
		Hits:        out,
		ArmsQueried: []search.SearchArm{search.ArmEros},
		ArmsDark:    []search.SearchArm{},
	}, nil
}

// call is one REST round trip per query, bounded by the eros timeout.
func (p *ErosSearchProvider) call(ctx context.Context, query string, k int) ([]erosHit, error) {
	ctx, cancel := context.WithTimeout(ctx, erosTimeout)
	defer cancel()
	reply, err := p.caller.CallReply(ctx, "search", map[string]any{
		"query": query, "k": k, "source": ErosNotesSource, "since": sinceAll,
	})
	if err != nil {
		return nil, fmt.Errorf("bus.Caller.CallReply: %w", err)
	}
	body := bytes.TrimSpace(reply.Structured)
	if len(body) == 0 || string(body) == "null" {
		if len(reply.Texts) == 0 {
			return nil, errErosAnsweredNoContent
		}
		body = []byte(reply.Texts[0])
	}
	if string(bytes.TrimSpace(body)) == "null" {
		return nil, errErosAnsweredANonObject
	}
	var parsed struct {
		Results []erosHit `json:"results"`
	}
	err = json.Unmarshal(body, &parsed)
	if err != nil {
		return nil, fmt.Errorf("json.Unmarshal: %w", err)
	}

	return parsed.Results, nil
}
