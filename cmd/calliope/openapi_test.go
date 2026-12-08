package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/verbs"
	"git.notusmi.com/rob/stellar-core-go/mcpserve/rest"
)

func servedOpenAPI(t *testing.T) any {
	t.Helper()
	be := fixtureBackend(func(string) string { return "" })
	server := verbs.NewServer(Version, verbs.Deps{
		Revisions: be.revisions, Chaos: be.chaos, Tags: be.tags, Containers: be.containers,
		Focus: &bus.FocusRegister{}, Telemetry: &bus.MemoryProducer{},
	})
	raw, err := rest.OpenAPI(context.Background(), server, doorOptions())
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	err = json.Unmarshal(raw, &doc)
	if err != nil {
		t.Fatal(err)
	}

	return doc
}

func committedDocument(t *testing.T) any {
	t.Helper()
	raw, err := os.ReadFile(committedOpenAPI)
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	err = json.Unmarshal(raw, &doc)
	if err != nil {
		t.Fatal(err)
	}

	return doc
}

// TestOpenAPI holds the committed openapi.json to the document calliope serves
// at /openapi.json (the server main builds, the door's options): the same
// semantics, set apart only by the named allow-list, every entry of which must
// still rewrite something.
func TestOpenAPI(t *testing.T) {
	fired := map[string]int{}
	if issues := openapiDiff(committedDocument(t), servedOpenAPI(t), fired); len(issues) > 0 {
		t.Fatalf("the served document differs from the committed one:\n  %s", strings.Join(issues, "\n  "))
	}
	for _, a := range openapiAllowances {
		if fired[a.name] == 0 {
			t.Errorf("allowance %s forgave nothing: remove it (%s)", a.name, a.reason)
		}
	}
}

func TestOpenAPIDiffReportsASemanticDifference(t *testing.T) {
	committed, served := committedDocument(t), servedOpenAPI(t)
	tools := asserts.As[map[string]any](t, asserts.As[map[string]any](t, served)["x-mcp-tools"])
	asserts.As[map[string]any](t, tools["unpin"])["description"] = "changed"
	issues := openapiDiff(committed, served, nil)
	if len(issues) != 1 || !strings.Contains(issues[0], "x-mcp-tools.unpin.description") {
		t.Errorf("a changed description must be the one difference, got %v", issues)
	}
	if issues := openapiDiff("not a document", map[string]any{}, nil); len(issues) != 1 {
		t.Errorf("a document that is not an object must be refused, got %v", issues)
	}
}

func TestAllowancesLeaveWhatDiffers(t *testing.T) {
	t.Parallel()
	doc := map[string]any{
		"x-mcp-tools": map[string]any{"t": map[string]any{
			"execution": map[string]any{"taskSupport": "optional"},
			"outputSchema": map[string]any{
				"$schema":              "https://example.test/other",
				"type":                 "string",
				"enum":                 []any{"a", 1.0},
				"additionalProperties": false,
				"properties":           map[string]any{"n": map[string]any{"type": "integer", "minimum": 0.0, "maximum": 5.0}},
			},
		}},
	}
	before, _ := json.Marshal(doc)
	for _, a := range openapiAllowances {
		if n := a.apply(doc); n != 0 {
			t.Errorf("allowance %s rewrote %d places it must leave alone", a.name, n)
		}
	}
	if after, _ := json.Marshal(doc); string(after) != string(before) {
		t.Errorf("the allow-list changed a document it must leave alone:\n%s\n%s", before, after)
	}
}
