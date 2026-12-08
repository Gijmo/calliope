package main

import (
	"context"
	"fmt"
	"time"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/pgdb"
	"git.notusmi.com/rob/stellar-core-go/dbauth"
	"git.notusmi.com/rob/stellar-core-go/telemetry"
)

// Seams are the process's reach to the database, the broker and the telemetry
// exporter. A nil member is the production one; a test sets its own on the
// Config it boots.
type Seams struct {
	Connect        func(context.Context, string, dbauth.SVIDSource) (pgdb.Conn, func(), error)
	NewProducer    func(bootstrap, clientID string) (producer, error)
	StartTelemetry func(context.Context, telemetry.Config, time.Duration) telemetry.Shutdown
}

func (s Seams) connect() func(context.Context, string, dbauth.SVIDSource) (pgdb.Conn, func(), error) {
	if s.Connect != nil {
		return s.Connect
	}

	return openPool
}

func (s Seams) newProducer() func(bootstrap, clientID string) (producer, error) {
	if s.NewProducer != nil {
		return s.NewProducer
	}

	return kafkaProducer
}

func (s Seams) startTelemetry() func(context.Context, telemetry.Config, time.Duration) telemetry.Shutdown {
	if s.StartTelemetry != nil {
		return s.StartTelemetry
	}

	return telemetry.Start
}

func kafkaProducer(bootstrap, clientID string) (producer, error) {
	p, err := bus.NewKafkaProducer(bootstrap, clientID)
	if err != nil {
		return producer{}, fmt.Errorf("bus.NewKafkaProducer: %w", err)
	}

	return producer{Producer: p, Close: p.Close}, nil
}
