// Package verbs is calliope's MCP surface: every verb the star serves on its
// REST door, each registered only when the facets it reads are wired.
package verbs

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/search"
	"git.notusmi.com/rob/calliope/internal/tree"
	"git.notusmi.com/rob/stellar-core-go/mcpserve"
)

// Star is the star's name: its X-Star and its name on a staircase.
const Star = "calliope"

//go:embed inputschema/*.schema.json
var inputSchemas embed.FS

//go:embed outputschema/*.schema.json
var outputSchemas embed.FS

// Deps are the facets the verbs read. A nil facet leaves the verbs that need it
// unregistered.
type Deps struct {
	Revisions     notes.RevisionStore
	Chaos         *chaosdial.Facet
	Tags          notes.TagStore
	Focus         *bus.FocusRegister
	Search        search.SearchProvider
	Containers    *tree.Facet
	Consciousness bus.NotePublisher
	Telemetry     bus.Producer
	// Getenv reads the environment; os.Getenv when nil.
	Getenv func(string) string
}

func (d Deps) env(name string) string {
	if d.Getenv != nil {
		return d.Getenv(name)
	}

	return os.Getenv(name)
}

// handler runs one verb over its checked arguments.
type handler func(ctx context.Context, args json.RawMessage) *mcp.CallToolResult

type registry struct {
	server *mcp.Server
	deps   Deps
}

// NewServer builds the MCP server with every verb its facets allow.
func NewServer(version string, deps Deps) *mcp.Server {
	reader := &registry{server: mcpserve.New(Star, version), deps: deps}
	reader.search()
	if deps.Revisions != nil {
		reader.revisions()
	}
	reader.addFocusVerbs()
	reader.addNoteVerbs()
	reader.addContainerVerbs()
	reader.tagSeed()
	if deps.Telemetry != nil {
		reader.writingDeltas()
	}

	return reader.server
}

func (r *registry) addFocusVerbs() {
	if r.deps.Focus != nil && r.deps.Containers != nil {
		r.look()
	}
	if r.deps.Focus != nil {
		r.unpin()
	}
}

func (r *registry) addNoteVerbs() {
	chaos, containers := r.deps.Chaos != nil, r.deps.Containers != nil
	if chaos && containers {
		r.dissolve()
		r.exportNote()
		r.materialize()
	}
	if chaos {
		r.createNote()
		r.copyReference()
		r.deleteVerbs()
	}
	if chaos && r.deps.Tags != nil {
		r.tagVerbs()
		r.setProperties()
	}
}

func (r *registry) addContainerVerbs() {
	if r.deps.Containers == nil {
		return
	}
	r.writeContainer()
	r.moveBlocks()
	r.readContainer()
	r.readContainers()
	r.containerHistory()
	if r.deps.Containers.GC != nil {
		r.blobCensus()
	}
}

// add registers one verb: its advertised identity, its schemas and a handler
// that holds every call to the schema before it runs.
func (r *registry) add(name string, handle handler) {
	def, ok := defs()[name]
	if !ok {
		panic(fmt.Sprintf("verbs: %s has no definition", name))
	}
	input := mustRead(inputSchemas, "inputschema/"+name+".schema.json")
	out := mustRead(outputSchemas, "outputschema/"+name+".schema.json")
	parsed := mustParse(name, input)
	notDestructive := def.destructive
	tool := &mcp.Tool{
		Name:         name,
		Title:        def.title,
		Description:  def.description,
		InputSchema:  json.RawMessage(input),
		OutputSchema: json.RawMessage(out),
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    def.readOnly,
			DestructiveHint: &notDestructive,
			IdempotentHint:  def.idempotent,
		},
	}
	r.server.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		raw := req.Params.Arguments
		if refused := checkCall(parsed, raw); refused != nil {
			return refused, nil
		}

		return handle(ctx, raw), nil
	})
}

// mustParse is the checked form of a verb's input schema; a schema that will
// not read stops the star at boot.
func mustParse(name string, raw []byte) *schema {
	s, err := parseSchema(raw)
	if err != nil {
		panic(fmt.Sprintf("verbs: %s input schema: %v", name, err))
	}

	return s
}

func mustRead(fs embed.FS, name string) []byte {
	b, err := fs.ReadFile(name)
	if err != nil {
		panic(fmt.Sprintf("verbs: %v", err))
	}

	return b
}

// checkCall holds a call to its schema: the door's required and closure rules,
// then the shape rules. A body that is not a JSON object passes: the handler
// refuses it.
func checkCall(text *schema, raw json.RawMessage) *mcp.CallToolResult {
	var call map[string]any
	err := json.Unmarshal(raw, &call)
	if err != nil || call == nil {
		return nil
	}
	if detail := doorCheck(text, call); detail != "" {
		return refuse(mcpserve.CodeBadArgs, detail)
	}
	if detail := shapeIssue("", text, call, true); detail != "" {
		return refuse(mcpserve.CodeBadArgs, detail)
	}

	return nil
}
