package main

import (
	"testing"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/verbs"
	"git.notusmi.com/rob/stellar-core-go/mcpserve/rest/resttest"
)

// TestOpenAPI holds the committed openapi.json to the document calliope serves
// at /openapi.json: the server main builds and the door's options. Regenerate it
// with OPENAPI_UPDATE=1.
func TestOpenAPI(t *testing.T) {
	be := fixtureBackend(func(string) string { return "" })
	server := verbs.NewServer(Version, verbs.Deps{
		Revisions: be.revisions, Chaos: be.chaos, Tags: be.tags, Containers: be.containers,
		Focus: &bus.FocusRegister{}, Telemetry: &bus.MemoryProducer{},
	})
	resttest.OpenAPI(t, "../../openapi.json", server, doorOptions())
}
