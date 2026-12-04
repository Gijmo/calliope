package bus

import (
	"context"
	"testing"

	"github.com/twmb/franz-go/pkg/kgo"
)

func TestMemoryProducerKeepsRecordsInOrder(t *testing.T) {
	p := &MemoryProducer{}
	a, b, c := &kgo.Record{Topic: "a"}, &kgo.Record{Topic: "b"}, &kgo.Record{Topic: "c"}
	if err := p.Produce(bg, a, b); err != nil {
		t.Fatal(err)
	}
	if err := p.Produce(bg, c); err != nil {
		t.Fatal(err)
	}
	got := p.Records()
	if len(got) != 3 || got[0] != a || got[1] != b || got[2] != c {
		t.Fatalf("records = %v", got)
	}
	p.Reset()
	if len(p.Records()) != 0 {
		t.Fatal("Reset kept records")
	}
}

func TestMemoryProducerFailsEveryCallWithErr(t *testing.T) {
	p := &MemoryProducer{Err: errBoom}
	if err := p.Produce(bg, &kgo.Record{Topic: "a"}); err != errBoom {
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
	client := &stubClient{}
	p := &KafkaProducer{client: client}
	rec := &kgo.Record{Topic: "t"}
	if err := p.Produce(bg, rec); err != nil || len(client.sent) != 1 || client.sent[0] != rec {
		t.Fatalf("Produce = %v, sent %v", err, client.sent)
	}
	client.results = kgo.ProduceResults{{Err: errBoom}}
	if err := p.Produce(bg, rec); err != errBoom {
		t.Fatalf("Produce error = %v, want errBoom", err)
	}
	p.Close()
	if client.closed != 1 {
		t.Fatalf("closed = %d, want 1", client.closed)
	}
}

func TestNewKafkaProducerDialsNothingUntilTheFirstBatch(t *testing.T) {
	p, err := NewKafkaProducer("127.0.0.1:1", "calliope-test")
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
}

func TestNewKafkaProducerRefusesABadBootstrap(t *testing.T) {
	if _, err := NewKafkaProducer("[bad", "calliope-test"); err == nil {
		t.Fatal("NewKafkaProducer([bad) error = nil")
	}
}
