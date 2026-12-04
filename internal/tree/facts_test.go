package tree

import (
	"errors"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func check(predicate, literal string) ([]SlotFact, error) {
	return ValidateSlotFacts([]SlotFact{lit(predicate, literal)}, "t", KindAdd)
}

func mustCheck(t *testing.T, predicate, literal string) {
	t.Helper()
	got, err := check(predicate, literal)
	noErr(t, err)
	eq(t, got, []SlotFact{lit(predicate, literal)}, predicate)
}

func refuses(t *testing.T, facts []SlotFact, text, mode, msg string) {
	t.Helper()
	_, err := ValidateSlotFacts(facts, text, mode)
	var fe *SlotFactError
	if !errors.As(err, &fe) || fe.Msg != msg || fe.Code() != CodeBadArgs {
		t.Fatalf("err = %v, want a SlotFactError %q", err, msg)
	}
}

func TestSpanBoundsAcceptIntegerSeqsMinusOneIncluded(t *testing.T) {
	for _, p := range []string{"spanFrom", "spanTo"} {
		for _, v := range []string{"0", "-1", "1116"} {
			mustCheck(t, p, v)
		}
	}
}

func TestSpanBoundsRejectANonIntegerNamingIt(t *testing.T) {
	for _, p := range []string{"spanFrom", "spanTo"} {
		for _, bad := range []string{"abc", "1x", "x1", "1.5", "--1", "1-", " 1"} {
			refuses(t, []SlotFact{lit(p, bad)}, "t", KindAdd, "facts: "+p+" must be an integer seq")
		}
	}
}

func TestOnlyTheSpanBoundsAreHeldToTheSeqPattern(t *testing.T) {
	mustCheck(t, "legacyId", "7")
	mustCheck(t, "signedAs", "not-a-number")
	refuses(t, []SlotFact{lit("legacyId", "12x")}, "t", KindAdd, "facts: legacyId must be a non-negative integer")
}

func TestTurnsDigestIsExactlySixteenLowerCaseHex(t *testing.T) {
	mustCheck(t, "turnsDigest", "0123456789abcdef")
	for _, bad := range []string{"0123456789abcde", "0123456789abcdef0", "0123456789ABCDEF", "0123456789abcdeg", "zz0123456789abcdef", "0123456789abcdef\n", "  0123456789abcdef"} {
		refuses(t, []SlotFact{lit("turnsDigest", bad)}, "t", KindAdd, "facts: turnsDigest must be 16 lower-case hex")
	}
	mustCheck(t, "signedAs", "short")
}

func TestValidateRefusesAPredicateOutsideTheAllowList(t *testing.T) {
	refuses(t, []SlotFact{lit("madeUp", "v")}, "t", KindAdd,
		`facts: predicate "madeUp" is not allowed (allowed: authoredBy, writtenIn, fromCheckpoint, quotes, links, writtenAt, authorKind, contentHash, signedAs, inSeat, authored, legacyId, spanFrom, spanTo, turnsDigest)`)
	refuses(t, []SlotFact{lit("<tag>&", "v")}, "t", KindAdd,
		`facts: predicate "<tag>&" is not allowed (allowed: authoredBy, writtenIn, fromCheckpoint, quotes, links, writtenAt, authorKind, contentHash, signedAs, inSeat, authored, legacyId, spanFrom, spanTo, turnsDigest)`)
}

func TestValidateRefusesBirthOnlyIdentityOnAnUpdate(t *testing.T) {
	refuses(t, []SlotFact{lit("authoredBy", "x")}, "t", KindUpdate,
		"facts: authoredBy is set when the block is added; an update may carry only contentHash, quotes, links, authored, spanFrom, spanTo, turnsDigest")
	if _, err := ValidateSlotFacts([]SlotFact{lit("quotes", "s#1")}, "t", KindUpdate); err != nil {
		t.Fatal(err)
	}
}

func TestValidateHoldsEachFactToExactlyOneTarget(t *testing.T) {
	hex := strings.Repeat("a", 64)
	both := SlotFact{Predicate: "authoredBy", Node: Str(hex), Literal: Str("x")}
	refuses(t, []SlotFact{both}, "t", KindAdd, "facts: authoredBy needs exactly one of node or literal")
	refuses(t, []SlotFact{{Predicate: "authoredBy"}}, "t", KindAdd, "facts: authoredBy needs exactly one of node or literal")
	refuses(t, []SlotFact{nodeFact("authorKind", hex)}, "t", KindAdd, "facts: authorKind takes a literal, not a node")
	refuses(t, []SlotFact{nodeFact("authoredBy", "not-hex")}, "t", KindAdd, "facts: authoredBy node must be a 64-hex token")
	refuses(t, []SlotFact{lit("authorKind", "")}, "t", KindAdd, "facts: authorKind literal is empty")
	got, err := ValidateSlotFacts([]SlotFact{nodeFact("authoredBy", hex)}, "t", KindAdd)
	noErr(t, err)
	eq(t, got, []SlotFact{nodeFact("authoredBy", hex)}, "a node fact")
}

func TestValidateRefusesARepeatOfASingleValuedPredicateButNotARepeatable(t *testing.T) {
	refuses(t, []SlotFact{lit("authorKind", "a"), lit("authorKind", "b")}, "t", KindAdd, "facts: authorKind appears more than once")
	got, err := ValidateSlotFacts([]SlotFact{lit("quotes", "s#1"), lit("quotes", "s#2")}, "t", KindAdd)
	noErr(t, err)
	eq(t, len(got), 2, "repeatable quotes")
}

func TestValidateHoldsDtypeToWrittenAtAndItsTwoValues(t *testing.T) {
	refuses(t, []SlotFact{{Predicate: "signedAs", Literal: Str("x"), Dtype: Str("instant")}}, "t", KindAdd, "facts: dtype applies only to writtenAt")
	refuses(t, []SlotFact{{Predicate: "writtenAt", Literal: Str("x"), Dtype: Str("epoch")}}, "t", KindAdd, "facts: writtenAt dtype must be instant or wallclock")
	got, err := ValidateSlotFacts([]SlotFact{lit("writtenAt", "2026-10-24T01:02:03Z")}, "t", KindAdd)
	noErr(t, err)
	eq(t, *got[0].Dtype, "instant", "the default dtype")
	got, err = ValidateSlotFacts([]SlotFact{{Predicate: "writtenAt", Literal: Str("2026-10-24 01:02:03"), Dtype: Str("wallclock")}}, "t", KindAdd)
	noErr(t, err)
	eq(t, *got[0].Dtype, "wallclock", "a given dtype")
}

func TestValidateQuotesAJSONQuoteNeedsTheFourMomentMembers(t *testing.T) {
	refuses(t, []SlotFact{lit("quotes", `{"seq":1}`)}, "t", KindAdd, "facts: a JSON quote needs session_uuid, seq, ts and sha (missing session_uuid)")
	refuses(t, []SlotFact{lit("quotes", `{"session_uuid":"u","seq":1,"ts":"x"}`)}, "t", KindAdd, "facts: a JSON quote needs session_uuid, seq, ts and sha (missing sha)")
	refuses(t, []SlotFact{lit("quotes", `{not json`)}, "t", KindAdd, "facts: quotes literal starts with { but is not JSON")
	mustCheck(t, "quotes", `{"session_uuid":"u","seq":3,"ts":"2026","sha":"abc"}`)
	mustCheck(t, "quotes", "sess#7")
}

func TestValidateContentHashIsComputedWhenNoneIsSentAndCheckedWhenSent(t *testing.T) {
	got, err := ValidateSlotFacts([]SlotFact{{Predicate: "contentHash"}}, "words", KindAdd)
	noErr(t, err)
	eq(t, got, []SlotFact{lit("contentHash", TextHash("words"))}, "computed")
	upper := strings.ToUpper(TextHash("words"))
	got, err = ValidateSlotFacts([]SlotFact{lit("contentHash", upper)}, "words", KindAdd)
	noErr(t, err)
	eq(t, got, []SlotFact{lit("contentHash", TextHash("words"))}, "a sent hash is normalised to lower case")
	zero := strings.Repeat("0", 64)
	refuses(t, []SlotFact{lit("contentHash", zero)}, "x", KindAdd,
		"facts: contentHash "+zero+" does not match the text (sha256 "+TextHash("x")+"); nothing written")
}

func TestTextHashIsSha256OfTheUTF8Text(t *testing.T) {
	eq(t, TextHash(""), "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", "the empty hash")
}

func edge(predicate, value string, domain ...string) chaosdial.NodeEdge {
	d := chaosdial.DomainScalar
	if len(domain) > 0 {
		d = domain[0]
	}
	return chaosdial.NodeEdge{Predicate: predicate, Value: value, IsNode: d == chaosdial.DomainNode, Domain: d}
}

func removed(ops []chaosdial.Op) []string {
	out := []string{}
	for _, o := range ops {
		out = append(out, o["predicate"].(string)+"="+o["to_literal"].(string))
	}
	return sorted(out)
}

func TestRetractSpanOpsIsEmptyWhenTheUpdateCarriesNoWindowBound(t *testing.T) {
	held := []chaosdial.NodeEdge{edge("spanFrom", "0"), edge("spanTo", "9"), edge("turnsDigest", "aaaaaaaaaaaaaaaa"), edge("quotes", "q")}
	eq(t, RetractSpanOps("s", held, nil), []chaosdial.Op{}, "no facts")
	eq(t, RetractSpanOps("s", held, []SlotFact{lit("quotes", "q2")}), []chaosdial.Op{}, "a non-span fact")
	eq(t, RetractSpanOps("s", held, []SlotFact{lit("turnsDigest", "bbbbbbbbbbbbbbbb")}), []chaosdial.Op{}, "a digest alone")
}

func TestRetractSpanOpsAnewBoundRetractsItsHeldValueAndTheDigest(t *testing.T) {
	held := []chaosdial.NodeEdge{edge("spanFrom", "0"), edge("spanTo", "9"), edge("turnsDigest", "aaaaaaaaaaaaaaaa"), edge("quotes", "q")}
	eq(t, removed(RetractSpanOps("s", held, []SlotFact{lit("spanFrom", "5")})), []string{"spanFrom=0", "turnsDigest=aaaaaaaaaaaaaaaa"}, "spanFrom")
	eq(t, removed(RetractSpanOps("s", held, []SlotFact{lit("spanTo", "5")})), []string{"spanTo=9", "turnsDigest=aaaaaaaaaaaaaaaa"}, "spanTo")
	for _, r := range removed(RetractSpanOps("s", held, []SlotFact{lit("spanFrom", "5"), lit("quotes", "q2")})) {
		if r == "quotes=q" {
			t.Fatal("a non-span predicate was retracted")
		}
	}
}

func TestRetractSpanOpsLeavesAValueCarriedAgainInPlace(t *testing.T) {
	held := []chaosdial.NodeEdge{edge("spanFrom", "0"), edge("spanTo", "9"), edge("turnsDigest", "aaaaaaaaaaaaaaaa")}
	eq(t, removed(RetractSpanOps("s", held, []SlotFact{lit("spanFrom", "0"), lit("spanTo", "5")})), []string{"spanTo=9", "turnsDigest=aaaaaaaaaaaaaaaa"}, "ops")
}

func TestRetractSpanOpsRetractsOnlyScalarEdgesAndTargetsTheSlot(t *testing.T) {
	eq(t, RetractSpanOps("s", []chaosdial.NodeEdge{edge("spanFrom", "0", chaosdial.DomainNode), edge("spanFrom", "1", chaosdial.DomainBlob)}, []SlotFact{lit("spanFrom", "5")}), []chaosdial.Op{}, "non-scalar")
	ops := RetractSpanOps("slot-1", []chaosdial.NodeEdge{edge("spanTo", "9")}, []SlotFact{lit("spanTo", "5")})
	eq(t, ops, []chaosdial.Op{chaosdial.OpRemove("slot-1", "spanTo", chaosdial.Literal("9"), "")}, "ops")
}

func TestHeldSpanFactsKeepsCarriedSpanFactsAlreadyHeldAsSent(t *testing.T) {
	facts := []SlotFact{lit("spanFrom", "0"), lit("spanTo", "5")}
	eq(t, HeldSpanFacts([]chaosdial.NodeEdge{edge("spanFrom", "0"), edge("spanTo", "9")}, facts), []SlotFact{lit("spanFrom", "0")}, "held")
	eq(t, HeldSpanFacts([]chaosdial.NodeEdge{edge("spanFrom", "0", chaosdial.DomainNode), edge("spanTo", "9", chaosdial.DomainBlob)}, []SlotFact{lit("spanFrom", "0"), lit("spanTo", "9")}), []SlotFact{}, "non-scalar")
	eq(t, HeldSpanFacts([]chaosdial.NodeEdge{edge("quotes", "q")}, []SlotFact{lit("quotes", "q")}), []SlotFact{}, "non-span")
}

func TestRetractContentHashOpsPinsEachToItsGraph(t *testing.T) {
	edges := []chaosdial.PlacedEdge{
		{Predicate: "contentHash", Domain: chaosdial.DomainScalar, Value: "h1", Graph: "g"},
		{Predicate: "contentHash", Domain: chaosdial.DomainScalar, Value: "h2"},
		{Predicate: "contentHash", Domain: chaosdial.DomainNode, Value: "n"},
		{Predicate: "links", Domain: chaosdial.DomainScalar, Value: "l"},
	}
	eq(t, RetractContentHashOps("s", edges), []chaosdial.Op{
		chaosdial.OpRemove("s", "contentHash", chaosdial.Literal("h1"), "g"),
		chaosdial.OpRemove("s", "contentHash", chaosdial.Literal("h2"), ""),
	}, "ops")
}

func TestSlotFactOpsBuildNodeLiteralAndTypedTargets(t *testing.T) {
	hex := strings.Repeat("b", 64)
	got := SlotFactOps("b:a0", []SlotFact{
		nodeFact("authoredBy", hex),
		lit("signedAs", "Scotty36"),
		{Predicate: "writtenAt", Literal: Str("2026-10-24T01:02:03Z"), Dtype: Str("instant")},
		{Predicate: "contentHash"},
	})
	eq(t, got, []chaosdial.Op{
		chaosdial.OpAdd("b:a0", "authoredBy", chaosdial.Node(hex)),
		chaosdial.OpAdd("b:a0", "signedAs", chaosdial.Literal("Scotty36")),
		chaosdial.OpAdd("b:a0", "writtenAt", chaosdial.TypedLiteral("2026-10-24T01:02:03Z", "instant")),
		chaosdial.OpAdd("b:a0", "contentHash", chaosdial.Literal("")),
	}, "ops")
}

func TestFactsFromEdgesAnswersAllowListedFactsInAllowListThenValueOrder(t *testing.T) {
	got := FactsFromEdges([]chaosdial.NodeEdge{
		edge("tree_position", "a0"),
		edge("links", "b.md"),
		edge("authorKind", "ai"),
		edge("links", "a.md"),
		edge("authoredBy", strings.Repeat("c", 64), chaosdial.DomainNode),
		edge("quotes", "5", chaosdial.DomainBlob),
	})
	eq(t, got, []BlockFact{
		{Predicate: "authoredBy", Form: "node", Value: strings.Repeat("c", 64)},
		{Predicate: "links", Form: "literal", Value: "a.md"},
		{Predicate: "links", Form: "literal", Value: "b.md"},
		{Predicate: "authorKind", Form: "literal", Value: "ai"},
	}, "facts")
}

func TestFactsFromQuadsResolvesScalarsAndTakesAnUnresolvedObjectForANode(t *testing.T) {
	node := strings.Repeat("d", 64)
	rows := []chaosdial.QuadRow{
		{S: "s1", P: chaosdial.ScopeHash("authorKind"), O: chaosdial.ScopeHash("ai")},
		{S: "s1", P: chaosdial.ScopeHash("authoredBy"), O: node},
		{S: "s1", P: chaosdial.ScopeHash("tree_position"), O: chaosdial.ScopeHash("a0")},
		{S: "s1", P: chaosdial.ScopeHash("quotes"), O: "blob:5"},
	}
	got := FactsFromQuads(rows, map[string]string{chaosdial.ScopeHash("ai"): "ai"})
	eq(t, got, map[string][]BlockFact{"s1": {
		{Predicate: "authoredBy", Form: "node", Value: node},
		{Predicate: "authorKind", Form: "literal", Value: "ai"},
	}}, "facts")
	eq(t, FactScalarHashes(rows), []string{chaosdial.ScopeHash("ai"), node}, "scalar hashes")
}

func TestAFactWithoutALiteralReadsAsEmptyAndErrorsSpellTheirMessage(t *testing.T) {
	eq(t, len(HeldSpanFacts([]chaosdial.NodeEdge{edge("spanFrom", "")}, []SlotFact{{Predicate: "spanFrom"}})), 1, "an unvalidated span fact")
	eq(t, (&SlotFactError{Msg: "m"}).Error(), "m", "SlotFactError")
	eq(t, (&MoveBlocksError{Code: CodeBadArgs, Msg: "n"}).Error(), "n", "MoveBlocksError")
}
