package notes

// Attrs is an insertion-ordered map of single-valued attributes: setting a key
// again keeps its first position and takes the new value.
type Attrs struct {
	keys []string
	vals map[string]string
}

// Set holds value under predicate.
func (a *Attrs) Set(predicate, value string) {
	if a.vals == nil {
		a.vals = map[string]string{}
	}
	if _, ok := a.vals[predicate]; !ok {
		a.keys = append(a.keys, predicate)
	}
	a.vals[predicate] = value
}

// Get is the value under predicate.
func (a *Attrs) Get(predicate string) (string, bool) {
	v, ok := a.vals[predicate]

	return v, ok
}

// Pairs is the attributes in insertion order.
func (a *Attrs) Pairs() []Attr {
	out := make([]Attr, 0, len(a.keys))
	for _, k := range a.keys {
		out = append(out, Attr{Predicate: k, Value: a.vals[k]})
	}

	return out
}
