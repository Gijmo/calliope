// Package bus is calliope's edge to the rest of the fleet: the Kafka producers
// (the note publisher onto the consciousness topic, the writing-telemetry relay),
// the focus consumer and the register the look verb reads, and the Eros search
// provider. Producers and the consumer sit behind small interfaces with
// in-memory fakes, so the contract replayer captures what a call emitted, in
// order, without a broker.
package bus
