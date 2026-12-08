package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"git.notusmi.com/rob/aiws-lib/resilience/retry"
	"git.notusmi.com/rob/calliope/internal/instant"
	"git.notusmi.com/rob/stellar-core-go/kafkatopics"
	"git.notusmi.com/rob/stellar-core-go/kgolog"
)

const (
	// TelemetryTopic is the A15 writing-telemetry topic: the contract's own
	// constant, never a literal.
	TelemetryTopic = kafkatopics.TopicAglaiaWritingDeltas
	// ConsumerGroup is the one register per star: the group id makes two
	// replicas of this star share the topic's partitions rather than each fold
	// every record. It does not decide where a redeploy starts: offsets are never
	// committed, so every boot starts from the latest record.
	ConsumerGroup = "calliope-focus-register"
	// FocusClientID is the focus consumer's client id.
	FocusClientID = "calliope-focus"
	// FocusSessionTimeout and FocusRebalanceTimeout are the session timing the
	// consumer declares: the values the fleet has run on.
	FocusSessionTimeout = 30 * time.Second
	// FocusRebalanceTimeout is the rebalance timeout the focus consumer declares, 60 seconds.
	FocusRebalanceTimeout = 60 * time.Second
	// FocusRetryDelay is how long a failed or ended subscription waits before the
	// next attempt: long enough not to hammer a broker that is down, short enough
	// that a redeploy's refused join costs at most one extra interval of live
	// focus.
	FocusRetryDelay = 15 * time.Second
	// DefaultBootstrap is Redpanda's internal listener on the pantheon net.
	DefaultBootstrap = "redpanda:29092"
	// isoMillis is JavaScript's toISOString spelling of an instant.
	isoMillis = "2006-01-02T15:04:05.000Z"
)

// BodyPointer is the focus-pointer payload: capture-time-resolved coordinates,
// a byte-compatible mirror of theia's BodyPointer. Unknown kinds are not
// pointers.
type BodyPointer struct {
	Kind string `json:"kind"`
	// Node is the note/node the pointer addresses.
	Node string `json:"node"`
	// Section is the stable section (block) placement id inside the node's body.
	Section string `json:"section"`
	// OffsetFrom and OffsetTo are the UTF-16 code-unit offset range into the
	// section's plain text.
	OffsetFrom int `json:"offset_from"`
	OffsetTo   int `json:"offset_to"`
	// Text is the excerpt as resolved at capture: the drift witness.
	Text string `json:"text"`
	// TS is the ISO-8601 UTC capture moment, as the editor spelled it.
	TS string `json:"ts"`
}

// UnmarshalJSON reads a pointer under offset_from and offset_to or under the
// offsetFrom and offsetTo spellings the editor still produces; the snake_case
// key wins when both are present.
func (p *BodyPointer) UnmarshalJSON(raw []byte) error {
	var keys map[string]json.RawMessage
	err := json.Unmarshal(raw, &keys)
	if err != nil {
		return fmt.Errorf("decoding a body pointer: %w", err)
	}
	type plain BodyPointer
	err = json.Unmarshal(raw, (*plain)(p))
	if err != nil {
		return fmt.Errorf("decoding a body pointer: %w", err)
	}
	for _, legacy := range []struct {
		camel, snake string
		into         *int
	}{
		{"offsetFrom", "offset_from", &p.OffsetFrom},
		{"offsetTo", "offset_to", &p.OffsetTo},
	} {
		value, has := keys[legacy.camel]
		if _, snake := keys[legacy.snake]; !has || snake {
			continue
		}
		err = json.Unmarshal(value, legacy.into)
		if err != nil {
			return fmt.Errorf("decoding a body pointer's %s: %w", legacy.camel, err)
		}
	}

	return nil
}

// FocusEntry is what the register holds: the pointer and when this star
// received it.
type FocusEntry struct {
	Pointer    BodyPointer `json:"pointer"`
	ReceivedAt string      `json:"received_at"`
}

// PinEntry is one deliberate pin: a FocusEntry with its editor-minted id.
type PinEntry struct {
	FocusEntry

	PinID string `json:"pin_id"`
}

// FocusRegister is the last-write-wins focus slot and the pin list.
// Process-global by design: one slot is coherent under last-write-wins and a
// window key can widen it later.
type FocusRegister struct {
	mu      sync.Mutex
	current *FocusEntry
	pins    []PinEntry
}

// Set folds a newer pointer in: last write wins.
func (r *FocusRegister) Set(pointer BodyPointer, receivedAt string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.current = &FocusEntry{Pointer: pointer, ReceivedAt: receivedAt}
}

// Current is the current focus, or nil when none has ever arrived. It never
// mutates.
func (r *FocusRegister) Current() *FocusEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == nil {
		return nil
	}
	entry := *r.current

	return &entry
}

// ClearFocus retires the ambient slot (opting out of live focus). Pins,
// deliberate intent, are untouched.
func (r *FocusRegister) ClearFocus() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.current = nil
}

// Pin appends a pin. The wire is at-least-once, so a pinID seen before is a
// redelivery: the pin exists once, at its original position.
func (r *FocusRegister) Pin(pinID string, pointer BodyPointer, receivedAt string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.ContainsFunc(r.pins, func(p PinEntry) bool { return p.PinID == pinID }) {
		return
	}
	r.pins = append(r.pins, PinEntry{PinID: pinID, Pointer: pointer, ReceivedAt: receivedAt})
}

// Unpin removes one pin by id and reports whether it existed.
func (r *FocusRegister) Unpin(pinID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	before := len(r.pins)
	r.pins = slices.DeleteFunc(r.pins, func(p PinEntry) bool { return p.PinID == pinID })

	return len(r.pins) != before
}

// Pins is the pins in arrival order: a fresh slice each read.
func (r *FocusRegister) Pins() []PinEntry {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]PinEntry{}, r.pins...)
}

// writingDelta is the part of a telemetry event the fold reads, with the pointer
// as the editor spelled it (the contract's own type would re-render its ts).
type writingDelta struct {
	Type    string       `json:"type"`
	PinID   *string      `json:"pin_id"`
	Pointer *BodyPointer `json:"pointer"`
}

// UnmarshalJSON reads the pin id under pin_id or the pinId spelling the editor
// still produces; the snake_case key wins when both are present.
func (d *writingDelta) UnmarshalJSON(raw []byte) error {
	var keys map[string]json.RawMessage
	err := json.Unmarshal(raw, &keys)
	if err != nil {
		return fmt.Errorf("decoding a writing delta: %w", err)
	}
	type plain writingDelta
	err = json.Unmarshal(raw, (*plain)(d))
	if err != nil {
		return fmt.Errorf("decoding a writing delta: %w", err)
	}
	value, has := keys["pinId"]
	if _, snake := keys["pin_id"]; !has || snake {
		return nil
	}
	err = json.Unmarshal(value, &d.PinID)
	if err != nil {
		return fmt.Errorf("decoding a writing delta's pinId: %w", err)
	}

	return nil
}

func (d writingDelta) usable() bool {
	return d.Pointer != nil && d.Pointer.Kind == "body" && instant.IsDateTime(d.Pointer.TS)
}

// HandleTelemetryMessage folds one topic message into the register. The
// message passes the contract's decode first; one that breaks it, or is not
// JSON, or is empty (a tombstone), folds nothing. now is the received-at clock
// (nil is the wall clock).
func HandleTelemetryMessage(register *FocusRegister, raw []byte, now func() time.Time) {
	event, ok := decodeTelemetry(raw)
	if !ok {
		return
	}
	if now == nil {
		now = time.Now
	}
	receivedAt := now().UTC().Format(isoMillis)
	switch {
	case event.Type == selectionChange && event.usable():
		register.Set(*event.Pointer, receivedAt)
	case event.pins():
		register.Pin(*event.PinID, *event.Pointer, receivedAt)
	case event.Type == "pointer-live-clear":
		register.ClearFocus()
	}
}

func decodeTelemetry(raw []byte) (writingDelta, bool) {
	var event writingDelta
	if len(raw) == 0 {
		return event, false
	}
	err := json.Unmarshal(raw, &event)
	if err != nil {
		return event, false
	}
	_, err = kafkatopics.Decode(TelemetryTopic, raw)

	return event, err == nil
}

func (d writingDelta) pins() bool {
	return d.Type == pointerPin && d.PinID != nil && *d.PinID != "" && d.usable()
}

// ResolveBootstrap is the broker bootstrap exactly as the heartbeat resolves it.
func ResolveBootstrap(getenv func(string) string) string {
	if raw := strings.TrimSpace(getenv(kafkaBootstrap)); raw != "" {
		return raw
	}

	return DefaultBootstrap
}

// FocusStream is the records of one subscription.
type FocusStream interface {
	// Next is the next record's value: nil for a null value (a tombstone, which
	// the fold skips). io.EOF ends the stream; any other error is a fault.
	Next(ctx context.Context) ([]byte, error)
	// Close leaves the group; it must precede nothing else.
	Close()
}

// Subscribe opens a consumer and subscribes it to the telemetry topic, one per
// attempt.
type Subscribe func(ctx context.Context) (FocusStream, error)

// FocusConsumer is a running consumer.
type FocusConsumer struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Stop ends the consumer and waits for it to release what it opened.
func (c *FocusConsumer) Stop() {
	c.cancel()
	<-c.done
}

// FocusOptions are StartFocusConsumer's seams.
type FocusOptions struct {
	// Bootstrap is the broker; empty resolves from the environment.
	Bootstrap string
	// Subscribe opens one subscription per attempt; nil is the Kafka one on
	// Bootstrap.
	Subscribe Subscribe
	// Now is the received-at clock; nil is the wall clock.
	Now func() time.Time
	// Clock supplies the waits between attempts; nil is the real clock.
	Clock retry.Clock
	// RetryDelay is the wait between attempts; zero is FocusRetryDelay.
	RetryDelay time.Duration
	// Getenv reads the environment; required when Bootstrap is empty.
	Getenv func(string) string
	// Log carries the consumer's lines; nil is the default logger.
	Log *slog.Logger
}

var errStreamEnded = errors.New("stream ended")

func (opts FocusOptions) resolved() (string, Subscribe, time.Duration, *slog.Logger) {
	bootstrap := opts.Bootstrap
	if bootstrap == "" {
		bootstrap = ResolveBootstrap(opts.Getenv)
	}
	subscribe := opts.Subscribe
	if subscribe == nil {
		subscribe = KafkaSubscribe(bootstrap)
	}
	delay := opts.RetryDelay
	if delay == 0 {
		delay = FocusRetryDelay
	}
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}

	return bootstrap, subscribe, delay, log
}

// StartFocusConsumer starts the register's consumer: from the latest record,
// and for the life of the process. A subscription that cannot be opened, or a
// stream that ends or dies, is logged and retried after the retry delay with a
// fresh consumer each time, so a redeploy (where the outgoing pod holds the
// group until its session expires) never loses the register for good.
func StartFocusConsumer(parent context.Context, register *FocusRegister, opts FocusOptions) *FocusConsumer {
	bootstrap, subscribe, delay, log := opts.resolved()
	ctx, cancel := context.WithCancel(parent)
	consumer := &FocusConsumer{cancel: cancel, done: make(chan struct{})}

	attempt := func(ctx context.Context) error {
		stream, err := subscribe(ctx)
		if err != nil {
			return err
		}
		defer stream.Close()
		log.Info("calliope-focus: consuming", "topic", TelemetryTopic, "bootstrap", bootstrap)
		for {
			value, err := stream.Next(ctx)
			if errors.Is(err, io.EOF) {
				return errStreamEnded
			}
			if err != nil {
				return fmt.Errorf("bus.FocusStream.Next: %w", err)
			}
			HandleTelemetryMessage(register, value, opts.Now)
		}
	}
	policy := retry.Policy{
		MaxAttempts: math.MaxInt,
		Classify:    func(error) retry.Class { return retry.Delayed },
		Delay:       func(int, error) time.Duration { return delay },
		Clock:       opts.Clock,
		OnFailure: func(_ int, err error, _ bool) {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, errStreamEnded) {
				log.Warn("calliope-focus: stream ended; reconnecting", "retry_in", delay)

				return
			}
			log.Warn("calliope-focus: consumer unavailable; serving without live focus", "retry_in", delay, "err", err)
		},
	}
	go func() {
		defer close(consumer.done)
		_ = retry.Do(ctx, policy, attempt)
	}()

	return consumer
}

// fetcher is the half of *kgo.Client the Kafka stream drives.
type fetcher interface {
	PollRecords(ctx context.Context, maxPollRecords int) kgo.Fetches
	Close()
}

type kafkaStream struct {
	client  fetcher
	pending []*kgo.Record
}

// Next implements FocusStream.
func (s *kafkaStream) Next(ctx context.Context) ([]byte, error) {
	for len(s.pending) == 0 {
		fetches := s.client.PollRecords(ctx, pollBatch)
		if fetches.IsClientClosed() {
			return nil, io.EOF
		}
		if errs := fetches.Errors(); len(errs) > 0 {
			return nil, fmt.Errorf("%s/%d: %w", errs[0].Topic, errs[0].Partition, errs[0].Err)
		}
		fetches.EachRecord(func(r *kgo.Record) { s.pending = append(s.pending, r) })
	}
	record := s.pending[0]
	s.pending = s.pending[1:]

	return record.Value, nil
}

// Close implements FocusStream.
func (s *kafkaStream) Close() { s.client.Close() }

// focusOpts are the consumer options this package declares, stated here rather
// than inherited from the client: the group, from the latest record on every
// boot (a register wants now, not history: replaying a stale focus after a
// redeploy would put an old pointer in front of every session), no committed
// offsets, and the session timing the fleet has run on.
func focusOpts(bootstrap string) []kgo.Opt {
	return []kgo.Opt{
		kgo.SeedBrokers(bootstrap),
		kgo.ClientID(FocusClientID),
		kgo.ConsumerGroup(ConsumerGroup),
		kgo.ConsumeTopics(TelemetryTopic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtEnd()),
		kgo.DisableAutoCommit(),
		kgo.SessionTimeout(FocusSessionTimeout),
		kgo.RebalanceTimeout(FocusRebalanceTimeout),
		kgolog.Opt(FocusClientID),
	}
}

// KafkaSubscribe is the Subscribe on a Kafka consumer group at bootstrap.
// Nothing is dialled until the first poll.
func KafkaSubscribe(bootstrap string) Subscribe {
	return func(context.Context) (FocusStream, error) {
		client, err := kgo.NewClient(focusOpts(bootstrap)...)
		if err != nil {
			return nil, fmt.Errorf("kgo.NewClient: %w", err)
		}

		return &kafkaStream{client: client}, nil
	}
}

const pollBatch = 100
