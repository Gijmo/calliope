// Command calliope is the notes star: sovereign owner of Rob's notes, served
// over the REST door and nowhere else.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/verbs"
	probe "git.notusmi.com/rob/stellar-core-go/healthcheck"
	"git.notusmi.com/rob/stellar-core-go/mcpserve/rest"
	"git.notusmi.com/rob/stellar-core-go/mtls"
	"git.notusmi.com/rob/stellar-core-go/ops"
	"git.notusmi.com/rob/stellar-core-go/telemetry"
)

// exit ends the process; a test replaces it.
var exit = os.Exit

func main() { exit(execute(os.Args[1:])) }

// execute is the process: a subcommand's code, else the star's own, 0 when it
// ends cleanly and 1 when it exits on an error.
func execute(args []string) int {
	if code, handled := subcommand(args); handled {
		return code
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(log)
	if err := run(log); err != nil {
		log.Error("calliope exiting", "err", err.Error())
		return 1
	}
	return 0
}

// subcommand dispatches argv. An unknown word refuses rather than booting a
// second full star.
func subcommand(args []string) (code int, handled bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "healthcheck":
		return healthcheck(), true
	case "readycheck":
		return readycheck(), true
	default:
		fmt.Fprintf(os.Stderr, "calliope: unknown subcommand %q: this binary takes `healthcheck`, `readycheck` or nothing\n", args[0])
		return 2, true
	}
}

// healthcheck is the liveness probe: GET /live on the REST door
// (STELLAR_REST_PLAINTEXT_PORT), calliope's only listener, over loopback.
func healthcheck() int {
	port := strings.TrimSpace(os.Getenv(rest.EnvPlaintextPort))
	if port == "" {
		fmt.Fprintf(os.Stderr, "calliope healthcheck: %s is unset: calliope has no other door\n", rest.EnvPlaintextPort)
		return 1
	}
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://127.0.0.1:" + port + "/live")
	if err != nil {
		fmt.Fprintf(os.Stderr, "calliope healthcheck: %v\n", err)
		return 1
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "calliope healthcheck: /live answered %d\n", resp.StatusCode)
		return 1
	}
	return 0
}

// readycheck is the Kubernetes readiness probe: /ready answers 200 on the REST
// door, on loopback. A config that will not load is a star that is not ready.
func readycheck() int {
	_, err := LoadConfig(os.Getenv)
	return readycheckOf(err)
}

func readycheckOf(err error) int {
	if err != nil {
		fmt.Fprintf(os.Stderr, "calliope readycheck: config: %v\n", err)
		return 1
	}
	return probe.Ready("", "")
}

func run(log *slog.Logger) error {
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return serve(ctx, cfg, log)
}

// startTelemetry and newProducer are the process's seams to the telemetry
// exporter and the broker; a test replaces them.
var (
	startTelemetry = telemetry.Start
	newProducer    = func(bootstrap, clientID string) (producer, error) {
		p, err := bus.NewKafkaProducer(bootstrap, clientID)
		if err != nil {
			return nil, err
		}
		return p, nil
	}
)

// producer is a bus producer that is closed with the star.
type producer interface {
	bus.Producer
	Close()
}

// probes answers /live and /ready: ok while the process serves, and ok on
// /ready once the schemas are in.
func probes(mux *http.ServeMux, ready *ops.Ready) {
	say := func(w http.ResponseWriter, code int, text string) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, text)
	}
	mux.HandleFunc("/live", func(w http.ResponseWriter, _ *http.Request) { say(w, http.StatusOK, "ok\n") })
	mux.HandleFunc("/ready", func(w http.ResponseWriter, _ *http.Request) {
		if ready.Get() {
			say(w, http.StatusOK, "ok\n")
			return
		}
		say(w, http.StatusServiceUnavailable, "starting\n")
	})
}

// serve runs the star until ctx ends. Boot is loud: a schema that will not
// bootstrap, or a facet that will not build, ends the process before it serves.
func serve(ctx context.Context, cfg Config, log *slog.Logger) error {
	reg := ops.Registry(ops.RegistryOpts{Star: Star, Version: Version})
	shutdownTelemetry := startTelemetry(context.Background(), telemetry.Config{
		Endpoint: cfg.OTLPEndpoint, Service: Star, Version: Version, Gatherer: reg,
	}, 10*time.Second)
	defer func() {
		fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTelemetry(fctx); err != nil {
			log.Warn("telemetry: shutdown incomplete", "err", err.Error())
		}
	}()

	var be *backend
	if cfg.Backend == "fixture" {
		be = fixtureBackend(cfg.Getenv)
	} else {
		identity := mtls.NewSource(context.Background())
		defer identity.Close()
		var err error
		if be, err = pgBackend(ctx, cfg, identity); err != nil {
			return err
		}
	}
	defer be.closer()
	if err := be.ensureSchemas(ctx); err != nil {
		return err
	}

	deps, closeBus, err := busDeps(cfg, be)
	if err != nil {
		return err
	}
	defer closeBus()
	server := verbs.NewServer(Version, deps)

	ready := &ops.Ready{}
	mux := http.NewServeMux()
	probes(mux, ready)
	mux.Handle("/metrics", unvaried(ops.HandlerForRegistry(reg)))
	gate := &actGate{jti: be.revisions, trustDomain: notes.ActConfigFromEnv(cfg.Getenv).TrustDomain}
	if err := mountDoor(ctx, mux, server, reg, cfg.Brokers, cfg.Getenv, gate); err != nil {
		return err
	}
	ready.Set(true)
	log.Info("calliope serving", "door", cfg.Getenv(rest.EnvPlaintextPort), "backend", cfg.Backend, "version", Version)
	<-ctx.Done()
	return nil
}

// busDeps wires the verbs' facets over the backend and the bus.
func busDeps(cfg Config, be *backend) (verbs.Deps, func(), error) {
	deps := verbs.Deps{
		Revisions: be.revisions, Chaos: be.chaos, Tags: be.tags, Containers: be.containers,
		Getenv: cfg.Getenv,
	}
	closers := []func(){}
	closeAll := func() {
		for _, c := range closers {
			c()
		}
	}
	if provider := bus.MakeErosProvider(cfg.Getenv); provider != nil {
		deps.Search = provider
	}
	publisher, err := bus.MakeConsciousnessPublisher(cfg.Getenv, func(bootstrap, clientID string) (bus.Producer, error) {
		p, err := newProducer(bootstrap, clientID)
		if err != nil {
			return nil, err
		}
		closers = append(closers, p.Close)
		return p, nil
	})
	if err != nil {
		return deps, closeAll, err
	}
	if publisher != nil {
		deps.Consciousness = publisher
	}
	focus := &bus.FocusRegister{}
	consumer := bus.StartFocusConsumer(focus, bus.FocusOptions{Getenv: cfg.Getenv})
	closers = append(closers, consumer.Stop)
	deps.Focus = focus
	telemetryProducer, err := newProducer(bus.ResolveBootstrap(cfg.Getenv), bus.TelemetryClientID)
	if err != nil {
		return deps, closeAll, err
	}
	closers = append(closers, telemetryProducer.Close)
	deps.Telemetry = telemetryProducer
	return deps, closeAll, nil
}
