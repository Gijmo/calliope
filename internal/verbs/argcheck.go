package verbs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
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
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	s := &schema{}
	if t, ok := fields["type"]; ok {
		var one string
		var many []string
		switch {
		case json.Unmarshal(t, &one) == nil:
			s.types = []string{one}
		case json.Unmarshal(t, &many) == nil:
			s.types = many
			s.anyType = len(many) > 1
		}
	}
	if p, ok := fields["properties"]; ok {
		names, err := orderedKeys(p)
		if err != nil {
			return nil, err
		}
		var children map[string]json.RawMessage
		if err := json.Unmarshal(p, &children); err != nil {
			return nil, err
		}
		s.hasProps = true
		for _, name := range names {
			child, err := parseSchema(children[name])
			if err != nil {
				return nil, err
			}
			s.props = append(s.props, property{name, child})
		}
	}
	if err := parseChildren(s, fields); err != nil {
		return nil, err
	}
	parseBounds(s, fields)
	return s, nil
}

func parseChildren(s *schema, fields map[string]json.RawMessage) error {
	if r, ok := fields["required"]; ok {
		_ = json.Unmarshal(r, &s.required)
	}
	if r, ok := fields["items"]; ok {
		items, err := parseSchema(r)
		if err != nil {
			return err
		}
		s.items = items
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		r, ok := fields[key]
		if !ok || len(s.branches) > 0 {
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
			s.branches = append(s.branches, branch)
		}
	}
	if r, ok := fields["additionalProperties"]; ok {
		var flag bool
		if json.Unmarshal(r, &flag) == nil {
			s.closed = !flag
		} else if shape, err := parseSchema(r); err == nil {
			s.valueShape = shape
		}
	}
	if r, ok := fields["enum"]; ok {
		_ = json.Unmarshal(r, &s.enum)
	}
	if r, ok := fields["const"]; ok {
		s.hasConst = true
		_ = json.Unmarshal(r, &s.constVal)
	}
	return nil
}

func parseBounds(s *schema, fields map[string]json.RawMessage) {
	if r, ok := fields["pattern"]; ok {
		_ = json.Unmarshal(r, &s.pattern)
	}
	ints := map[string]**int{"minLength": &s.minLength, "maxLength": &s.maxLength, "minItems": &s.minItems, "maxItems": &s.maxItems}
	for key, dst := range ints {
		if r, ok := fields[key]; ok {
			var n int
			if json.Unmarshal(r, &n) == nil {
				*dst = &n
			}
		}
	}
	floats := map[string]**float64{"minimum": &s.minimum, "maximum": &s.maximum, "exclusiveMinimum": &s.exclMin, "exclusiveMaximum": &s.exclMax}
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
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, _ := tok.(string)
		keys = append(keys, name)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

// doorCheck holds args to a schema's required list and closure the way the
// fleet's door does: a missing required field first, naming every one; then an
// undeclared root field of a closed schema; then an undeclared field of a closed
// record below the root, by path. It answers the refusal detail, or "" when the
// call holds.
func doorCheck(s *schema, call map[string]any) string {
	var missing []string
	for _, name := range s.required {
		if v, ok := call[name]; !ok || v == nil {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return "required: " + strings.Join(missing, ", ")
	}
	keys := make([]string, 0, len(call))
	for k := range call {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if s.closed {
		var unknown []string
		for _, k := range keys {
			if s.prop(k) == nil {
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			return "no such field: " + strings.Join(unknown, ", ")
		}
	}
	var nested []string
	for _, k := range keys {
		if child := s.prop(k); child != nil {
			nested = append(nested, undeclared(k, child, call[k])...)
		}
	}
	if len(nested) > 0 {
		return "no such field: " + strings.Join(nested, ", ")
	}
	return ""
}

// candidates are the branches of a union a value can be: every branch whose
// const fields the value carries with the same value.
func candidates(s *schema, value map[string]any) []*schema {
	var out []*schema
	for _, b := range s.branches {
		if !slices.Contains(b.types, "object") && !b.hasProps {
			continue
		}
		fits := true
		for _, p := range b.props {
			if p.node.hasConst && value[p.name] != p.node.constVal {
				fits = false
			}
		}
		if fits {
			out = append(out, b)
		}
	}
	return out
}

func undeclared(path string, s *schema, value any) []string {
	if list, ok := value.([]any); ok {
		var out []string
		for i, e := range list {
			var items *schema
			if s != nil {
				items = s.items
			}
			out = append(out, undeclared(fmt.Sprintf("%s[%d]", path, i), items, e)...)
		}
		return out
	}
	obj, ok := value.(map[string]any)
	if !ok || s == nil {
		return nil
	}
	shapes := candidates(s, obj)
	if s.hasProps {
		shapes = []*schema{s}
	}
	if len(shapes) == 0 {
		return nil
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []string
	for _, k := range keys {
		var owner *schema
		for _, sh := range shapes {
			if sh.prop(k) != nil {
				owner = sh
				break
			}
		}
		if owner == nil {
			if allClosed(shapes) {
				out = append(out, path+"."+k)
			}
			continue
		}
		out = append(out, undeclared(path+"."+k, owner.prop(k), obj[k])...)
	}
	return out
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
func shapeIssue(path string, s *schema, v any, present bool) string {
	at := func(msg string) string {
		if msg == "" || path == "" {
			return msg
		}
		return msg + " at " + path
	}
	if !present {
		return at(missingMessage(s))
	}
	if len(s.branches) > 0 {
		return unionIssue(path, s, v, at)
	}
	if msg := typeIssue(s, v); msg != "" {
		return at(msg)
	}
	if s.hasConst && v != s.constVal {
		return at(fmt.Sprintf("Invalid input: expected %s", quoteJSON(s.constVal)))
	}
	if len(s.enum) > 0 && !slices.Contains(s.enum, v) {
		return at(enumMessage(s.enum))
	}
	switch val := v.(type) {
	case string:
		return at(stringIssue(s, val))
	case float64:
		return at(numberIssue(s, val))
	case []any:
		return arrayIssue(path, s, val, at)
	case map[string]any:
		return objectIssue(path, s, val)
	}
	return ""
}

func unionIssue(path string, s *schema, v any, at func(string) string) string {
	if obj, ok := v.(map[string]any); ok && discriminated(s) {
		key := discriminatorKey(s)
		var hits []*schema
		for _, b := range s.branches {
			if p := b.prop(key); p != nil && p.hasConst && p.constVal == obj[key] {
				hits = append(hits, b)
			}
		}
		if len(hits) == 1 {
			return shapeIssue(path, hits[0], v, true)
		}
		if path != "" {
			key = path + "." + key
		}
		return "Invalid discriminator value. Expected " + discriminatorWords(s) + " at " + key
	}
	var last string
	for _, b := range s.branches {
		msg := shapeIssue(path, b, v, true)
		if msg == "" {
			return ""
		}
		last = msg
	}
	return last
}

func discriminated(s *schema) bool {
	for _, b := range s.branches {
		for _, p := range b.props {
			if p.node.hasConst {
				return true
			}
		}
	}
	return false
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

func expectedName(s *schema) string {
	switch {
	case len(s.enum) > 0:
		return ""
	case s.valueShape != nil && !s.hasProps:
		return "record"
	case len(s.types) == 0:
		return "unknown"
	}
	switch s.types[0] {
	case "integer":
		return "number"
	default:
		return s.types[0]
	}
}

func missingMessage(s *schema) string {
	if len(s.enum) > 0 {
		return enumMessage(s.enum)
	}
	if s.hasConst {
		return fmt.Sprintf("Invalid input: expected %s", quoteJSON(s.constVal))
	}
	return fmt.Sprintf("Invalid input: expected %s, received undefined", expectedName(s))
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
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	default:
		return "object"
	}
}

func typeIssue(s *schema, v any) string {
	if len(s.types) == 0 || s.anyType {
		return ""
	}
	want := s.types[0]
	got := kindOf(v)
	switch {
	case want == "integer" && got == "number":
		if n := v.(float64); n != math.Trunc(n) {
			return "Invalid input: expected int, received number"
		}
		return ""
	case want == got:
		return ""
	}
	return fmt.Sprintf("Invalid input: expected %s, received %s", expectedName(s), got)
}

func stringIssue(s *schema, v string) string {
	n := len([]rune(v))
	if s.minLength != nil && n < *s.minLength {
		return fmt.Sprintf("Too small: expected string to have >=%d characters", *s.minLength)
	}
	if s.maxLength != nil && n > *s.maxLength {
		return fmt.Sprintf("Too big: expected string to have <=%d characters", *s.maxLength)
	}
	if s.pattern != "" && !matches(s.pattern, v) {
		return fmt.Sprintf("Invalid string: must match pattern /%s/", s.pattern)
	}
	return ""
}

var patterns = map[string]*regexp.Regexp{}

func matches(pattern, v string) bool {
	re, ok := patterns[pattern]
	if !ok {
		re = regexp.MustCompile(strings.ReplaceAll(pattern, `\/`, "/"))
		patterns[pattern] = re
	}
	return re.MatchString(v)
}

func numberIssue(s *schema, v float64) string {
	switch {
	case s.minimum != nil && v < *s.minimum:
		return fmt.Sprintf("Too small: expected number to be >=%s", number(*s.minimum))
	case s.exclMin != nil && v <= *s.exclMin:
		return fmt.Sprintf("Too small: expected number to be >%s", number(*s.exclMin))
	case s.maximum != nil && v > *s.maximum:
		return fmt.Sprintf("Too big: expected number to be <=%s", number(*s.maximum))
	case s.exclMax != nil && v >= *s.exclMax:
		return fmt.Sprintf("Too big: expected number to be <%s", number(*s.exclMax))
	}
	return ""
}

func number(n float64) string {
	if n == math.Trunc(n) && math.Abs(n) < 1e15 {
		return fmt.Sprintf("%d", int64(n))
	}
	return fmt.Sprintf("%g", n)
}

func arrayIssue(path string, s *schema, v []any, at func(string) string) string {
	if s.minItems != nil && len(v) < *s.minItems {
		return at(fmt.Sprintf("Too small: expected array to have >=%d items", *s.minItems))
	}
	if s.maxItems != nil && len(v) > *s.maxItems {
		return at(fmt.Sprintf("Too big: expected array to have <=%d items", *s.maxItems))
	}
	if s.items == nil {
		return ""
	}
	for i, e := range v {
		if msg := shapeIssue(fmt.Sprintf("%s[%d]", path, i), s.items, e, true); msg != "" {
			return msg
		}
	}
	return ""
}

func objectIssue(path string, s *schema, v map[string]any) string {
	join := func(name string) string {
		if path == "" {
			return name
		}
		return path + "." + name
	}
	for _, p := range s.props {
		child, present := v[p.name]
		if !present && !slices.Contains(s.required, p.name) {
			continue
		}
		if msg := shapeIssue(join(p.name), p.node, child, present); msg != "" {
			return msg
		}
	}
	if s.valueShape != nil && !s.hasProps {
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if msg := shapeIssue(join(k), s.valueShape, v[k], true); msg != "" {
				return msg
			}
		}
	}
	return ""
}
