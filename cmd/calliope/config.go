package main

import (
	"errors"
	"os"
	"strings"
)

// Star is the star's name: its X-Star, its record stem and its metric label.
const Star = "calliope"

// Version is the build identity.
const Version = "1.0.0"

// Config is everything the star needs that is not in a request.
type Config struct {
	// Backend is "pg", or "fixture" when CALLIOPE_MCP_BACKEND asks for it.
	Backend string
	// DatabaseURL is the sovereign store's DSN (DATABASE_URL).
	DatabaseURL string
	// Brokers are the Redpanda seeds (KAFKA_BOOTSTRAP).
	Brokers []string
	// OTLPEndpoint is where telemetry is exported.
	OTLPEndpoint string
	// Getenv reads the environment the verbs, the gate and the door read.
	Getenv func(string) string
}

// LoadConfig reads the environment. The pg backend refuses to start without a
// DATABASE_URL: a pool built without one would fall back to libpq defaults, a
// third wrong store.
func LoadConfig(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := Config{
		Backend:      "pg",
		DatabaseURL:  strings.TrimSpace(getenv("DATABASE_URL")),
		OTLPEndpoint: strings.TrimSpace(getenv("OTEL_EXPORTER_OTLP_ENDPOINT")),
		Getenv:       getenv,
	}
	if getenv("CALLIOPE_MCP_BACKEND") == "fixture" {
		cfg.Backend = "fixture"
	}
	for _, seed := range strings.Split(getenv("KAFKA_BOOTSTRAP"), ",") {
		if seed = strings.TrimSpace(seed); seed != "" {
			cfg.Brokers = append(cfg.Brokers, seed)
		}
	}
	if cfg.Backend == "pg" && cfg.DatabaseURL == "" {
		return cfg, errors.New("calliope: DATABASE_URL is required for the pg backend; set it, or select a backend explicitly via CALLIOPE_MCP_BACKEND")
	}
	return cfg, nil
}
