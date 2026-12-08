package bus

import (
	"context"
	"errors"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"github.com/twmb/franz-go/pkg/kgo"
)

func TestMemoryProducerKeepsRecordsInOrder(t *testing.T) {
	t.Parallel()
	memoryProducer := &MemoryProducer{}
	record, buf, client := &kgo.Record{Topic: "a"}, &kgo.Record{Topic: "b"}, &kgo.Record{Topic: "c"}
	err := memoryProducer.Produce(bg(), record, buf)
	asserts.NoErr(t, err)
	err = memoryProducer.Produce(bg(), client)
	asserts.NoErr(t, err)
	got := memoryProducer.Records()
	if len(got) != 3 || got[0] != record || got[1] != buf || got[2] != client {
		t.Fatalf("records = %v", got)
	}
	memoryProducer.Reset()
	if len(memoryProducer.Records()) != 0 {
		t.Fatal("Reset kept records")
	}
}

func TestMemoryProducerFailsEveryCallWithErr(t *testing.T) {
	t.Parallel()
	p := &MemoryProducer{Err: errBoom}
	err := p.Produce(bg(), &kgo.Record{Topic: "a"})
	if !errors.Is(err, errBoom) {
		t.Fatalf("Produce error = %v, want errBoom", err)
	}
	if len(p.Records()) != 0 {
		t.Fatal("a failed call kept records")
	}
}

type stubClient struct {
	results kgo.ProduceResults
	sent    []*kgo.Record
	closed  int
}

func (c *stubClient) ProduceSync(_ context.Context, rs ...*kgo.Record) kgo.ProduceResults {
	c.sent = append(c.sent, rs...)

	return c.results
}

func (c *stubClient) Close() { c.closed++ }

func TestKafkaProducerReportsTheFirstError(t *testing.T) {
	t.Parallel()
	client := &stubClient{}
	kafkaProducer := &KafkaProducer{client: client}
	rec := &kgo.Record{Topic: "t"}
	err := kafkaProducer.Produce(bg(), rec)
	if err != nil || len(client.sent) != 1 || client.sent[0] != rec {
		t.Fatalf("Produce = %v, sent %v", err, client.sent)
	}
	client.results = kgo.ProduceResults{{Err: errBoom}}
	err = kafkaProducer.Produce(bg(), rec)
	if !errors.Is(err, errBoom) {
		t.Fatalf("Produce error = %v, want errBoom", err)
	}
	kafkaProducer.Close()
	if client.closed != 1 {
		t.Fatalf("closed = %d, want 1", client.closed)
	}
}

func TestNewKafkaProducerDialsNothingUntilTheFirstBatch(t *testing.T) {
	t.Parallel()
	p, err := NewKafkaProducer("127.0.0.1:1", "calliope-test")
	asserts.NoErr(t, err)
	p.Close()
}

func TestNewKafkaProducerRefusesABadBootstrap(t *testing.T) {
	t.Parallel()
	_, err := NewKafkaProducer("[bad", "calliope-test")
	if err == nil {
		t.Fatal("NewKafkaProducer([bad) error = nil")
	}
}
