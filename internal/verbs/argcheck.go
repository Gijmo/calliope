package verbs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// schema is the part of a verb's input schema the argument check reads. Its
// properties keep their declared order: the first rule a call breaks is named.
type schema struct {
	types      []string
	props      []property
	hasProps   bool
	required   []string
	items      *schema
	branches   []*schema
	enum       []any
	hasConst   bool
	constVal   any
	pattern    string
	minLength  *int
	maxLength  *int
	minimum    *float64
	maximum    *float64
	exclMin    *float64
	exclMax    *float64
	minItems   *int
	maxItems   *int
	closed     bool
	valueShape *schema
	anyType    bool
}

type property struct {
	name string
	node *schema
}

func (s *schema) prop(name string) *schema {
	for _, p := range s.props {
		if p.name == name {
			return p.node
		}
	}

	return nil
}

func parseSchema(raw json.RawMessage) (*schema, error) {
	var fields map[string]json.RawMessage
	err := json.Unmarshal(raw, &fields)
	if err != nil {
		return nil, fmt.Errorf("json.Unmarshal: %w", err)
	}
	text := &schema{}
	if tester, ok := fields["type"]; ok {
		var one string
		var many []string
		switch {
		case json.Unmarshal(tester, &one) == nil:
			text.types = []string{one}
		case json.Unmarshal(tester, &many) == nil:
			text.types = many
			text.anyType = len(many) > 1
		}
	}
	if pool, ok := fields["properties"]; ok {
		var children map[string]json.RawMessage
		err = json.Unmarshal(pool, &children)
		if err != nil {
			return nil, fmt.Errorf("json.Unmarshal: %w", err)
		}
		names, _ := orderedKeys(pool)
		text.hasProps = true
		for _, name := range names {
			child, childErr := parseSchema(children[name])
			if childErr != nil {
				return nil, childErr
			}
			text.props = append(text.props, property{name, child})
		}
	}
	err = parseChildren(text, fields)
	if err != nil {
		return nil, err
	}
	parseBounds(text, fields)

	return text, nil
}

func parseChildren(text *schema, fields map[string]json.RawMessage) error {
	if r, ok := fields["required"]; ok {
		_ = json.Unmarshal(r, &text.required)
	}
	if r, ok := fields["items"]; ok {
		items, err := parseSchema(r)
		if err != nil {
			return err
		}
		text.items = items
	}
	err := parseBranches(text, fields)
	if err != nil {
		return err
	}
	if r, ok := fields["additionalProperties"]; ok {
		var flag bool
		if json.Unmarshal(r, &flag) == nil {
			text.closed = !flag
		} else {
			shape, parseErr := parseSchema(r)
			if parseErr == nil {
				text.valueShape = shape
			}
		}
	}
	if r, ok := fields["enum"]; ok {
		_ = json.Unmarshal(r, &text.enum)
	}
	if r, ok := fields["const"]; ok {
		text.hasConst = true
		_ = json.Unmarshal(r, &text.constVal)
	}

	return nil
}

func parseBranches(text *schema, fields map[string]json.RawMessage) error {
	for _, key := range []string{"oneOf", "anyOf"} {
		r, ok := fields[key]
		if !ok || len(text.branches) > 0 {
			continue
		}
		var list []json.RawMessage
		if json.Unmarshal(r, &list) != nil {
			continue
		}
		for _, b := range list {
			branch, err := parseSchema(b)
			if err != nil {
				return err
			}
			text.branches = append(text.branches, branch)
		}
	}

	return nil
}

func parseBounds(text *schema, fields map[string]json.RawMessage) {
	if r, ok := fields["pattern"]; ok {
		_ = json.Unmarshal(r, &text.pattern)
	}
	ints := map[string]**int{
		"minLength": &text.minLength,
		"maxLength": &text.maxLength,
		"minItems":  &text.minItems,
		"maxItems":  &text.maxItems,
	}
	for key, dst := range ints {
		if r, ok := fields[key]; ok {
			var n int
			if json.Unmarshal(r, &n) == nil {
				*dst = &n
			}
		}
	}
	floats := map[string]**float64{
		"minimum":          &text.minimum,
		"maximum":          &text.maximum,
		"exclusiveMinimum": &text.exclMin,
		"exclusiveMaximum": &text.exclMax,
	}
	for key, dst := range floats {
		if r, ok := fields[key]; ok {
			var n float64
			if json.Unmarshal(r, &n) == nil {
				*dst = &n
			}
		}
	}
}

// orderedKeys is the keys of a JSON object in document order.
func orderedKeys(raw json.RawMessage) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	_, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("json.Decoder.Token: %w", err)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("json.Decoder.Token: %w", err)
		}
		name, _ := tok.(string)
		keys = append(keys, name)
		var skip json.RawMessage
		err = dec.Decode(&skip)
		if err != nil {
			return nil, fmt.Errorf("json.Decoder.Decode: %w", err)
		}
	}

	return keys, nil
}

// doorCheck holds args to a schema's required list and closure the way the
// fleet's door does: a missing required field first, naming every one; then an
// undeclared root field of a closed schema; then an undeclared field of a closed
// record below the root, by path. It answers the refusal detail, or "" when the
// call holds.
func doorCheck(text *schema, call map[string]any) string {
	var missing []string
	for _, name := range text.required {
		if v, ok := call[name]; !ok || v == nil {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return "required: " + strings.Join(missing, ", ")
	}
	keys := slices.Sorted(maps.Keys(call))
	if unknown := undeclaredRoot(text, keys); len(unknown) > 0 {
		return "no such field: " + strings.Join(unknown, ", ")
	}
	var nested []string
	for _, k := range keys {
		if child := text.prop(k); child != nil {
			nested = append(nested, undeclared(k, child, call[k])...)
		}
	}
	if len(nested) > 0 {
		return "no such field: " + strings.Join(nested, ", ")
	}

	return ""
}

func undeclaredRoot(text *schema, keys []string) []string {
	var unknown []string
	if !text.closed {
		return unknown
	}
	for _, k := range keys {
		if text.prop(k) == nil {
			unknown = append(unknown, k)
		}
	}

	return unknown
}

// candidates are the branches of a union a value can be: every branch whose
// const fields the value carries with the same value.
func candidates(s *schema, value map[string]any) []*schema {
	var out []*schema
	for _, schema := range s.branches {
		if !slices.Contains(schema.types, "object") && !schema.hasProps {
			continue
		}
		fits := true
		for _, p := range schema.props {
			if p.node.hasConst && value[p.name] != p.node.constVal {
				fits = false
			}
		}
		if fits {
			out = append(out, schema)
		}
	}

	return out
}

func undeclared(path string, text *schema, value any) []string {
	if list, ok := value.([]any); ok {
		return undeclaredIn(path, text, list)
	}
	obj, ok := value.(map[string]any)
	if !ok || text == nil {
		return nil
	}
	shapes := candidates(text, obj)
	if text.hasProps {
		shapes = []*schema{text}
	}
	if len(shapes) == 0 {
		return nil
	}
	var out []string
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		owner := ownerOf(shapes, key)
		if owner == nil {
			if allClosed(shapes) {
				out = append(out, path+"."+key)
			}

			continue
		}
		out = append(out, undeclared(path+"."+key, owner.prop(key), obj[key])...)
	}

	return out
}

func undeclaredIn(path string, text *schema, list []any) []string {
	out := make([]string, 0, len(list))
	for i, e := range list {
		var items *schema
		if text != nil {
			items = text.items
		}
		out = append(out, undeclared(fmt.Sprintf("%s[%d]", path, i), items, e)...)
	}

	return out
}

func ownerOf(shapes []*schema, key string) *schema {
	for _, sh := range shapes {
		if sh.prop(key) != nil {
			return sh
		}
	}

	return nil
}

func allClosed(shapes []*schema) bool {
	for _, s := range shapes {
		if !s.closed {
			return false
		}
	}

	return true
}

// shapeIssue is the first rule a value breaks under s, spelled as the fleet's
// callers have always read it ("<rule> at <path>"), or "" when it holds. present
// is false for a field the call left out.
func shapeIssue(path string, text *schema, value any, present bool) string {
	located := func(msg string) string {
		if msg == "" || path == "" {
			return msg
		}

		return msg + " at " + path
	}
	if !present {
		return located(missingMessage(text))
	}
	if len(text.branches) > 0 {
		return unionIssue(path, text, value)
	}
	if len(text.enum) > 0 && !slices.Contains(text.enum, value) {
		return located(enumMessage(text.enum))
	}
	if msg := typeIssue(text, value); msg != "" {
		return located(msg)
	}
	if text.hasConst && value != text.constVal {
		return located("Invalid input: expected " + quoteJSON(text.constVal))
	}

	return valueIssue(path, text, value, located)
}

func valueIssue(path string, text *schema, value any, located func(string) string) string {
	switch val := value.(type) {
	case string:
		return located(stringIssue(text, val))
	case float64:
		return located(numberIssue(text, val))
	case []any:
		return arrayIssue(path, text, val, located)
	case map[string]any:
		return objectIssue(path, text, val)
	}

	return ""
}

func unionIssue(path string, text *schema, val any) string {
	if obj, isObject := val.(map[string]any); isObject && discriminatorKey(text) != "" {
		return discriminated(path, text, obj)
	}
	var last string
	for _, b := range text.branches {
		msg := shapeIssue(path, b, val, true)
		if msg == "" {
			return ""
		}
		last = msg
	}

	return last
}

func discriminated(path string, text *schema, obj map[string]any) string {
	key := discriminatorKey(text)
	var hits []*schema
	for _, b := range text.branches {
		if p := b.prop(key); p != nil && p.hasConst && p.constVal == obj[key] {
			hits = append(hits, b)
		}
	}
	if len(hits) == 1 {
		return shapeIssue(path, hits[0], obj, true)
	}
	if path != "" {
		key = path + "." + key
	}

	return "Invalid discriminator value. Expected " + discriminatorWords(text) + " at " + key
}

func discriminatorKey(s *schema) string {
	for _, b := range s.branches {
		for _, p := range b.props {
			if p.node.hasConst {
				return p.name
			}
		}
	}

	return ""
}

func discriminatorWords(s *schema) string {
	var words []string
	for _, b := range s.branches {
		for _, p := range b.props {
			if p.node.hasConst {
				words = append(words, fmt.Sprintf("'%v'", p.node.constVal))

				break
			}
		}
	}

	return strings.Join(words, " | ")
}

func expectedName(text *schema) string {
	switch {
	case text.valueShape != nil && !text.hasProps:
		return "record"
	case len(text.types) == 0:
		return "unknown"
	}
	switch text.types[0] {
	case "integer":
		return number2
	default:
		return text.types[0]
	}
}

func missingMessage(text *schema) string {
	if len(text.enum) > 0 {
		return enumMessage(text.enum)
	}
	if text.hasConst {
		return "Invalid input: expected " + quoteJSON(text.constVal)
	}

	return fmt.Sprintf("Invalid input: expected %s, received undefined", expectedName(text))
}

func enumMessage(enum []any) string {
	if len(enum) == 1 {
		return "Invalid input: expected " + quoteJSON(enum[0])
	}
	words := make([]string, len(enum))
	for i, e := range enum {
		words[i] = quoteJSON(e)
	}

	return "Invalid option: expected one of " + strings.Join(words, "|")
}

func quoteJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}

	return string(raw)
}

func kindOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return number2
	case string:
		return "string"
	case []any:
		return "array"
	default:
		return "object"
	}
}

func typeIssue(text *schema, val any) string {
	if len(text.types) == 0 || text.anyType {
		return ""
	}
	want := text.types[0]
	got := kindOf(val)
	switch {
	case want == "integer" && got == number2:
		if n, ok := val.(float64); ok && n != math.Trunc(n) {
			return "Invalid input: expected int, received number"
		}

		return ""
	case want == got:
		return ""
	}

	return fmt.Sprintf("Invalid input: expected %s, received %s", expectedName(text), got)
}

func stringIssue(text *schema, val string) string {
	n := len([]rune(val))
	if text.minLength != nil && n < *text.minLength {
		return fmt.Sprintf("Too small: expected string to have >=%d characters", *text.minLength)
	}
	if text.maxLength != nil && n > *text.maxLength {
		return fmt.Sprintf("Too big: expected string to have <=%d characters", *text.maxLength)
	}
	if text.pattern != "" && !matches(text.pattern, val) {
		return fmt.Sprintf("Invalid string: must match pattern /%s/", text.pattern)
	}

	return ""
}

func matches(pattern, val string) bool {
	return regexp.MustCompile(strings.ReplaceAll(pattern, `\/`, "/")).MatchString(val)
}

func numberIssue(text *schema, val float64) string {
	switch {
	case text.minimum != nil && val < *text.minimum:
		return "Too small: expected number to be >=" + number(*text.minimum)
	case text.exclMin != nil && val <= *text.exclMin:
		return "Too small: expected number to be >" + number(*text.exclMin)
	case text.maximum != nil && val > *text.maximum:
		return "Too big: expected number to be <=" + number(*text.maximum)
	case text.exclMax != nil && val >= *text.exclMax:
		return "Too big: expected number to be <" + number(*text.exclMax)
	}

	return ""
}

func number(n float64) string {
	if n == math.Trunc(n) && math.Abs(n) < 1e15 {
		return strconv.FormatInt(int64(n), 10)
	}

	return fmt.Sprintf("%g", n)
}

func arrayIssue(path string, text *schema, val []any, at func(string) string) string {
	if text.minItems != nil && len(val) < *text.minItems {
		return at(fmt.Sprintf("Too small: expected array to have >=%d items", *text.minItems))
	}
	if text.maxItems != nil && len(val) > *text.maxItems {
		return at(fmt.Sprintf("Too big: expected array to have <=%d items", *text.maxItems))
	}
	if text.items == nil {
		return ""
	}
	for i, e := range val {
		if msg := shapeIssue(fmt.Sprintf("%s[%d]", path, i), text.items, e, true); msg != "" {
			return msg
		}
	}

	return ""
}

func objectIssue(path string, text *schema, val map[string]any) string {
	join := func(name string) string {
		if path == "" {
			return name
		}

		return path + "." + name
	}
	for _, p := range text.props {
		child, present := val[p.name]
		if !present && !slices.Contains(text.required, p.name) {
			continue
		}
		if msg := shapeIssue(join(p.name), p.node, child, present); msg != "" {
			return msg
		}
	}
	if text.valueShape != nil && !text.hasProps {
		for _, k := range slices.Sorted(maps.Keys(val)) {
			if msg := shapeIssue(join(k), text.valueShape, val[k], true); msg != "" {
				return msg
			}
		}
	}

	return ""
}
