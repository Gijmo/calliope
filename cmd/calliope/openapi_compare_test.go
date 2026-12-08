package main

import (
	"fmt"
	"slices"
)

const (
	committedOpenAPI = "../../openapi.json"
	safeInteger      = 9007199254740991
)

// allowance is one named representational difference the openapi comparison
// forgives: the committed document and the Go door's say the same thing two
// ways. apply rewrites a decoded document to the form both sides share and
// answers how many places it rewrote.
type allowance struct {
	name, reason string
	apply        func(doc map[string]any) int
}

// openapiAllowances is the whole allow-list. Anything the comparison reports
// after these have run is a semantic difference.
func openapiAllowances() []allowance {
	return []allowance{
		allowOutputSchemaDialect(),
		allowOpenAdditionalProperties(),
		allowEmptyProperties(),
		allowSafeIntegerBounds(),
		allowImpliedType(),
		allowTaskSupport(),
		allowDoorAdvertisesQueryRepo(),
	}
}

func allowOutputSchemaDialect() allowance {
	return allowance{
		name: "output-schema-dialect",
		reason: "the committed document carries each output schema as the TypeScript SDK's zod converter wrote it " +
			"(draft-07); the Go door serves the authored schema verbatim (2020-12). Only the $schema declaration differs.",
		apply: eachOutputSchema(func(s map[string]any) int {
			if v, ok := s["$schema"].(string); ok &&
				(v == "http://json-schema.org/draft-07/schema#" || v == "https://json-schema.org/draft/2020-12/schema") {
				delete(s, "$schema")

				return 1
			}

			return 0
		}),
	}
}

func allowOpenAdditionalProperties() allowance {
	return allowance{
		name: "open-additional-properties",
		reason: "the zod converter writes additionalProperties: {} on every open object; an absent additionalProperties " +
			"and {} or true admit the same documents.",
		apply: eachOutputSubschema(func(text map[string]any) int {
			switch additional := text["additionalProperties"].(type) {
			case map[string]any:
				if len(additional) == 0 {
					delete(text, "additionalProperties")

					return 1
				}
			case bool:
				if additional {
					delete(text, "additionalProperties")

					return 1
				}
			}

			return 0
		}),
	}
}

func allowEmptyProperties() allowance {
	return allowance{
		name:   "empty-properties",
		reason: "the zod converter writes properties: {} for a record; an empty properties map constrains nothing.",
		apply: eachOutputSubschema(func(s map[string]any) int {
			if v, ok := s["properties"].(map[string]any); ok && len(v) == 0 {
				delete(s, "properties")

				return 1
			}

			return 0
		}),
	}
}

func allowSafeIntegerBounds() allowance {
	return allowance{
		name: "safe-integer-bounds",
		reason: "the zod converter bounds every integer to the JS safe-integer range; the authored output " +
			"schemas leave an integer unbounded. Output schemas describe what calliope answers and nothing validates them.",
		apply: eachOutputSubschema(func(text map[string]any) int {
			if text["type"] != "integer" {
				return 0
			}
			count := 0
			if text["minimum"] == float64(-safeInteger) {
				delete(text, "minimum")
				count++
			}
			if text["maximum"] == float64(safeInteger) {
				delete(text, "maximum")
				count++
			}

			return count
		}),
	}
}

func allowImpliedType() allowance {
	return allowance{
		name: "implied-type",
		reason: "the zod converter writes type beside a const or an enum; the authored schemas leave the type to the " +
			"value, which fixes it.",
		apply: eachOutputSubschema(func(text map[string]any) int {
			typ, ok := text["type"].(string)
			if !ok {
				return 0
			}
			if c, has := text["const"]; has && jsonType(c) == typ {
				delete(text, "type")

				return 1
			}
			if list, has := text["enum"].([]any); has && len(list) > 0 &&
				!slices.ContainsFunc(list, func(v any) bool { return jsonType(v) != typ }) {
				delete(text, "type")

				return 1
			}

			return 0
		}),
	}
}

func allowTaskSupport() allowance {
	return allowance{
		name: "task-support",
		reason: "the TypeScript SDK advertises execution.taskSupport: forbidden on every tool; the Go SDK has no task " +
			"support to advertise, and no tool can be run as a task on either door.",
		apply: func(doc map[string]any) int {
			count := 0
			for _, tool := range objects(doc["x-mcp-tools"]) {
				exec, ok := tool["execution"].(map[string]any)
				if ok && len(exec) == 1 && exec["taskSupport"] == "forbidden" {
					delete(tool, "execution")
					count++
				}
			}

			return count
		},
	}
}

func allowDoorAdvertisesQueryRepo() allowance {
	return allowance{
		name: "door-advertises-query-repo",
		reason: "the Go door adds the query form of file_revisions: it derives an optional repo query parameter and its " +
			"x-mcp-repo mark on GET /v1/file_revisions from the tool's optional repo property, and calliope serves that form " +
			"beside the /v1/file_revisions/repo/{repo} path form; the TypeScript door advertised the path form alone.",
		apply: func(doc map[string]any) int {
			operation, ok := objects(doc["paths"])["/v1/file_revisions"]["get"].(map[string]any)
			if !ok {
				return 0
			}
			count := 0
			if _, ok := operation["x-mcp-repo"]; ok {
				delete(operation, "x-mcp-repo")
				count++
			}
			params, _ := operation["parameters"].([]any)
			kept := make([]any, 0, len(params))
			for _, pool := range params {
				if m, ok := pool.(map[string]any); ok && m["in"] == "query" && m["name"] == "repo" {
					count++

					continue
				}
				kept = append(kept, pool)
			}
			operation["parameters"] = kept

			return count
		},
	}
}

// objects is the entries of v, when v is an object, that are themselves objects.
func objects(v any) map[string]map[string]any {
	out := map[string]map[string]any{}
	m, ok := v.(map[string]any)
	if !ok {
		return out
	}
	for k, e := range m {
		if o, ok := e.(map[string]any); ok {
			out[k] = o
		}
	}

	return out
}

func jsonType(v any) string {
	switch v.(type) {
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case nil:
		return "null"
	}

	return ""
}

// eachOutputSchema lifts a rewrite of one schema object to a document: it runs
// on the root of every tool's outputSchema.
func eachOutputSchema(rewrite func(map[string]any) int) func(map[string]any) int {
	return func(doc map[string]any) int {
		count := 0
		for _, tool := range objects(doc["x-mcp-tools"]) {
			if s, ok := tool["outputSchema"].(map[string]any); ok {
				count += rewrite(s)
			}
		}

		return count
	}
}

// eachOutputSubschema lifts a rewrite to every object inside every tool's
// outputSchema, the root included.
func eachOutputSubschema(rewrite func(map[string]any) int) func(map[string]any) int {
	var walk func(v any) int
	walk = func(v any) int {
		count := 0
		switch str := v.(type) {
		case []any:
			for _, e := range str {
				count += walk(e)
			}
		case map[string]any:
			for _, e := range str {
				count += walk(e)
			}
			count += rewrite(str)
		}

		return count
	}

	return eachOutputSchema(func(str map[string]any) int { return walk(str) })
}

// openapiDiff is every semantic difference between the committed document and
// the one the Go door serves: the same paths, methods, operations, parameters,
// request bodies, output schemas, annotations, marks and descriptions, once
// the allow-list's named representational differences are set aside. fired,
// when not nil, counts what each allowance rewrote.
func openapiDiff(committed, served any, fired map[string]int) []string {
	var out []string
	docs := map[string]map[string]any{}
	for name, doc := range map[string]any{"committed": committed, "served": served} {
		entries, ok := doc.(map[string]any)
		if !ok {
			out = append(out, fmt.Sprintf("the %s document is not an object", name))

			continue
		}
		docs[name] = entries
		for _, a := range openapiAllowances() {
			if n := a.apply(entries); fired != nil {
				fired[a.name] += n
			}
		}
	}
	if len(out) > 0 {
		return out
	}

	return diff(docs["committed"], docs["served"], "openapi")
}
