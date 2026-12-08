package bus

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/twmb/franz-go/pkg/kgo"

	"git.notusmi.com/rob/stellar-core-go/kafkatopics"
)

const (
	// TagSeedEnv is the env key the ExternalSecret-backed Secret is mounted
	// under.
	TagSeedEnv = "AGLAIA_TAG_SEED"
	// MaxBatch bounds a batch so a runaway client cannot wedge the star.
	MaxBatch = 500
	// TelemetryClientID is the telemetry producer's client id.
	TelemetryClientID = "calliope-telemetry"
)

// AglaiaRefusalError is a refusal as this package builds it (the verbs put it on the
// wire).
type AglaiaRefusalError struct {
	// Code is not_found, bad_args or backend_unavailable.
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

func (r *AglaiaRefusalError) Error() string { return r.Code + ": " + r.Detail }

// TagSeed is the tag seed answer.
type TagSeed struct {
	TagStyles string `json:"tag_styles"`
}

// ReadTagSeed is the seed, or a not_found refusal when none is configured.
func ReadTagSeed(getenv func(string) string) (TagSeed, *AglaiaRefusalError) {
	seed := strings.TrimSpace(getenv(TagSeedEnv))
	if seed == "" {
		return TagSeed{}, &AglaiaRefusalError{Code: "not_found", Detail: fmt.Sprintf(
			"no tag seed configured (%s is unset)",
			TagSeedEnv,
		)}
	}

	return TagSeed{TagStyles: seed}, nil
}

// TelemetryRecords builds the contract's records for a batch, the pure half. It
// fails on the first event that breaks the contract, having sent nothing. type
// stays an open string in the decoder, so a theia variant this fleet has not
// shipped yet relays through untouched.
func TelemetryRecords(events []json.RawMessage) ([]*kgo.Record, error) {
	records := make([]*kgo.Record, 0, len(events))
	for _, raw := range events {
		decoded, err := kafkatopics.Decode(TelemetryTopic, raw)
		var record *kgo.Record
		if err == nil {
			record, err = kafkatopics.Record(TelemetryTopic, decoded)
		}
		if err != nil {
			return nil, fmt.Errorf("%w", err)
		}
		record.Value = withSpelledTS(record.Value, raw)
		event, ok := decoded.(*kafkatopics.WritingDeltaEvent)
		if ok && record.Key == nil {
			key := event.NodeID
			if key == "" {
				key = event.EventID
			}
			record.Key = []byte(key)
		}
		records = append(records, record)
	}

	return records, nil
}

// withSpelledTS is value with the event's ts as the editor spelled it: the
// contract renders an instant its own way, and the topic's readers have always
// been handed the spelling theia minted. A value or an event it cannot read
// stays as it was.
func withSpelledTS(value, raw []byte) []byte {
	return spellTS(value, raw, json.Marshal)
}

func spellTS(value, raw []byte, marshal func(any) ([]byte, error)) []byte {
	var sent struct {
		TS json.RawMessage `json:"ts"`
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &sent) != nil || len(sent.TS) == 0 || json.Unmarshal(value, &fields) != nil {
		return value
	}
	fields["ts"] = sent.TS
	out, err := marshal(fields)
	if err != nil {
		return value
	}

	return out
}

// IngestAnswer is what an accepted batch answers.
type IngestAnswer struct {
	Accepted int    `json:"accepted"`
	Topic    string `json:"topic"`
}

// IngestBatch validates and produces one batch. The records are built before the
// send, so a contract refusal never depends on whether the broker is reachable
// (the same bad batch must not answer drop one day and replay the next). events
// is the raw events array.
func IngestBatch(ctx context.Context, producer Producer, events json.RawMessage) (IngestAnswer, *AglaiaRefusalError) {
	var batch []json.RawMessage
	err := json.Unmarshal(events, &batch)
	if err != nil || len(batch) == 0 {
		return IngestAnswer{}, &AglaiaRefusalError{Code: badArgs, Detail: "expected a non-empty events array"}
	}
	if len(batch) > MaxBatch {
		return IngestAnswer{}, &AglaiaRefusalError{Code: badArgs, Detail: fmt.Sprintf("batch exceeds %d events", MaxBatch)}
	}
	records, err := TelemetryRecords(batch)
	if err != nil {
		return IngestAnswer{}, &AglaiaRefusalError{Code: badArgs, Detail: fmt.Sprintf(
			"event breaks %s: %s",
			TelemetryTopic,
			strings.TrimPrefix(err.Error(), "kafkatopics: decode "+TelemetryTopic+": "),
		)}
	}
	err = producer.Produce(ctx, records...)
	if err != nil {
		return IngestAnswer{}, &AglaiaRefusalError{
			Code:   "backend_unavailable",
			Detail: "broker unavailable, keep the batch and replay: " + err.Error(),
		}
	}

	return IngestAnswer{Accepted: len(records), Topic: TelemetryTopic}, nil
}
