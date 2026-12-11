// Command calliope is the notes star: sovereign owner of Rob's notes, served
// over the REST door and nowhere else.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/verbs"
	"git.notusmi.com/rob/stellar-core-go/star"
	"git.notusmi.com/rob/stellar-core-go/star/restdoor"
	"git.notusmi.com/rob/stellar-core-go/star/verb"
)

func main() { os.Exit(execute(os.Args)) }

// execute runs calliope for argv, logging JSON to stderr, and answers the exit
// code: what star.Run does, with the code returned rather than taken.
func execute(args []string) int {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	wiring := &wired{}

	return star.Main(args, spec(wiring, Seams{}), options(wiring)...)
}

// wired is what Boot builds and the verbs, the gate and the focus job read.
type wired struct {
	deps   verbs.Deps
	gate   actGate
	booted bool
}

// spec is calliope as star.Run serves it: Boot opens the backend and the bus,
// the verbs serve over them, and the focus consumer folds the telemetry topic
// into the register look and unpin read.
func spec(wiring *wired, seams Seams) star.Spec {
	return star.Spec{
		Name: Star, Version: Version,
		Boot: func(ctx context.Context, env *star.Env) error {
			return wiring.boot(ctx, env, seams)
		},
		Verbs: wiring.verbs,
		Jobs:  []star.Job{focusJob(wiring)},
	}
}

// options are calliope's only listener, the REST door on
// STELLAR_REST_PLAINTEXT_PORT, with the authorship gate and the body check
// every request passes. calliope is a personal-history star and declares its
// step-up rows: both are security gates the door carries (restdoor.Opts).
func options(wiring *wired) []star.Option {
	return []star.Option{
		star.WithDoor(restdoor.New(restdoor.Opts{PersonalHistory: true, RobTier: robTierRows()})),
		star.WithWrap(wiring.wrap),
	}
}

// verbs are the verbs Boot's facets allow. Before Boot (the surface word) they
// are the verbs an empty fixture serves: the same names, schemas and classes.
func (w *wired) verbs(env *star.Env) verb.Verbs {
	if !w.booted {
		return verbs.All(surfaceDeps(env.Getenv))
	}

	return verbs.All(w.deps)
}

// wrap runs every request through the authorship gate, then the body check.
func (w *wired) wrap(next http.Handler) http.Handler {
	return w.gate.wrap(refuseNonObjectBody(next))
}

// boot opens the backend, bootstraps its schemas and wires the bus. Boot is
// loud: a config that will not load, a schema that will not bootstrap or a
// facet that will not build ends the process before it serves. What it opens
// closes in the drain, after the door and the jobs have stopped.
func (w *wired) boot(ctx context.Context, env *star.Env, seams Seams) error {
	cfg, err := LoadConfig(env.Getenv)
	if err != nil {
		return err
	}
	cfg.Seams = seams
	var backing *backend
	if cfg.Backend == fixture {
		backing = fixtureBackend(cfg.Getenv)
	} else {
		backing, err = pgBackend(ctx, cfg, env.Identity())
		if err != nil {
			return err
		}
	}
	env.OnClose("backend", func(context.Context) error {
		backing.closer()

		return nil
	})
	err = backing.ensureSchemas(ctx)
	if err != nil {
		return err
	}
	deps, closeBus, err := busDeps(ctx, cfg, backing, env.Log)
	env.OnClose("bus", func(context.Context) error {
		closeBus()

		return nil
	})
	if err != nil {
		return err
	}
	w.deps = deps
	w.gate = actGate{jti: backing.revisions, trustDomain: notes.ActConfigFromEnv(cfg.Getenv).TrustDomain}
	w.booted = true
	env.Log.Info("calliope wired", "backend", cfg.Backend, "verbs", verbs.All(deps).Names())

	return nil
}

// focusJob consumes the telemetry topic into the focus register until the
// drain. It never holds readiness: calliope serves without live focus.
func focusJob(wiring *wired) star.Job {
	return star.Job{
		Name: "focus", Gate: star.Informational,
		Run: func(ctx context.Context, env *star.Env) error {
			consumer := bus.StartFocusConsumer(ctx, wiring.deps.Focus, bus.FocusOptions{Getenv: env.Getenv, Log: env.Log})
			<-ctx.Done()
			consumer.Stop()

			return nil
		},
	}
}

// busDeps wires the verbs' facets over the backend and the bus.
func busDeps(ctx context.Context, cfg Config, backing *backend, log *slog.Logger) (verbs.Deps, func(), error) {
	deps := verbs.Deps{
		Revisions: backing.revisions, Chaos: backing.chaos, Tags: backing.tags, Containers: backing.containers,
		Focus: &bus.FocusRegister{}, Getenv: cfg.Getenv, Converge: notes.NewConverger(ctx),
	}
	newProducer := cfg.Seams.newProducer()
	closers := make([]func(), 0, busProducers)
	closeAll := func() {
		for _, c := range closers {
			c()
		}
	}
	if provider := bus.MakeErosProvider(cfg.Getenv); provider != nil {
		deps.Search = provider
	}
	publisher, err := bus.MakeConsciousnessPublisher(cfg.Getenv, func(bootstrap, clientID string) (bus.Producer, error) {
		opened, err := newProducer(bootstrap, clientID)
		if err != nil {
			return nil, err
		}
		closers = append(closers, opened.Close)

		return opened, nil
	}, log)
	switch {
	case err == nil:
		deps.Consciousness = publisher
	case !errors.Is(err, bus.ErrPublishingOff):
		return deps, closeAll, fmt.Errorf("bus.MakeConsciousnessPublisher: %w", err)
	}
	telemetryProducer, err := newProducer(bus.ResolveBootstrap(cfg.Getenv), bus.TelemetryClientID)
	if err != nil {
		return deps, closeAll, err
	}
	closers = append(closers, telemetryProducer.Close)
	deps.Telemetry = telemetryProducer.Producer

	return deps, closeAll, nil
}

// surfaceDeps are the facets of an empty fixture, which register every verb
// and dial nothing: what the surface word describes.
func surfaceDeps(getenv func(string) string) verbs.Deps {
	backing := fixtureBackend(getenv)

	return verbs.Deps{
		Revisions: backing.revisions, Chaos: backing.chaos, Tags: backing.tags, Containers: backing.containers,
		Focus: &bus.FocusRegister{}, Telemetry: &bus.MemoryProducer{}, Getenv: getenv,
	}
}

// busProducers is how many producers Boot opens: the consciousness publisher's
// and the telemetry producer.
const busProducers = 2

// producer is a bus producer that is closed with the star.
type producer struct {
	bus.Producer

	Close func()
}
