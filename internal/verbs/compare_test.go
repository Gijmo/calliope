package verbs

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
)

func placeholders() map[string]func(any) bool {
	return map[string]func(any) bool{
		"<<instant>>":  textRule(`^\d{4}-\d\d-\d\dT[\d:.]+(Z|[+-]\d\d:\d\d)$`),
		"<<uuid>>":     textRule(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`),
		"<<hex64>>":    textRule(`^[0-9a-f]{64}$`),
		"<<hex32>>":    textRule(`^[0-9a-f]{32}$`),
		"<<ip>>":       textRule(`(?i)^(::ffff:)?(\d{1,3}\.){3}\d{1,3}$|^[0-9a-f:]+$`),
		"<<listener>>": textRule(`^plaintext:\d+$`),
		"<<number>>": func(v any) bool {
			n, ok := v.(float64)

			return ok && !math.IsInf(n, 0) && !math.IsNaN(n)
		},
		"<<string>>": func(v any) bool {
			s, ok := v.(string)

			return ok && s != ""
		},
		"<<any>>": func(v any) bool { return v != nil },
	}
}

func textRule(pattern string) func(any) bool {
	re := regexp.MustCompile(pattern)

	return func(v any) bool {
		s, ok := v.(string)

		return ok && re.MatchString(s)
	}
}

func render(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}

	return string(raw)
}

func mismatch(want, got any, at string) []string {
	return []string{fmt.Sprintf("%s: want %s, got %s", at, render(want), render(got))}
}

// diff is every difference between a recorded value and an observed one: a
// string equal to a placeholder is a typed match, objects compare both ways.
func diff(want, got any, where string) []string {
	switch wanted := want.(type) {
	case string:
		if rule, ok := placeholders()[wanted]; ok {
			if rule(got) {
				return nil
			}

			return mismatch(want, got, where)
		}
	case []any:
		return diffList(wanted, got, where)
	case map[string]any:
		return diffObject(wanted, got, where)
	}
	if reflect.DeepEqual(want, got) {
		return nil
	}

	return mismatch(want, got, where)
}

func diffList(wanted []any, got any, where string) []string {
	gotList, ok := got.([]any)
	if !ok || len(gotList) != len(wanted) {
		return mismatch(wanted, got, where)
	}
	var out []string
	for i := range wanted {
		out = append(out, diff(wanted[i], gotList[i], fmt.Sprintf("%s[%d]", where, i))...)
	}

	return out
}

func diffObject(wanted map[string]any, got any, where string) []string {
	gotMap, ok := got.(map[string]any)
	if !ok {
		return mismatch(wanted, got, where)
	}
	keys := map[string]bool{}
	for k := range wanted {
		keys[k] = true
	}
	for k := range gotMap {
		keys[k] = true
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	slices.Sort(names)
	var out []string
	for _, key := range names {
		wantValue, inWant := wanted[key]
		gotValue, inGot := gotMap[key]
		switch {
		case !inWant:
			out = append(out, fmt.Sprintf("%s.%s: unexpected %s", where, key, render(gotValue)))
		case !inGot:
			out = append(out, fmt.Sprintf("%s.%s: missing, want %s", where, key, render(wantValue)))
		default:
			out = append(out, diff(wantValue, gotValue, where+"."+key)...)
		}
	}

	return out
}
