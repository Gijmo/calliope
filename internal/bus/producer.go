package bus

import (
	"context"
	"fmt"
	"sync"

	"github.com/twmb/franz-go/pkg/kgo"

	"git.notusmi.com/rob/stellar-core-go/kgolog"
)

// Producer sends records: one call is one batch, and a failed call sent
// nothing the caller may rely on.
type Producer interface {
	Produce(ctx context.Context, records ...*kgo.Record) error
}

// MemoryProducer is the in-memory Producer: it keeps every record in the order
// sent, or fails every call with Err.
type MemoryProducer struct {
	mu sync.Mutex
	// Err, when set, fails every Produce and keeps nothing.
	Err     error
	records []*kgo.Record
}

// Produce implements Producer.
func (p *MemoryProducer) Produce(_ context.Context, records ...*kgo.Record) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Err != nil {
		return p.Err
	}
	p.records = append(p.records, records...)

	return nil
}

// Records is every record sent so far, in order.
func (p *MemoryProducer) Records() []*kgo.Record {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]*kgo.Record(nil), p.records...)
}

// Reset forgets the records sent so far.
func (p *MemoryProducer) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.records = nil
}

// syncClient is the half of *kgo.Client the Kafka producer drives.
type syncClient interface {
	ProduceSync(ctx context.Context, rs ...*kgo.Record) kgo.ProduceResults
	Close()
}

// KafkaProducer is the franz-go Producer: records ride uncompressed, acked by
// every in-sync replica, and a topic the broker lacks is never created from
// here (topic provisioning belongs to the bus's own declaration).
type KafkaProducer struct{ client syncClient }

// NewKafkaProducer is a producer on bootstrap under clientID. Nothing is
// dialled until the first batch; a failed batch fails that call and the next
// one dials again.
func NewKafkaProducer(bootstrap, clientID string) (*KafkaProducer, error) {
	client, err := kgo.NewClient(
		kgo.SeedBrokers(bootstrap),
		kgo.ClientID(clientID),
		kgo.ProducerBatchCompression(kgo.NoCompression()),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgolog.Opt(clientID),
	)
	if err != nil {
		return nil, fmt.Errorf("bus: kafka client for %s: %w", clientID, err)
	}

	return &KafkaProducer{client: client}, nil
}

// Produce implements Producer.
func (p *KafkaProducer) Produce(ctx context.Context, records ...*kgo.Record) error {
	err := p.client.ProduceSync(ctx, records...).FirstErr()
	if err != nil {
		return fmt.Errorf("produce: %w", err)
	}

	return nil
}

// Close ends the client.
func (p *KafkaProducer) Close() { p.client.Close() }
