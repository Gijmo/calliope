package bus

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"golang.org/x/crypto/blake2b"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/stellar-core-go/kafkatopics"
)

// What a note row says about itself on the consciousness topic.
const (
	// ConsciousnessTopic is the contract's consciousness topic.
	ConsciousnessTopic = kafkatopics.TopicConsciousness
	// SourceStar is the producing star.
	SourceStar = "calliope"
	// NotesSourceTable is eros's slice for note rows: the table from_calliope_note
	// wrote.
	NotesSourceTable = "calliope_notes"
	// SchemaType is the row's kind.
	SchemaType = "Note"
	// SchemaVersion is the contract schema version.
	SchemaVersion = "1.0.0"
	// ConsciousnessClientID is the client id this producer connects under.
	ConsciousnessClientID = "calliope-consciousness"
)

// MetadataKeys are the metadata keys this producer emits: the de facto
// vocabulary.
func MetadataKeys() []string {
	return []string{
		title, "date_sent", "source_path", "tags", "container", "revision",
		"author_kind", "created_at", "updated_at", "lifecycle", "schema_type",
	}
}

const mask63 = uint64(1)<<63 - 1

// NoteProjection is what the producer needs to know about one note: assembled
// from the container and the graph, never stored. An empty string field is
// absent.
type NoteProjection struct {
	Node       string
	Body       string
	Title      string
	SourcePath string
	Tags       []string
	Revision   *int
	// AuthorKind is human, star or session.
	AuthorKind string
	CreatedAt  string
	UpdatedAt  string
	// Lifecycle is active or archived.
	Lifecycle  string
	SchemaType string
}

// NotePublisher is what the server hangs off its write verbs. Retract is the
// other half: a suppressed or purged note leaves the index by a tombstone on its
// row's compaction key, which eros's consumer reaps, and a restore brings it
// back by an ordinary Publish. Neither fails: the answer is whether the broker
// took it.
type NotePublisher interface {
	Publish(ctx context.Context, projection NoteProjection) bool
	Retract(ctx context.Context, node string) bool
}

// StyxRef is the styx://<64-hex> constellation address eros keys the row on.
func StyxRef(node string) (string, error) {
	token := strings.ToLower(strings.TrimSpace(node))
	if !chaosdial.IsNodeToken(token) {
		return "", fmt.Errorf("%w: %s", errNotAChaosToken, node)
	}

	return "styx://" + token, nil
}

// RecordSourceID is eros's keys.record_source_id: blake2b with an 8-byte digest
// of the ref, masked to 63 bits.
func RecordSourceID(ref string) int64 {
	h, _ := blake2b.New(digestSize, nil)
	h.Write([]byte(ref))

	return int64(binary.BigEndian.Uint64(h.Sum(nil)) & mask63)
}

// NoteEvent is the event for one note. A key the note has nothing for is absent.
func NoteEvent(noteProjection NoteProjection, now time.Time) (kafkatopics.ConsciousnessEvent, error) {
	ref, err := StyxRef(noteProjection.Node)
	if err != nil {
		return kafkatopics.ConsciousnessEvent{}, err
	}
	metadata := map[string]any{}
	if noteProjection.Title != "" {
		metadata[title] = noteProjection.Title
	}
	metadata["date_sent"] = now.UTC().Format("2006-01-02T15:04:05.000Z")
	if noteProjection.UpdatedAt != "" {
		metadata["date_sent"] = noteProjection.UpdatedAt
	}
	if noteProjection.SourcePath != "" {
		metadata["source_path"] = noteProjection.SourcePath
	}
	if len(noteProjection.Tags) > 0 {
		metadata["tags"] = slices.Compact(slices.Sorted(slices.Values(noteProjection.Tags)))
	}
	metadata["container"] = strings.TrimPrefix(ref, "styx://")
	if noteProjection.Revision != nil {
		metadata["revision"] = *noteProjection.Revision
	}
	for key, value := range map[string]string{
		"author_kind": noteProjection.AuthorKind, "created_at": noteProjection.CreatedAt,
		"updated_at": noteProjection.UpdatedAt, "lifecycle": noteProjection.Lifecycle,
		"schema_type": noteProjection.SchemaType,
	} {
		if value != "" {
			metadata[key] = value
		}
	}

	return kafkatopics.ConsciousnessEvent{
		SchemaVersion: SchemaVersion,
		SourceStar:    SourceStar,
		SourceTable:   NotesSourceTable,
		SourceID:      int(RecordSourceID(ref)),
		Content:       noteProjection.Body,
		SchemaType:    SchemaType,
		Metadata:      metadata,
		SourceRef:     &ref,
	}, nil
}

// NoteKey is the compaction key of node's row, calliope_notes:<source_id>: the
// key any event about that note carries, so a tombstone on it forgets exactly the
// row a publish wrote.
func NoteKey(node string) (string, error) {
	ref, err := StyxRef(node)
	if err != nil {
		return "", err
	}

	return NotesSourceTable + ":" + strconv.FormatInt(RecordSourceID(ref), 10), nil
}

// Escalates is the 1-2-5 series (1, 2, 5, 10, 20, 50, ...): the failure counts
// worth a warning.
func Escalates(total int64) bool {
	unit := int64(1)
	for unit*10 <= total {
		unit *= 10
	}

	return total == unit || total == 2*unit || total == 5*unit
}

// ConsciousnessPublisher publishes note rows to the consciousness topic.
type ConsciousnessPublisher struct {
	producer  Producer
	now       func() time.Time
	record    func(topic string, v any) (*kgo.Record, error)
	tombstone func(topic, key string) (*kgo.Record, error)

	log                          *slog.Logger
	published, retracted, failed atomic.Int64
}

// NewConsciousnessPublisher is a publisher over producer; now is its clock (nil
// is the wall clock).
func NewConsciousnessPublisher(producer Producer, now func() time.Time) *ConsciousnessPublisher {
	if now == nil {
		now = time.Now
	}

	return &ConsciousnessPublisher{
		producer:  producer,
		now:       now,
		log:       slog.Default(),
		record:    kafkatopics.Record,
		tombstone: kafkatopics.Tombstone,
	}
}

// Metrics are the heartbeat metrics: always present, so the absence of a writer
// (a nil publisher) is a value.
func (p *ConsciousnessPublisher) Metrics() map[string]int64 {
	if p == nil {
		return map[string]int64{
			"calliope_consciousness_published_total":      0,
			"calliope_consciousness_retracted_total":      0,
			"calliope_consciousness_publish_failed_total": 0,
			"calliope_consciousness_publisher_wired":      0,
		}
	}

	return map[string]int64{
		"calliope_consciousness_published_total":      p.published.Load(),
		"calliope_consciousness_retracted_total":      p.retracted.Load(),
		"calliope_consciousness_publish_failed_total": p.failed.Load(),
		"calliope_consciousness_publisher_wired":      1,
	}
}

// Publish publishes one note and reports whether the broker took it. The
// contract fills its schema defaults and validates the event before a byte is
// handed to the producer: a refusal there is handled exactly like a broker
// fault, counted and logged, never crashing the star.
func (p *ConsciousnessPublisher) Publish(ctx context.Context, projection NoteProjection) bool {
	event, err := NoteEvent(projection, p.now())
	if err != nil {
		p.fail(projection.Node, err)

		return false
	}
	record, err := p.record(ConsciousnessTopic, &event)
	if err != nil {
		p.fail(projection.Node, err)

		return false
	}
	err = p.producer.Produce(ctx, record)
	if err != nil {
		p.fail(projection.Node, err)

		return false
	}
	p.published.Add(1)

	return true
}

// Retract tombstones one note's row and reports whether the broker took it. A
// tombstone for a row eros never held reaps nothing, so it is safe to repeat (an
// already-suppressed note is retracted again, which heals a row a pre-tombstone
// suppress left behind).
func (p *ConsciousnessPublisher) Retract(ctx context.Context, node string) bool {
	key, err := NoteKey(node)
	if err == nil {
		var record *kgo.Record
		record, err = p.tombstone(ConsciousnessTopic, key)
		if err == nil {
			err = p.producer.Produce(ctx, record)
		}
	}
	if err != nil {
		p.fail(node, err)

		return false
	}
	p.retracted.Add(1)

	return true
}

func (p *ConsciousnessPublisher) fail(node string, err error) {
	n := p.failed.Add(1)
	if !Escalates(n) {
		return
	}
	p.log.Warn("calliope-consciousness: a note did NOT reach the index; the index is behind",
		"node", node[:min(nodeLogWidth, len(node))], "reason", err, "failed_since_start", n)
}

// Bootstrap is the trimmed KAFKA_BOOTSTRAP, or "" when publishing is off: an
// explicit CALLIOPE_CONSCIOUSNESS_EMIT=0, or nothing (or only blank) in
// KAFKA_BOOTSTRAP.
func Bootstrap(getenv func(string) string) string {
	if getenv("CALLIOPE_CONSCIOUSNESS_EMIT") == "0" {
		return ""
	}

	return strings.TrimSpace(getenv(kafkaBootstrap))
}

// EmitEnabled is whether publishing is on: whenever the fleet hands this process
// a broker, and only an explicit CALLIOPE_CONSCIOUSNESS_EMIT=0 turns it off.
func EmitEnabled(getenv func(string) string) bool { return Bootstrap(getenv) != "" }

// ErrPublishingOff is what MakeConsciousnessPublisher answers when publishing is
// switched off: no publisher, and not a fault.
var ErrPublishingOff = errors.New("calliope-consciousness: publishing is off")

// MakeConsciousnessPublisher is the boot-time factory: a publisher when enabled,
// else ErrPublishingOff, and a log line either way, so the absence of a writer is never quiet.
func MakeConsciousnessPublisher(
	getenv func(string) string,
	open func(bootstrap, clientID string) (Producer, error),
	log *slog.Logger,
) (*ConsciousnessPublisher, error) {
	bootstrap := Bootstrap(getenv)
	if bootstrap == "" {
		reason := "KAFKA_BOOTSTRAP is unset"
		if getenv("CALLIOPE_CONSCIOUSNESS_EMIT") == "0" {
			reason = "CALLIOPE_CONSCIOUSNESS_EMIT=0"
		}
		log.Warn(
			"calliope-consciousness: NOT publishing note events; notes written by this process will not reach the index",
			"reason",
			reason,
		)

		return nil, ErrPublishingOff
	}
	producer, err := open(bootstrap, ConsciousnessClientID)
	if err != nil {
		return nil, err
	}
	log.Info("calliope-consciousness: publishing note events", "topic", ConsciousnessTopic, "bootstrap", bootstrap)
	publisher := NewConsciousnessPublisher(producer, nil)
	publisher.log = log

	return publisher, nil
}

const (
	digestSize   = 8
	nodeLogWidth = 16
)
