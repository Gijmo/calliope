package bus

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func telemetryEvent(t *testing.T, over map[string]any) json.RawMessage {
	t.Helper()
	m := map[string]any{"v": 1, "type": "doc-change", "ts": "2026-09-16T00:00:00.000Z", "nodeId": "n1", "eventId": "e1"}
	for k, v := range over {
		m[k] = v
	}
	return mustJSON(t, m)
}

func TestReadTagSeed(t *testing.T) {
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
	records, err := TelemetryRecords([]json.RawMessage{
		telemetryEvent(t, nil),
		telemetryEvent(t, map[string]any{"nodeId": ""}),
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
	if err := json.Unmarshal(records[0].Value, &value); err != nil || value["nodeId"] != "n1" {
		t.Errorf("value = %s, err = %v", records[0].Value, err)
	}
}

func TestTelemetryRecordsRelayAnUnshippedType(t *testing.T) {
	records, err := TelemetryRecords([]json.RawMessage{telemetryEvent(t, map[string]any{"type": "future-kind"})})
	if err != nil || len(records) != 1 {
		t.Fatalf("records = %v, err = %v", records, err)
	}
}

func TestTelemetryRecordsRefuseABrokenEvent(t *testing.T) {
	if _, err := TelemetryRecords([]json.RawMessage{telemetryEvent(t, nil), json.RawMessage(`{"v":1,"type":"doc-change"}`)}); err == nil {
		t.Fatal("a broken event was accepted")
	}
}

func TestIngestBatchSendsTheWholeBatchInOneCall(t *testing.T) {
	producer := &MemoryProducer{}
	events := mustJSON(t, []json.RawMessage{telemetryEvent(t, nil), telemetryEvent(t, map[string]any{"eventId": "e2"})})
	answer, refusal := IngestBatch(bg, producer, events)
	if refusal != nil || answer.Accepted != 2 || answer.Topic != TelemetryTopic {
		t.Fatalf("answer = %+v, refusal = %v", answer, refusal)
	}
	if got := len(producer.Records()); got != 2 {
		t.Fatalf("records = %d, want 2", got)
	}
}

func TestIngestBatchRefusesBadArgsBeforeTheBrokerIsAsked(t *testing.T) {
	down := &MemoryProducer{Err: errBoom}
	broken := mustJSON(t, []json.RawMessage{telemetryEvent(t, nil), json.RawMessage(`{"v":1,"type":"doc-change"}`)})
	oversize := make([]json.RawMessage, MaxBatch+1)
	for i := range oversize {
		oversize[i] = telemetryEvent(t, map[string]any{"eventId": fmt.Sprint(i)})
	}
	cases := map[string]json.RawMessage{
		"broken":    broken,
		"empty":     json.RawMessage(`[]`),
		"not array": json.RawMessage(`"x"`),
		"absent":    nil,
		"oversize":  mustJSON(t, oversize),
	}
	for name, events := range cases {
		_, refusal := IngestBatch(bg, down, events)
		if refusal == nil || refusal.Code != "bad_args" {
			t.Errorf("%s: refusal = %v, want bad_args", name, refusal)
		}
	}
	if len(down.Records()) != 0 {
		t.Fatal("a refused batch reached the producer")
	}
	_, refusal := IngestBatch(bg, down, cases["oversize"])
	if !strings.Contains(refusal.Detail, "exceeds 500") {
		t.Errorf("detail = %q", refusal.Detail)
	}
	_, refusal = IngestBatch(bg, down, broken)
	if !strings.Contains(refusal.Detail, "event breaks "+TelemetryTopic) {
		t.Errorf("detail = %q", refusal.Detail)
	}
}

func TestIngestBatchAnswersABrokerFaultAsBackendUnavailable(t *testing.T) {
	down := &MemoryProducer{Err: errBoom}
	_, refusal := IngestBatch(bg, down, mustJSON(t, []json.RawMessage{telemetryEvent(t, nil)}))
	if refusal == nil || refusal.Code != "backend_unavailable" || !strings.Contains(refusal.Detail, "broker down") {
		t.Fatalf("refusal = %v", refusal)
	}
}
