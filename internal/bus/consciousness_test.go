package bus

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"github.com/twmb/franz-go/pkg/kgo"

	"git.notusmi.com/rob/stellar-core-go/kafkatopics"
)

func fullNote() NoteProjection {
	return NoteProjection{
		Node:       nodeAB(),
		Body:       "# Idea\n\nfirst",
		Title:      "Idea",
		SourcePath: "Brain Soup/Idea.md",
		Tags:       []string{"beta", testAlpha, testAlpha},
		Revision:   new(3),
		AuthorKind: "human",
		CreatedAt:  "2026-09-01T00:00:00Z",
		UpdatedAt:  test20260904t0000,
		Lifecycle:  "active",
		SchemaType: testNote,
	}
}

func TestRecordSourceIDMatchesEros(t *testing.T) {
	t.Parallel()
	for node, want := range map[string]int64{
		strings.Repeat("ab", 32):              3541846425442797356,
		strings.Repeat("cd", 32):              2341581022270581932,
		strings.Repeat("0123456789abcdef", 4): 7442564788381397842,
	} {
		ref, err := StyxRef(node)
		if err != nil {
			t.Fatalf("StyxRef(%s): %v", node, err)
		}
		if got := RecordSourceID(ref); got != want {
			t.Errorf("RecordSourceID(%s) = %d, want %d", ref, got, want)
		}
	}
}

func TestStyxRefRefusesANonToken(t *testing.T) {
	t.Parallel()
	_, err := StyxRef("not-a-token")
	if err == nil || !strings.Contains(err.Error(), "not a chaos token") {
		t.Fatalf("StyxRef(not-a-token) error = %v, want not a chaos token", err)
	}
	got, err := StyxRef(" AB" + strings.Repeat("ab", 31) + " ")
	if err != nil || got != "styx://"+nodeAB() {
		t.Fatalf("StyxRef(spaced upper) = %q, %v; want styx://%s", got, err, nodeAB())
	}
}

func TestNoteEventCarriesEveryDocumentedKey(t *testing.T) {
	t.Parallel()
	event, err := NoteEvent(fullNote(), fixedAt())
	asserts.NoErr(t, err)
	if event.SourceStar != "calliope" || event.SourceTable != "calliope_notes" || event.SchemaType != testNote ||
		event.SchemaVersion != "1.0.0" || event.Content != "# Idea\n\nfirst" {
		t.Errorf("event envelope = %+v", event)
	}
	if event.SourceRef == nil || *event.SourceRef != "styx://"+nodeAB() {
		t.Errorf("SourceRef = %v, want styx://%s", event.SourceRef, nodeAB())
	}
	if event.SourceID != 3541846425442797356 {
		t.Errorf("SourceID = %d", event.SourceID)
	}
}

func TestNoteEventCarriesEveryDocumentedMetadataKey(t *testing.T) {
	t.Parallel()
	event, err := NoteEvent(fullNote(), fixedAt())
	asserts.NoErr(t, err)
	want := map[string]any{
		title: "Idea", "date_sent": test20260904t0000, "source_path": "Brain Soup/Idea.md",
		"tags": []string{testAlpha, "beta"}, "container": nodeAB(), "revision": 3, "author_kind": "human",
		"created_at": "2026-09-01T00:00:00Z", "updated_at": test20260904t0000, "lifecycle": "active",
		"schema_type": testNote,
	}
	if !reflect.DeepEqual(event.Metadata, want) {
		t.Errorf("metadata = %v, want %v", event.Metadata, want)
	}
	for key := range event.Metadata {
		if !slices.Contains(MetadataKeys(), key) {
			t.Errorf("metadata key %q is not in MetadataKeys", key)
		}
	}
}

func TestNoteEventLeavesAbsentKeysAbsent(t *testing.T) {
	t.Parallel()
	for name, p := range map[string]NoteProjection{
		"none":  {Node: nodeAB(), Body: testProse, Tags: []string{}},
		"blank": {Node: nodeAB(), Body: testProse, Title: "", SourcePath: "", SchemaType: ""},
	} {
		event, err := NoteEvent(p, fixedAt())
		asserts.NoErr(t, err)
		want := map[string]any{"container": nodeAB(), "date_sent": "2026-09-05T21:00:00.000Z"}
		if !reflect.DeepEqual(event.Metadata, want) {
			t.Errorf("%s: metadata = %v, want %v", name, event.Metadata, want)
		}
	}
}

func TestNoteEventRefusesANonToken(t *testing.T) {
	t.Parallel()
	_, err := NoteEvent(NoteProjection{Node: "nope", Body: "x"}, fixedAt())
	if err == nil {
		t.Fatal("NoteEvent(nope) error = nil")
	}
}

func TestNoteKeyIsTheRowsCompactionKey(t *testing.T) {
	t.Parallel()
	key, err := NoteKey(nodeAB())
	if err != nil || key != testCalliopeNotes3541846425442797356 {
		t.Fatalf("NoteKey = %q, %v", key, err)
	}
	_, err = NoteKey("not-a-token")
	if err == nil {
		t.Fatal("NoteKey(not-a-token) error = nil")
	}
	event, _ := NoteEvent(fullNote(), fixedAt())
	rec, err := kafkatopics.Record(ConsciousnessTopic, &event)
	asserts.NoErr(t, err)
	if string(rec.Key) != key {
		t.Errorf("record key = %q, want %q", rec.Key, key)
	}
}

func TestTheWireWritesTheIDAsAnIntegerLiteral(t *testing.T) {
	t.Parallel()
	event, _ := NoteEvent(fullNote(), fixedAt())
	rec, err := kafkatopics.Record(ConsciousnessTopic, &event)
	asserts.NoErr(t, err)
	if !strings.Contains(string(rec.Value), `"source_id":3541846425442797356`) {
		t.Errorf("value = %s, want the id as an integer literal", rec.Value)
	}
	decoded, err := kafkatopics.Decode(ConsciousnessTopic, rec.Value)
	asserts.NoErr(t, err)
	back, _ := json.Marshal(decoded)
	sent, _ := json.Marshal(event)
	if string(back) != string(sent) {
		t.Errorf("decoded = %s, want %s", back, sent)
	}
}

func TestPublishKeysByTheRow(t *testing.T) {
	t.Parallel()
	producer := &MemoryProducer{}
	publisher := NewConsciousnessPublisher(producer, fixedAt)
	if !publisher.Publish(bg(), fullNote()) || !publisher.Publish(bg(), NoteProjection{Node: nodeAB(), Body: "changed"}) {
		t.Fatal("Publish answered false")
	}
	records := producer.Records()
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2", len(records))
	}
	event, _ := NoteEvent(fullNote(), fixedAt())
	want, _ := kafkatopics.Record(ConsciousnessTopic, &event)
	if records[0].Topic != ConsciousnessTopic || string(records[0].Key) != testCalliopeNotes3541846425442797356 ||
		string(records[0].Value) != string(want.Value) {
		t.Errorf("first record = %s %s %s", records[0].Topic, records[0].Key, records[0].Value)
	}
	wantMetrics := map[string]int64{
		"calliope_consciousness_published_total":      2,
		"calliope_consciousness_retracted_total":      0,
		"calliope_consciousness_publish_failed_total": 0,
		"calliope_consciousness_publisher_wired":      1,
	}
	if got := publisher.Metrics(); !reflect.DeepEqual(got, wantMetrics) {
		t.Errorf("metrics = %v, want %v", got, wantMetrics)
	}
}

func TestRetractTombstonesTheRowsKey(t *testing.T) {
	t.Parallel()
	producer := &MemoryProducer{}
	publisher := NewConsciousnessPublisher(producer, nil)
	if !publisher.Retract(bg(), nodeAB()) {
		t.Fatal("Retract answered false")
	}
	records := producer.Records()
	if len(records) != 1 || records[0].Topic != ConsciousnessTopic ||
		string(records[0].Key) != testCalliopeNotes3541846425442797356 || records[0].Value != nil {
		t.Fatalf("records = %+v, want one tombstone on the row's key", records)
	}
	got := publisher.Metrics()
	if got["calliope_consciousness_retracted_total"] != 1 || got["calliope_consciousness_publish_failed_total"] != 0 {
		t.Errorf("metrics = %v", got)
	}
}

func TestPublishWithTheWallClockDefault(t *testing.T) {
	t.Parallel()
	producer := &MemoryProducer{}
	publisher := NewConsciousnessPublisher(producer, nil)
	if !publisher.Publish(bg(), NoteProjection{Node: nodeAB(), Body: testProse}) {
		t.Fatal("Publish answered false")
	}
	if len(producer.Records()) != 1 || publisher.Metrics()["calliope_consciousness_publish_failed_total"] != 0 {
		t.Errorf("records = %d", len(producer.Records()))
	}
}

func TestFailuresAreCountedNeverThrown(t *testing.T) {
	t.Parallel()
	logger, buf := captureLogger()
	producer := &MemoryProducer{Err: errBoom}
	publisher := NewConsciousnessPublisher(producer, fixedAt)
	publisher.log = logger

	if publisher.Publish(bg(), fullNote()) {
		t.Fatal("Publish through a broken broker answered true")
	}
	log := buf.String()
	for _, want := range []string{"did NOT reach the index", "abababababababab", "broker down", "failed_since_start=1"} {
		if !strings.Contains(log, want) {
			t.Errorf("log %q lacks %q", log, want)
		}
	}
	if strings.Contains(log, nodeAB()) {
		t.Errorf("log carries the full token: %s", log)
	}
	if publisher.Retract(bg(), nodeAB()) {
		t.Fatal("Retract through a broken broker answered true")
	}
	publisher.Publish(bg(), fullNote())
	if got := publisher.Metrics()["calliope_consciousness_publish_failed_total"]; got != 3 {
		t.Errorf("failed = %d, want 3", got)
	}
	if got := strings.Count(buf.String(), "level=WARN"); got != 2 {
		t.Errorf("warnings = %d, want 2 (the 1-2-5 series)", got)
	}
}

func TestABadTokenIsACompileFailureWithItsOwnReason(t *testing.T) {
	t.Parallel()
	logger, buf := captureLogger()
	producer := &MemoryProducer{}
	publisher := NewConsciousnessPublisher(producer, nil)
	publisher.log = logger
	if publisher.Publish(bg(), NoteProjection{Node: "nope", Body: "x"}) || publisher.Retract(bg(), "not-a-token") {
		t.Fatal("a bad token answered true")
	}
	if len(producer.Records()) != 0 {
		t.Errorf("records = %d, want 0", len(producer.Records()))
	}
	if got := publisher.Metrics()["calliope_consciousness_publish_failed_total"]; got != 2 {
		t.Errorf("failed = %d, want 2", got)
	}
	if !strings.Contains(buf.String(), "not a chaos token: nope") {
		t.Errorf("log = %s", buf)
	}
}

func TestAContractRefusalIsHandledLikeABrokerFault(t *testing.T) {
	t.Parallel()
	producer := &MemoryProducer{}
	publisher := NewConsciousnessPublisher(producer, nil)
	publisher.record = func(string, any) (*kgo.Record, error) { return nil, errSchemaRefusal }
	publisher.tombstone = func(string, string) (*kgo.Record, error) { return nil, errNotCompacted }
	if publisher.Publish(bg(), fullNote()) || publisher.Retract(bg(), nodeAB()) {
		t.Fatal("a refused record answered true")
	}
	if len(producer.Records()) != 0 || publisher.Metrics()["calliope_consciousness_publish_failed_total"] != 2 {
		t.Errorf("records = %d, metrics = %v", len(producer.Records()), publisher.Metrics())
	}
}

func TestEscalatesOnThe125Series(t *testing.T) {
	t.Parallel()
	if Escalates(0) {
		t.Error("Escalates(0) = true")
	}
	loud := []int64{}
	for n := int64(1); n <= 100; n++ {
		if Escalates(n) {
			loud = append(loud, n)
		}
	}
	if want := []int64{1, 2, 5, 10, 20, 50, 100}; !slices.Equal(loud, want) {
		t.Errorf("loud = %v, want %v", loud, want)
	}
}

func TestEmitIsOnWhenTheFleetHandsABroker(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		vars map[string]string
		want bool
	}{
		{"unset", map[string]string{}, false},
		{"broker", map[string]string{kafkaBootstrap: testRedpanda29092}, true},
		{"explicit off", map[string]string{kafkaBootstrap: testRedpanda29092, "CALLIOPE_CONSCIOUSNESS_EMIT": "0"}, false},
		{"blank", map[string]string{kafkaBootstrap: "   "}, false},
	}
	for _, c := range cases {
		if got := EmitEnabled(env(c.vars)); got != c.want {
			t.Errorf("%s: EmitEnabled = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestNoPublisherNoWiredMetric(t *testing.T) {
	t.Parallel()
	if got := (*ConsciousnessPublisher)(nil).Metrics()["calliope_consciousness_publisher_wired"]; got != 0 {
		t.Errorf("wired = %d, want 0", got)
	}
}

func TestMakeConsciousnessPublisher(t *testing.T) {
	t.Parallel()
	var opened []string
	open := func(bootstrap, clientID string) (Producer, error) {
		opened = append(opened, bootstrap+"|"+clientID)

		return &MemoryProducer{}, nil
	}

	for name, client := range map[string]struct {
		vars map[string]string
		want string
	}{
		"unset": {map[string]string{}, "KAFKA_BOOTSTRAP is unset"},
		"off": {
			map[string]string{kafkaBootstrap: testRedpanda29092, "CALLIOPE_CONSCIOUSNESS_EMIT": "0"},
			"CALLIOPE_CONSCIOUSNESS_EMIT=0",
		},
	} {
		logger, buf := captureLogger()
		publisher, err := MakeConsciousnessPublisher(env(client.vars), open, logger)
		if publisher != nil || !errors.Is(err, ErrPublishingOff) {
			t.Errorf("%s: publisher = %v, err = %v; want nil, ErrPublishingOff", name, publisher, err)
		}
		if !strings.Contains(buf.String(), client.want) {
			t.Errorf("%s: log %q lacks %q", name, buf, client.want)
		}
	}
	if len(opened) != 0 {
		t.Fatalf("opened = %v, want none", opened)
	}
}

func TestMakeConsciousnessPublisherOpensTheProducerOnTheTrimmedBootstrap(t *testing.T) {
	t.Parallel()
	var opened []string
	open := func(bootstrap, clientID string) (Producer, error) {
		opened = append(opened, bootstrap+"|"+clientID)

		return &MemoryProducer{}, nil
	}
	logger, buf := captureLogger()
	publisher, err := MakeConsciousnessPublisher(env(map[string]string{kafkaBootstrap: " redpanda:29092 "}), open, logger)
	if err != nil || publisher == nil {
		t.Fatalf("publisher = %v, err = %v", publisher, err)
	}
	if !slices.Equal(opened, []string{"redpanda:29092|calliope-consciousness"}) {
		t.Errorf("opened = %v", opened)
	}
	if publisher.Metrics()["calliope_consciousness_publisher_wired"] != 1 ||
		!strings.Contains(buf.String(), "bootstrap=redpanda:29092") {
		t.Errorf("wired/log = %v / %s", publisher.Metrics(), buf)
	}

	_, err = MakeConsciousnessPublisher(env(map[string]string{
		kafkaBootstrap: "b:1",
	}), func(string, string) (Producer, error) {
		return nil, errBoom
	}, logger)
	if !errors.Is(err, errBoom) {
		t.Errorf("open failure = %v, want errBoom", err)
	}
}

const testAlpha = "alpha"

const test20260904t0000 = "2026-09-04T00:00:00Z"

const testNote = "Note"

const testProse = "prose"

const testCalliopeNotes3541846425442797356 = "calliope_notes:3541846425442797356"

const testRedpanda29092 = "redpanda:29092"

var errSchemaRefusal = errors.New("schema refusal")

var errNotCompacted = errors.New("not compacted")
