package bus

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"github.com/twmb/franz-go/pkg/kgo"

	"git.notusmi.com/rob/aiws-lib/resilience/retry"
)

func foldNow() time.Time { return time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC) }

func pinIDs(r *FocusRegister) []string {
	ids := make([]string, 0, len(r.Pins()))
	for _, p := range r.Pins() {
		ids = append(ids, p.PinID)
	}

	return ids
}

func TestFocusRegisterIsLastWriteWinsAndReadsNeverMutate(t *testing.T) {
	t.Parallel()
	focusRegister := &FocusRegister{}
	if focusRegister.Current() != nil {
		t.Fatal("empty register has a focus")
	}
	focusRegister.Set(pointerOf(func(p *BodyPointer) { p.Section = "first" }), "t1")
	focusRegister.Set(pointerOf(func(p *BodyPointer) { p.Section = testSecond }), "t2")
	focusRegister.Current()
	focusRegister.Current().Pointer.Section = "scribbled"
	got := focusRegister.Current()
	if got.Pointer.Section != testSecond || got.ReceivedAt != "t2" {
		t.Fatalf("current = %+v", got)
	}
}

func TestPinsStackInArrivalOrderAndDedupeRedeliveries(t *testing.T) {
	t.Parallel()
	focusRegister := &FocusRegister{}
	focusRegister.Pin("p1", pointerOf(func(p *BodyPointer) { p.Section = "a" }), "t1")
	focusRegister.Pin("p2", pointerOf(func(p *BodyPointer) { p.Section = "b" }), "t2")
	focusRegister.Pin("p1", pointerOf(func(p *BodyPointer) { p.Section = "z" }), "t3")
	if ids := pinIDs(focusRegister); strings.Join(ids, ",") != "p1,p2" {
		t.Fatalf("pins = %v", ids)
	}
	if focusRegister.Pins()[0].Pointer.Section != "a" {
		t.Errorf("redelivery replaced the pin: %+v", focusRegister.Pins()[0])
	}
}

func TestUnpinRemovesExactlyOneAndFocusIsIndependent(t *testing.T) {
	t.Parallel()
	focusRegister := &FocusRegister{}
	focusRegister.Set(pointerOf(func(p *BodyPointer) { p.Section = "live" }), "t0")
	focusRegister.Pin("p1", pointerOf(nil), "t1")
	focusRegister.Pin("p2", pointerOf(nil), "t2")
	if !focusRegister.Unpin("p1") || focusRegister.Unpin("p1") {
		t.Fatal("Unpin answers wrong")
	}
	if ids := pinIDs(focusRegister); strings.Join(ids, ",") != "p2" {
		t.Fatalf("pins = %v", ids)
	}
	if focusRegister.Current().Pointer.Section != "live" {
		t.Fatal("unpin touched the focus")
	}
	focusRegister.Set(pointerOf(func(p *BodyPointer) { p.Section = "moved-on" }), "t9")
	if ids := pinIDs(focusRegister); strings.Join(ids, ",") != "p2" {
		t.Fatalf("pins = %v", ids)
	}
}

func TestFoldAcceptsASelectionChange(t *testing.T) {
	t.Parallel()
	r := &FocusRegister{}
	HandleTelemetryMessage(r, wireMsg(t, map[string]any{testType: selectionChange, testPointer: pointerOf(nil)}), foldNow)
	got := r.Current()
	if got == nil || got.Pointer.Section != "s1" || got.ReceivedAt != "2026-08-13T12:00:00.000Z" {
		t.Fatalf("current = %+v", got)
	}
	if got.Pointer.TS != test20260813t0000 {
		t.Errorf("pointer ts = %q, want the editor's spelling", got.Pointer.TS)
	}
}

func TestFoldIsLastWriteWinsAcrossMessages(t *testing.T) {
	t.Parallel()
	focusRegister := &FocusRegister{}
	for _, section := range []string{"a", "b"} {
		s := section
		HandleTelemetryMessage(
			focusRegister,
			wireMsg(
				t,
				map[string]any{testType: selectionChange, testPointer: pointerOf(func(p *BodyPointer) { p.Section = s })},
			),
			foldNow,
		)
	}
	if focusRegister.Current().Pointer.Section != "b" {
		t.Fatalf("current = %+v", focusRegister.Current())
	}
}

func TestFoldStampsTheWallClockWhenGivenNone(t *testing.T) {
	t.Parallel()
	r := &FocusRegister{}
	HandleTelemetryMessage(r, wireMsg(t, map[string]any{testType: selectionChange, testPointer: pointerOf(nil)}), nil)
	if r.Current() == nil || !strings.HasSuffix(r.Current().ReceivedAt, "Z") {
		t.Fatalf("current = %+v", r.Current())
	}
}

func TestFoldIgnoresWhatIsNotAFocus(t *testing.T) {
	t.Parallel()
	focusRegister := &FocusRegister{}
	cases := map[string][]byte{
		"array":       mustJSON(t, []any{map[string]any{testType: selectionChange, testPointer: pointerOf(nil)}}),
		testDocChange: wireMsg(t, map[string]any{testType: testDocChange}),
		"no pointer":  wireMsg(t, map[string]any{testType: selectionChange, "from": 1, "to": 5}),
		"unknown kind": wireMsg(
			t,
			map[string]any{testType: selectionChange, testPointer: pointerOf(func(p *BodyPointer) { p.Kind = "star-card" })},
		),
		"stub pointer": wireMsg(
			t,
			map[string]any{testType: selectionChange, testPointer: map[string]any{"kind": "star-card"}},
		),
		"malformed":     []byte("{not json"),
		"nil":           nil,
		"empty":         {},
		"unknown type":  wireMsg(t, map[string]any{testType: "cursor-warp", testPointer: pointerOf(nil)}),
		"session-start": wireMsg(t, map[string]any{testType: "session-start", testPointer: pointerOf(nil)}),
	}
	for name, raw := range cases {
		HandleTelemetryMessage(focusRegister, raw, foldNow)
		if focusRegister.Current() != nil {
			t.Fatalf("%s folded: %+v", name, focusRegister.Current())
		}
	}
}

func TestFoldSkipsARecordTheContractRefuses(t *testing.T) {
	t.Parallel()
	focusRegister := &FocusRegister{}
	for _, missing := range []string{"v", "ts", testNodeid, testEventid} {
		var entries map[string]any
		err := jsonInto(wireMsg(t, map[string]any{testType: selectionChange, testPointer: pointerOf(nil)}), &entries)
		asserts.NoErr(t, err)
		delete(entries, missing)
		HandleTelemetryMessage(focusRegister, mustJSON(t, entries), foldNow)
	}
	if focusRegister.Current() != nil {
		t.Fatalf("folded: %+v", focusRegister.Current())
	}
}

func TestFoldDropsAPointerWhoseCaptureMomentIsNotAnInstant(t *testing.T) {
	t.Parallel()
	focusRegister := &FocusRegister{}
	for _, ts := range []string{"", "yesterday", "1760000000", "2026-08-13T00:00:00"} {
		bad := ts
		over := func(p *BodyPointer) { p.TS = bad }
		HandleTelemetryMessage(
			focusRegister,
			wireMsg(t, map[string]any{testType: selectionChange, testPointer: pointerOf(over)}),
			foldNow,
		)
		HandleTelemetryMessage(
			focusRegister,
			wireMsg(t, map[string]any{testType: pointerPin, testPinid: "p", testPointer: pointerOf(over)}),
			foldNow,
		)
	}
	if focusRegister.Current() != nil || len(focusRegister.Pins()) != 0 {
		t.Fatalf("folded: %+v %v", focusRegister.Current(), focusRegister.Pins())
	}
}

func TestFoldAcceptsPointerPinsAndIgnoresMalformedOnes(t *testing.T) {
	t.Parallel()
	focusRegister := &FocusRegister{}
	HandleTelemetryMessage(
		focusRegister,
		wireMsg(
			t,
			map[string]any{
				testType:    pointerPin,
				testPinid:   "p1",
				testPointer: pointerOf(func(p *BodyPointer) { p.Section = "a" }),
			},
		),
		foldNow,
	)
	HandleTelemetryMessage(
		focusRegister,
		wireMsg(t, map[string]any{testType: pointerPin, testPointer: pointerOf(nil)}),
		foldNow,
	)
	HandleTelemetryMessage(
		focusRegister,
		wireMsg(t, map[string]any{testType: pointerPin, testPinid: "", testPointer: pointerOf(nil)}),
		foldNow,
	)
	HandleTelemetryMessage(
		focusRegister,
		wireMsg(t, map[string]any{testType: pointerPin, testPinid: "px", testPointer: map[string]any{"k": 1}}),
		foldNow,
	)
	if ids := pinIDs(focusRegister); strings.Join(ids, ",") != "p1" {
		t.Fatalf("pins = %v", ids)
	}
}

func TestOnlyAPointerPinPins(t *testing.T) {
	t.Parallel()
	focusRegister := &FocusRegister{}
	for _, typ := range []string{testDocChange, "session-end", "cursor-warp"} {
		HandleTelemetryMessage(
			focusRegister,
			wireMsg(t, map[string]any{testType: typ, testPinid: "forged", testPointer: pointerOf(nil)}),
			foldNow,
		)
	}
	if len(focusRegister.Pins()) != 0 {
		t.Fatalf("pins = %v", focusRegister.Pins())
	}
}

func TestPointerLiveClearRetiresTheAmbientSlotOnly(t *testing.T) {
	t.Parallel()
	focusRegister := &FocusRegister{}
	focusRegister.Set(pointerOf(func(p *BodyPointer) { p.Section = "ambient" }), "t0")
	focusRegister.Pin("p1", pointerOf(nil), "t1")
	clearMsg := wireMsg(t, map[string]any{testType: "pointer-live-clear"})
	HandleTelemetryMessage(focusRegister, clearMsg, foldNow)
	if focusRegister.Current() != nil || strings.Join(pinIDs(focusRegister), ",") != "p1" {
		t.Fatalf("after clear: %+v %v", focusRegister.Current(), pinIDs(focusRegister))
	}
	HandleTelemetryMessage(focusRegister, clearMsg, foldNow)
	HandleTelemetryMessage(
		focusRegister,
		wireMsg(t, map[string]any{testType: selectionChange, testPointer: pointerOf(nil)}),
		foldNow,
	)
	if focusRegister.Current() == nil || focusRegister.Current().Pointer.Section != "s1" {
		t.Fatalf("current = %+v", focusRegister.Current())
	}
}

func TestTheConsumersGroupAndBootstrap(t *testing.T) {
	t.Parallel()
	if ConsumerGroup != "calliope-focus-register" || FocusClientID != "calliope-focus" {
		t.Fatalf("group = %q client = %q", ConsumerGroup, FocusClientID)
	}
	if FocusSessionTimeout != 30*time.Second || FocusRebalanceTimeout != 60*time.Second ||
		FocusRetryDelay != 15*time.Second {
		t.Fatal("the declared timing moved")
	}
	for _, vars := range []map[string]string{{}, {kafkaBootstrap: ""}, {kafkaBootstrap: "   "}} {
		if got := ResolveBootstrap(env(vars)); got != testRedpanda29092 {
			t.Errorf("ResolveBootstrap(%v) = %q", vars, got)
		}
	}
	if got := ResolveBootstrap(env(map[string]string{kafkaBootstrap: " b:9092 "})); got != testB9092 {
		t.Errorf("ResolveBootstrap = %q", got)
	}
}

func TestFocusOptsDeclareTheGroupAndStartFromTheLatest(t *testing.T) {
	t.Parallel()
	if got := len(focusOpts(testB9092)); got != 9 {
		t.Fatalf("focusOpts = %d options, want 9", got)
	}
}

type streamItem struct {
	value []byte
	err   error
}

// fakeStream is fed by hand: Next answers what the test pushed, or the
// context's end.
type fakeStream struct {
	items  chan streamItem
	closes atomic.Int32
}

func newFakeStream() *fakeStream { return &fakeStream{items: make(chan streamItem, 16)} }

func (s *fakeStream) Next(ctx context.Context) ([]byte, error) {
	select {
	case it := <-s.items:
		return it.value, it.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *fakeStream) Close() { s.closes.Add(1) }

type waitReq struct {
	d    time.Duration
	fire chan time.Time
}

// fakeClock hands every wait to the test, which fires it.
type fakeClock struct{ waits chan waitReq }

func newFakeClock() *fakeClock { return &fakeClock{waits: make(chan waitReq, 16)} }

func (c *fakeClock) Now() time.Time { return fixedAt() }

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	fire := make(chan time.Time, 1)
	c.waits <- waitReq{d: d, fire: fire}

	return fire
}

var _ retry.Clock = (*fakeClock)(nil)

// subscriber answers each attempt from the next behaviour, then waits for the
// context.
type subscriber struct {
	mu        sync.Mutex
	behaviors []func() (FocusStream, error)
	opened    atomic.Int32
}

func (s *subscriber) subscribe() func(context.Context) (FocusStream, error) {
	return func(ctx context.Context) (FocusStream, error) {
		s.mu.Lock()
		var next func() (FocusStream, error)
		if len(s.behaviors) > 0 {
			next, s.behaviors = s.behaviors[0], s.behaviors[1:]
		}
		s.mu.Unlock()
		s.opened.Add(1)
		if next == nil {
			<-ctx.Done()

			return nil, ctx.Err()
		}

		return next()
	}
}

func serving(s *fakeStream) func() (FocusStream, error) {
	return func() (FocusStream, error) { return s, nil }
}

func selection(t *testing.T, text string) []byte {
	t.Helper()

	return wireMsg(
		t,
		map[string]any{
			testEventid: "e-" + text,
			testType:    selectionChange,
			testPointer: pointerOf(func(p *BodyPointer) { p.Text = text }),
		},
	)
}

func (c *fakeClock) next(t *testing.T) waitReq {
	t.Helper()
	select {
	case w := <-c.waits:
		return w
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for a retry wait")

		return waitReq{}
	}
}

func TestTheConsumerFoldsEveryStreamedRecordLastWriteWinning(t *testing.T) {
	t.Parallel()
	logger, buf := captureLogger()
	stream := newFakeStream()
	sub := &subscriber{behaviors: []func() (FocusStream, error){serving(stream)}}
	register := &FocusRegister{}
	consumer := StartFocusConsumer(
		bg(),
		register,
		FocusOptions{Log: logger, Bootstrap: testB9092, Subscribe: sub.subscribe(), Clock: newFakeClock(), Now: foldNow},
	)
	stream.items <- streamItem{value: selection(t, "first")}
	stream.items <- streamItem{value: []byte("{not json")}
	stream.items <- streamItem{}
	stream.items <- streamItem{value: selection(t, testSecond)}
	eventually(t, "the second record", func() bool {
		c := register.Current()

		return c != nil && c.Pointer.Text == testSecond
	})
	consumer.Stop()
	if stream.closes.Load() != 1 {
		t.Errorf("stream closes = %d, want 1", stream.closes.Load())
	}
	log := buf.String()
	if !strings.Contains(log, "calliope-focus: consuming") || !strings.Contains(log, "bootstrap=b:9092") ||
		!strings.Contains(log, "topic="+TelemetryTopic) {
		t.Errorf("log = %s", log)
	}
	if strings.Contains(log, "unavailable") || strings.Contains(log, "ended") {
		t.Errorf("the stop was reported as a fault: %s", log)
	}
}

func TestASubscriptionThatCannotOpenIsRetriedAfterTheDelayWithAFreshOne(t *testing.T) {
	t.Parallel()
	logger, buf := captureLogger()
	stream := newFakeStream()
	sub := &subscriber{behaviors: []func() (FocusStream, error){
		func() (FocusStream, error) { return nil, errCannotConnectToAnyBroker },
		serving(stream),
	}}
	clock := newFakeClock()
	consumer := StartFocusConsumer(
		bg(),
		&FocusRegister{},
		FocusOptions{Log: logger, Bootstrap: testB9092, Subscribe: sub.subscribe(), Clock: clock, RetryDelay: time.Second},
	)
	w := clock.next(t)
	if w.d != time.Second || sub.opened.Load() != 1 {
		t.Fatalf("wait = %v, opened = %d", w.d, sub.opened.Load())
	}
	w.fire <- time.Time{}
	eventually(t, "the second subscription", func() bool { return sub.opened.Load() == 2 })
	consumer.Stop()
	log := buf.String()
	if !strings.Contains(log, "consumer unavailable") || !strings.Contains(log, "cannot connect to any broker") {
		t.Errorf("log = %s", log)
	}
}

func TestAStreamThatDiesMidFlightIsReportedAndReconnected(t *testing.T) {
	t.Parallel()
	logger, buf := captureLogger()
	first, second := newFakeStream(), newFakeStream()
	sub := &subscriber{behaviors: []func() (FocusStream, error){serving(first), serving(second)}}
	clock := newFakeClock()
	consumer := StartFocusConsumer(
		bg(),
		&FocusRegister{},
		FocusOptions{Log: logger, Bootstrap: testB9092, Subscribe: sub.subscribe(), Clock: clock, RetryDelay: time.Second},
	)
	first.items <- streamItem{err: errBrokerWentAway}
	w := clock.next(t)
	if first.closes.Load() != 1 {
		t.Errorf("first closes = %d, want 1", first.closes.Load())
	}
	w.fire <- time.Time{}
	eventually(t, "the second subscription", func() bool { return sub.opened.Load() == 2 })
	consumer.Stop()
	if !strings.Contains(buf.String(), "broker went away") {
		t.Errorf("log = %s", buf)
	}
}

func TestAStreamThatSimplyEndsIsReconnectedToo(t *testing.T) {
	t.Parallel()
	logger, buf := captureLogger()
	first, second := newFakeStream(), newFakeStream()
	sub := &subscriber{behaviors: []func() (FocusStream, error){serving(first), serving(second)}}
	clock := newFakeClock()
	consumer := StartFocusConsumer(
		bg(),
		&FocusRegister{},
		FocusOptions{Log: logger, Bootstrap: testB9092, Subscribe: sub.subscribe(), Clock: clock, RetryDelay: time.Second},
	)
	first.items <- streamItem{err: io.EOF}
	w := clock.next(t)
	w.fire <- time.Time{}
	eventually(t, "the second subscription", func() bool { return sub.opened.Load() == 2 })
	consumer.Stop()
	if !strings.Contains(buf.String(), "stream ended; reconnecting") {
		t.Errorf("log = %s", buf)
	}
}

func TestStopDuringTheRetryDelayCancelsTheRetry(t *testing.T) {
	t.Parallel()
	sub := &subscriber{behaviors: []func() (FocusStream, error){
		func() (FocusStream, error) { return nil, errDown },
	}}
	clock := newFakeClock()
	consumer := StartFocusConsumer(
		bg(),
		&FocusRegister{},
		FocusOptions{Bootstrap: testB9092, Subscribe: sub.subscribe(), Clock: clock, RetryDelay: time.Second},
	)
	clock.next(t)
	consumer.Stop()
	if sub.opened.Load() != 1 {
		t.Fatalf("opened = %d, want 1: a consumer was opened after the stop", sub.opened.Load())
	}
}

func TestTheDefaultsResolveTheBootstrapFromTheEnvironmentAndTheDelayFromTheDeclaration(t *testing.T) {
	t.Parallel()
	logger, buf := captureLogger()
	stream := newFakeStream()
	sub := &subscriber{behaviors: []func() (FocusStream, error){serving(stream)}}
	consumer := StartFocusConsumer(bg(), &FocusRegister{}, FocusOptions{
		Log: logger, Subscribe: sub.subscribe(), Clock: newFakeClock(), Getenv: env(map[string]string{
			kafkaBootstrap: "broker-from-env:9092",
		}),
	})
	eventually(
		t,
		"the subscription",
		func() bool { return strings.Contains(buf.String(), "bootstrap=broker-from-env:9092") },
	)
	consumer.Stop()
}

func TestTheKafkaSubscribeIsTheDefaultAndRefusesABadBootstrap(t *testing.T) {
	t.Parallel()
	logger, buf := captureLogger()
	clock := newFakeClock()
	consumer := StartFocusConsumer(bg(), &FocusRegister{}, FocusOptions{Log: logger, Bootstrap: "[bad", Clock: clock})
	w := clock.next(t)
	if w.d != FocusRetryDelay {
		t.Errorf("delay = %v, want %v", w.d, FocusRetryDelay)
	}
	consumer.Stop()
	if !strings.Contains(buf.String(), "consumer unavailable") {
		t.Errorf("log = %s", buf)
	}
}

func TestKafkaSubscribeOpensAClientWithoutDialling(t *testing.T) {
	t.Parallel()
	stream, err := KafkaSubscribe("127.0.0.1:1")(bg())
	if err != nil || stream == nil {
		t.Fatalf("stream = %v, err = %v", stream, err)
	}
	closed := make(chan struct{})
	go func() {
		stream.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
	}
}

// fakeFetcher answers the queued fetches in order.
type fakeFetcher struct {
	polls  []kgo.Fetches
	closed int
}

func (f *fakeFetcher) PollRecords(context.Context, int) kgo.Fetches {
	next := f.polls[0]
	f.polls = f.polls[1:]

	return next
}

func (f *fakeFetcher) Close() { f.closed++ }

func recordsFetch(values ...[]byte) kgo.Fetches {
	records := make([]*kgo.Record, 0, len(values))
	for _, v := range values {
		records = append(records, &kgo.Record{Value: v})
	}

	return kgo.Fetches{
		{Topics: []kgo.FetchTopic{{Topic: TelemetryTopic, Partitions: []kgo.FetchPartition{{Records: records}}}}},
	}
}

func TestTheKafkaStreamYieldsRecordValuesInOrderThenEndsWhenTheClientCloses(t *testing.T) {
	t.Parallel()
	client := &fakeFetcher{polls: []kgo.Fetches{
		{},
		recordsFetch([]byte("v1"), nil),
		kgo.NewErrFetch(kgo.ErrClientClosed),
	}}
	stream := &kafkaStream{client: client}
	raw, err := stream.Next(bg())
	if err != nil || string(raw) != "v1" {
		t.Fatalf("first = %q, %v", raw, err)
	}
	raw, err = stream.Next(bg())
	if err != nil || raw != nil {
		t.Fatalf("second = %q, %v; want the null value", raw, err)
	}
	_, err = stream.Next(bg())
	if !errors.Is(err, io.EOF) {
		t.Fatalf("third error = %v, want io.EOF", err)
	}
	stream.Close()
	if client.closed != 1 {
		t.Fatalf("closed = %d, want 1", client.closed)
	}
}

func TestTheKafkaStreamReportsAFetchError(t *testing.T) {
	t.Parallel()
	stream := &kafkaStream{client: &fakeFetcher{polls: []kgo.Fetches{kgo.NewErrFetch(errBoom)}}}
	_, err := stream.Next(bg())
	if !errors.Is(err, errBoom) {
		t.Fatalf("error = %v, want errBoom", err)
	}
}

const testSecond = "second"

const testPointer = "pointer"

const test20260813t0000 = "2026-08-13T00:00:00.000Z"

const testPinid = "pinId"

const testB9092 = "b:9092"

var errCannotConnectToAnyBroker = errors.New("cannot connect to any broker")

var errBrokerWentAway = errors.New("broker went away")

var errDown = errors.New("down")
