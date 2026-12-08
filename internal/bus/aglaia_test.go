package bus

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"testing"
)

func telemetryEvent(t *testing.T, over map[string]any) json.RawMessage {
	t.Helper()
	entries := map[string]any{
		"v":         1,
		testType:    testDocChange,
		"ts":        "2026-09-16T00:00:00.000Z",
		testNodeid:  "n1",
		testEventid: "e1",
	}
	maps.Copy(entries, over)

	return mustJSON(t, entries)
}

func TestReadTagSeed(t *testing.T) {
	t.Parallel()
	seed, refusal := ReadTagSeed(env(map[string]string{TagSeedEnv: " a=red:star \n"}))
	if refusal != nil || seed.TagStyles != "a=red:star" {
		t.Fatalf("seed = %+v, refusal = %v", seed, refusal)
	}
	for _, vars := range []map[string]string{{}, {TagSeedEnv: "  "}} {
		_, refusal := ReadTagSeed(env(vars))
		if refusal == nil || refusal.Code != "not_found" || !strings.Contains(refusal.Detail, TagSeedEnv) {
			t.Errorf("refusal = %v, want not_found", refusal)
		}
		if refusal.Error() != "not_found: "+refusal.Detail {
			t.Errorf("Error() = %q", refusal.Error())
		}
	}
}

func TestTelemetryRecordsKeyOnNodeIDThenEventID(t *testing.T) {
	t.Parallel()
	records, err := TelemetryRecords([]json.RawMessage{
		telemetryEvent(t, nil),
		telemetryEvent(t, map[string]any{testNodeid: ""}),
	})
	if err != nil || len(records) != 2 {
		t.Fatalf("records = %v, err = %v", records, err)
	}
	if records[0].Topic != TelemetryTopic || string(records[0].Key) != "n1" {
		t.Errorf("first = %s %s", records[0].Topic, records[0].Key)
	}
	if string(records[1].Key) != "e1" {
		t.Errorf("second key = %q, want e1", records[1].Key)
	}
	var value map[string]any
	err = json.Unmarshal(records[0].Value, &value)
	if err != nil || value[testNodeid] != "n1" {
		t.Errorf("value = %s, err = %v", records[0].Value, err)
	}
}

func TestTelemetryRecordsRelayAnUnshippedType(t *testing.T) {
	t.Parallel()
	records, err := TelemetryRecords([]json.RawMessage{telemetryEvent(t, map[string]any{testType: "future-kind"})})
	if err != nil || len(records) != 1 {
		t.Fatalf("records = %v, err = %v", records, err)
	}
}

func TestTelemetryRecordsRefuseABrokenEvent(t *testing.T) {
	t.Parallel()
	_, err := TelemetryRecords([]json.RawMessage{telemetryEvent(t, nil), json.RawMessage(`{"v":1,"type":"doc-change"}`)})
	if err == nil {
		t.Fatal("a broken event was accepted")
	}
}

func TestIngestBatchSendsTheWholeBatchInOneCall(t *testing.T) {
	t.Parallel()
	producer := &MemoryProducer{}
	events := mustJSON(t, []json.RawMessage{telemetryEvent(t, nil), telemetryEvent(t, map[string]any{testEventid: "e2"})})
	answer, refusal := IngestBatch(bg(), producer, events)
	if refusal != nil || answer.Accepted != 2 || answer.Topic != TelemetryTopic {
		t.Fatalf("answer = %+v, refusal = %v", answer, refusal)
	}
	if got := len(producer.Records()); got != 2 {
		t.Fatalf("records = %d, want 2", got)
	}
}

func TestIngestBatchRefusesBadArgsBeforeTheBrokerIsAsked(t *testing.T) {
	t.Parallel()
	down := &MemoryProducer{Err: errBoom}
	broken := mustJSON(t, []json.RawMessage{telemetryEvent(t, nil), json.RawMessage(`{"v":1,"type":"doc-change"}`)})
	oversize := make([]json.RawMessage, MaxBatch+1)
	for i := range oversize {
		oversize[i] = telemetryEvent(t, map[string]any{testEventid: strconv.Itoa(i)})
	}
	cases := map[string]json.RawMessage{
		"broken":    broken,
		"empty":     json.RawMessage(`[]`),
		"not array": json.RawMessage(`"x"`),
		"absent":    nil,
		"oversize":  mustJSON(t, oversize),
	}
	for name, events := range cases {
		_, refusal := IngestBatch(bg(), down, events)
		if refusal == nil || refusal.Code != badArgs {
			t.Errorf("%s: refusal = %v, want bad_args", name, refusal)
		}
	}
	if len(down.Records()) != 0 {
		t.Fatal("a refused batch reached the producer")
	}
	_, refusal := IngestBatch(bg(), down, cases["oversize"])
	if !strings.Contains(refusal.Detail, "exceeds 500") {
		t.Errorf("detail = %q", refusal.Detail)
	}
	_, refusal = IngestBatch(bg(), down, broken)
	if !strings.Contains(refusal.Detail, "event breaks "+TelemetryTopic) {
		t.Errorf("detail = %q", refusal.Detail)
	}
}

func TestIngestBatchAnswersABrokerFaultAsBackendUnavailable(t *testing.T) {
	t.Parallel()
	down := &MemoryProducer{Err: errBoom}
	_, refusal := IngestBatch(bg(), down, mustJSON(t, []json.RawMessage{telemetryEvent(t, nil)}))
	if refusal == nil || refusal.Code != "backend_unavailable" || !strings.Contains(refusal.Detail, "broker down") {
		t.Fatalf("refusal = %v", refusal)
	}
}

const testType = "type"

const testDocChange = "doc-change"

const testNodeid = "nodeId"

const testEventid = "eventId"
