package main

import (
	"context"
	"fmt"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/pgdb"
	"git.notusmi.com/rob/stellar-core-go/dbauth"
)

// Seams are the process's reach to the database and the broker. A nil member
// is the production one; a test sets its own on the star it boots.
type Seams struct {
	Connect     func(context.Context, string, dbauth.SVIDSource) (pgdb.Conn, func(), error)
	NewProducer func(bootstrap, clientID string) (producer, error)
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

func kafkaProducer(bootstrap, clientID string) (producer, error) {
	p, err := bus.NewKafkaProducer(bootstrap, clientID)
	if err != nil {
		return producer{}, fmt.Errorf("bus.NewKafkaProducer: %w", err)
	}

	return producer{Producer: p, Close: p.Close}, nil
}
