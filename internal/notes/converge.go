package notes

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/stellar-core-go/converge"
)

// ConvergeModeEnv selects the witness: legacy leaves the core uncalled, anything
// else witnesses.
const ConvergeModeEnv = "CALLIOPE_CONVERGE_MODE"

const convergeAuthor = "calliope"

// ConvergeCases are the disagreement cases; all three gate the enforce flip.
func ConvergeCases() []string {
	return []string{converge.CaseOutcome, converge.CaseOps, converge.CaseRefusal}
}

// ConvergeMode is legacy (the core is not called) or witness. Anything but
// legacy is witness.
func ConvergeMode(getenv func(string) string) string {
	if getenv(ConvergeModeEnv) == legacy {
		return legacy
	}

	return "witness"
}

// FactOp is one comparable fact op.
type FactOp struct {
	// Kind is add or retract.
	Kind string
	P    string
	O    string
	Node bool
}

// HeldEdge is a held outbound edge, with the scope it lives in ("" is the write
// scope).
type HeldEdge struct {
	Predicate string
	Value     string
	IsNode    bool
	Graph     string
}

// Converger counts what the converge witness sees. Each one owns its counters,
// its logger and the source of the core it asks.
type Converger struct {
	core func() (*converge.Core, error)
	log  *slog.Logger

	calls, faults         atomic.Int64
	outcome, ops, refusal atomic.Int64
}

// NewConverger is a witness over a core of its own, made once here and asked on
// every Observe, logging to the default logger. The core counts its own faults,
// so a star makes one Converger at boot and hands it down. A core that cannot
// be made is a counted fault on every Observe, as for any core that cannot
// answer.
func NewConverger(ctx context.Context) *Converger { return convergerOver(ctx, converge.NewCore) }

// convergerOver is the witness over the core build makes.
func convergerOver(ctx context.Context, build func(context.Context) (*converge.Core, error)) *Converger {
	core, err := build(ctx)

	return &Converger{core: func() (*converge.Core, error) { return core, err }, log: slog.Default()}
}

// Metrics are the counters as heartbeat metrics: always present, zero until
// counted.
func (c *Converger) Metrics() map[string]int64 {
	return map[string]int64{
		"calliope_converge_core_calls_total":                 c.calls.Load(),
		"calliope_converge_core_faults_total":                c.faults.Load(),
		"calliope_converge_core_disagreements_outcome_total": c.outcome.Load(),
		"calliope_converge_core_disagreements_ops_total":     c.ops.Load(),
		"calliope_converge_core_disagreements_refusal_total": c.refusal.Load(),
		"calliope_converge_core_enforcing":                   0,
	}
}

// FactOps reduces admitted edge ops to comparable fact ops (other ops are
// skipped).
func FactOps(ops []chaosdial.Op) []FactOp {
	out := []FactOp{}
	for _, operation := range ops {
		name := operation.Name()
		if name != addedge && name != removeedge {
			continue
		}
		kind := "retract"
		if name == addedge {
			kind = "add"
		}
		object, node := "", false
		if v, ok := operation["to_node"].(string); ok {
			object, node = v, true
		} else if v, ok := operation["to_literal"].(string); ok {
			object = v
		}
		p, _ := operation["predicate"].(string)
		out = append(out, FactOp{Kind: kind, P: p, O: object, Node: node})
	}

	return out
}

// Observation is what the legacy path did, for one note.
type Observation struct {
	// Name is the note's name (its identity).
	Name string
	// Holders is the node tokens holding the name now; empty for a mint.
	Holders []string
	// Scope is the write scope.
	Scope string
	// One is the wanted single-valued slots.
	One *Attrs
	// Additive is the add-only pairs.
	Additive []Attr
	// Held is the held edges read before the legacy write (empty for a mint).
	Held []HeldEdge
	// LegacyOutcome is unchanged, created or updated.
	LegacyOutcome string
	LegacyOps     []FactOp
}

// BuildQuery is the core's query for one observation.
func BuildQuery(observation Observation) converge.FactsQuery {
	one := observation.One.Pairs()
	slots := []converge.Slot{}
	owned := map[string]struct{}{}
	for _, a := range one {
		slots = append(slots, converge.Slot{S: observation.Name, P: a.Predicate, Mode: converge.SlotModeOne})
		owned[a.Predicate] = struct{}{}
	}
	for _, a := range observation.Additive {
		if _, ok := owned[a.Predicate]; !ok {
			slots = append(slots, converge.Slot{S: observation.Name, P: a.Predicate, Mode: converge.SlotModeAddOnly})
			owned[a.Predicate] = struct{}{}
		}
	}
	heldLabel, wantedLabel := "", observation.Name
	if len(observation.Holders) > 0 {
		heldLabel, wantedLabel = observation.Name, ""
	}
	additive := slices.Concat(one, observation.Additive)
	wanted := make([]converge.Fact, 0, len(additive))
	for _, a := range additive {
		wanted = append(wanted, converge.Fact{S: observation.Name, P: a.Predicate, O: a.Value, G: observation.Scope})
	}
	home := chaosdial.GraphToken(observation.Scope)
	held := []converge.Fact{}
	for _, heldEdge := range observation.Held {
		if _, ok := owned[heldEdge.Predicate]; !ok {
			continue
		}
		graph := heldEdge.Graph
		if graph == "" || graph == home {
			graph = observation.Scope
		}
		held = append(
			held,
			converge.Fact{S: observation.Name, P: heldEdge.Predicate, O: heldEdge.Value, G: graph, Node: heldEdge.IsNode},
		)
	}

	return converge.FactsQuery{
		Author:  convergeAuthor,
		Reach:   converge.Reach{WriteGraph: observation.Scope, DrainGraphs: []string{}},
		Consent: converge.ConsentOff,
		Acks:    []string{},
		Subjects: []converge.Subject{{
			Key: observation.Name, Holders: slices.Concat(
				[]string{},
				observation.Holders,
			), HeldLabel: heldLabel, WantedLabel: wantedLabel,
		}},
		Slots:       slots,
		Wanted:      wanted,
		Held:        held,
		Faults:      []converge.Fault{},
		Lineage:     []converge.Lineage{},
		HeldLineage: []converge.Lineage{},
		Bodies:      []converge.BodyHome{},
		Cues:        []converge.Cue{},
		ChildSets:   []converge.ChildSet{},
		Retire:      []string{},
	}
}

// differing is the ops one side has more of than the other, counting repeats.
func differing(legacy, core []FactOp) []FactOp {
	legacyOnly := slices.Clone(legacy)
	coreOnly := []FactOp{}
	for _, op := range core {
		if i := slices.Index(legacyOnly, op); i < 0 {
			coreOnly = append(coreOnly, op)
		} else {
			legacyOnly = slices.Delete(legacyOnly, i, i+1)
		}
	}

	return append(legacyOnly, coreOnly...)
}

func coreFactOps(receipt *converge.Receipt) []FactOp {
	core := []FactOp{}
	for _, opn := range receipt.Ops {
		kind := fmt.Sprint(opn.Kind)
		if kind == "relabel" {
			continue
		}
		if kind != "add" {
			kind = "retract"
		}
		core = append(core, FactOp{Kind: kind, P: opn.P, O: opn.O, Node: opn.Node})
	}

	return core
}

// Disagreement names how legacy and core differ.
type Disagreement struct {
	Case string
	Why  string
}

// Classify names the disagreement between the legacy observation and the core's
// answer (a receipt, or a refusal), or nil when they agree.
func Classify(observation Observation, receipt *converge.Receipt, refusal *converge.Refusal) *Disagreement {
	if refusal != nil {
		return &Disagreement{Case: converge.CaseRefusal, Why: "core refused a write legacy made: " + refusal.Code}
	}
	if verdict := fmt.Sprint(receipt.Verdict); verdict != "holds" {
		return &Disagreement{Case: converge.CaseOutcome, Why: fmt.Sprintf("core's verdict is %s, legacy wrote", verdict)}
	}
	core := coreFactOps(receipt)
	differ := differing(observation.LegacyOps, core)
	coreOutcome := fmt.Sprint(receipt.Outcome)
	sameOutcome := observation.LegacyOutcome == coreOutcome
	if sameOutcome && len(differ) == 0 {
		return nil
	}
	preds := []string{}
	for _, d := range differ {
		if p := d.Kind + " " + d.P; !slices.Contains(preds, p) {
			preds = append(preds, p)
		}
	}
	sort.Strings(preds)
	kase := converge.CaseOutcome
	if sameOutcome {
		kase = converge.CaseOps
	}

	return &Disagreement{
		Case: kase,
		Why: fmt.Sprintf(
			"legacy %s, core %s; differing ops [%s]",
			observation.LegacyOutcome,
			coreOutcome,
			strings.Join(preds, ", "),
		),
	}
}

// Observe asks the core and compares. It never changes the caller's answer and
// never fails: a core that cannot answer is a counted fault. A nil Converger
// asks no core.
func (c *Converger) Observe(ctx context.Context, observation Observation, getenv func(string) string) {
	if c == nil || ConvergeMode(getenv) == legacy {
		return
	}
	c.calls.Add(1)
	core, err := c.core()
	var receipt *converge.Receipt
	var refusal *converge.Refusal
	if err == nil {
		receipt, refusal, err = core.DecideFacts(ctx, BuildQuery(observation))
	}
	if err != nil {
		c.faults.Add(1)
		c.log.Error("converge witness: core did not answer; the legacy answer stands", "err", err)

		return
	}
	found := Classify(observation, receipt, refusal)
	if found == nil {
		return
	}
	switch found.Case {
	case converge.CaseOutcome:
		c.outcome.Add(1)
	case converge.CaseOps:
		c.ops.Add(1)
	default:
		c.refusal.Add(1)
	}
	c.log.Warn("converge witness: legacy and core disagree", "case", found.Case, "why", found.Why)
}
