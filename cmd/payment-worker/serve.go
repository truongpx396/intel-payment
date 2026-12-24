package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	billingports "github.com/truongpx396/intel-payment/billing/ports"
	"github.com/truongpx396/intel-payment/cmd/internal/entitlements"
	"github.com/truongpx396/intel-payment/cmd/internal/envcfg"
	eventsw "github.com/truongpx396/intel-payment/cmd/internal/events"
	"github.com/truongpx396/intel-payment/cmd/internal/payments"
	"github.com/truongpx396/intel-payment/cmd/internal/wiring"
	"github.com/truongpx396/intel-payment/events"
	"github.com/truongpx396/intel-payment/metering"
	pgarchive "github.com/truongpx396/intel-payment/metering/adapters/driven/archive/postgres"
	otelmetrics "github.com/truongpx396/intel-payment/metering/adapters/driven/otel"
	pgadapter "github.com/truongpx396/intel-payment/metering/adapters/driven/postgres"
	"github.com/truongpx396/intel-payment/metering/adapters/driven/redisstreams"
	"github.com/truongpx396/intel-payment/metering/adapters/driven/system"
	"github.com/truongpx396/intel-payment/metering/app"
)

// housekeepingEvery is how often the worker runs the ticks nothing else would: cheap, idempotent, and a claim keeps replicas from doing
// the same one together.
const housekeepingEvery = time.Hour

// rollupEvery is how often the usage_daily rollup is recomputed: it is derived data, a few minutes behind is a burn rate, and an unchanged
// window writes nothing.
const rollupEvery = 5 * time.Minute

// driftEvery is how often the worker sweeps every live subscription against its provider, and driftWithin how long one sweep may take: the
// sweep is the backstop for a webhook that never arrived, so hours of delay in finding one is the cost of not calling a provider for every
// subscription every minute. It is a read per subscription; the first run is one interval after start, never at start, so a restart is not
// a burst of provider calls.
const (
	driftEvery  = 6 * time.Hour
	driftWithin = time.Hour
)

// adminPollEvery is how often the worker looks for an operator's request, and adminWithin how long one may take: a full reconcile or a recovery
// of a large shard is minutes, and the claim on a request holds as long as the limit does, so a second worker does not start what the first is at.
const (
	adminPollEvery  = time.Second
	adminGaugeEvery = 15 * time.Second
	adminWithin     = 30 * time.Minute
)

// serve parses the settings, wires the writer to its stores and runs it until ctx is done.
func serve(ctx context.Context, getenv func(string) string, stderr io.Writer) int {
	s, err := parseSettings(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "payment-worker %s: %v\n", version, err)
		return 2
	}
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: s.LogLevel})).With("version", version)
	if err := runWorker(ctx, s, log, getenv); err != nil {
		log.Error("payment-worker stopped", "error", err.Error())
		return 1
	}
	log.Info("stopped")
	return 0
}

func runWorker(ctx context.Context, s settings, log *slog.Logger, getenv func(string) string) error {
	cfg := s.Engine
	// A worker holds one connection per shard it owns, plus those its batches use.
	st, err := wiring.Open(ctx, cfg, "payment-worker", cfg.Shards+16)
	if err != nil {
		return err
	}
	defer st.Close()
	bus, closeBus, err := wiring.NewBus(ctx, envcfg.Bus{Kind: envcfg.BusStreams}, cfg, st.Redis, wiring.Watch{})
	if err != nil {
		return err
	}
	defer closeBus()
	metrics, metricsHandler, err := otelmetrics.NewPrometheus(otelmetrics.WithDefs(slices.Concat(billingports.MetricCatalog, events.MetricCatalog)...))
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	stream, err := redisstreams.NewStream(st.Redis, redisstreams.IntentOptions{Consumer: fmt.Sprintf("worker-%s-%d", host, os.Getpid()), Clock: system.Clock{}})
	if err != nil {
		return err
	}
	deps := app.Deps{
		Pricers: wiring.Pricers(cfg.MaxOperationAmount), Balance: st.Hot, Books: st.Books, Limits: st.Config, Pools: st.Config, RateCards: st.Config,
		Journal: st.Journal, Bus: bus, Stream: stream, Clock: system.Clock{}, IDs: &system.IDs{}, Metrics: metrics, Log: log,
	}
	if cfg.LedgerGranularity == metering.GranularityRollup {
		deps.Archive = pgarchive.New(st.Pool)
	}
	writer, err := app.NewWriter(cfg, deps)
	if err != nil {
		return err
	}
	replayer, err := app.NewJournalReplayer(cfg, deps)
	if err != nil {
		return err
	}
	expirer, err := app.NewExpirer(cfg, deps)
	if err != nil {
		return err
	}

	// Payments: stage 2 of the webhook flow mints credits through the engine, the same one paymentd fronts, and auto top-up
	// reads a balance back through it.
	engine, err := app.NewService(cfg, deps)
	if err != nil {
		return err
	}
	pay, err := payments.NewWorker(payments.Common{
		Books: payments.OpenBooks(st.Pool, system.Clock{}, s.Payments), Getenv: getenv, Clock: system.Clock{}, Metrics: metrics, Bus: bus, Log: log,
		Settings: s.Payments, SubjectPrefix: cfg.SubjectPrefix,
	}, payments.Money{Meter: engine, Lots: st.Books, Balances: engine})
	if err != nil {
		return err
	}

	dead, err := app.NewDeadLetters(app.DeadLetterDeps{
		Store: pgadapter.NewDeadLetters(st.Pool, system.Clock{}), Bus: bus, Metrics: metrics, Prefix: cfg.SubjectPrefix,
	})
	if err != nil {
		return err
	}

	// Outbound events: what the engine announces becomes a signed webhook and a line in the feed.
	out, err := eventsw.NewWorker(eventsw.WorkerCommon{
		Pool: st.Pool, Clock: system.Clock{}, Metrics: metrics, Bus: bus, Log: log, Getenv: getenv, Settings: s.Events, Prefix: cfg.SubjectPrefix,
	})
	if err != nil {
		return err
	}

	ops, err := serveOps(s.OpsAddr, metricsHandler, log)
	if err != nil {
		return err
	}
	defer func() { _ = ops.Close() }()

	// The payment loops stop with the worker, and the worker stops with them: one that cannot join the low-balance
	// subscription is a worker that is not topping anyone up, which must be seen as a failure and not as a quiet process.
	runCtx, stop := context.WithCancel(ctx)
	defer stop()

	// The config relay: the database tells this process when configuration changes, and this process tells every replica's cache.
	// One is enough for a deployment, and a worker is the one process that is always running. It is a hint, so it never stops the
	// worker (it is logged and retried), and it is started after the payment loops so that what cannot be done there is reported first.
	relayDone := make(chan struct{})
	paid := make(chan error, 1)
	go func() {
		err := pay.Run(runCtx)
		if err != nil {
			stop()
		}
		paid <- err
	}()

	go func() {
		defer close(relayDone)
		entitlements.RunRelay(runCtx, st.Pool, bus, cfg.SubjectPrefix, log, entitlements.RelayRetry{})
	}()

	// What a worker joins after the payment loops are running fails together with them: the same fault (a prefix the bus will not take)
	// stops all of them, and the operator is told every subscription that could not be joined, the low-balance one included.
	var delivered chan struct{} // closed when the outbound-event loops have stopped; nil until they are started
	abort := func(err error) error {
		stop()
		<-relayDone
		if delivered != nil {
			<-delivered
		}
		return errors.Join(err, <-paid)
	}

	// Messages the bus gave up on are parked, never dropped, and paged (FR-043). Only this process sweeps them: a worker that cannot
	// join is one whose dead letters would pile up in a stream nobody reads, so it does not run.
	sweeper, err := dead.Subscribe(runCtx)
	if err != nil {
		return abort(fmt.Errorf("join the dead-letter subjects %s.dlq.>: %w", cfg.SubjectPrefix, err))
	}
	defer func() { _ = sweeper.Close() }()

	// Outbound events: what the engine announces becomes a signed webhook and a line in the feed.
	recorder, err := out.Subscribe(runCtx)
	if err != nil {
		return abort(fmt.Errorf("join the announcements that become events: %w", err))
	}
	defer func() { _ = recorder.Close() }()
	delivered = make(chan struct{})
	go func() { defer close(delivered); out.Run(runCtx) }()

	// The scheduled ticks, claimed so that a tick published twice, or delivered to two replicas, is worked once.
	r := &runner{s: s, log: log, books: st.Books, writer: writer, replayer: replayer, expirer: expirer, deadLetters: dead}
	work := &tickWork{
		s: s, log: log, clock: system.Clock{}, r: r, writer: writer, grants: engine, replayer: replayer, expirer: expirer, books: st.Books,
		maint: pgadapter.NewMaintenance(st.Pool), usage: pgadapter.NewUsage(st.Pool), stream: stream, bus: bus, pay: pay, out: out, met: metrics,
	}
	ticks, err := app.NewTicks(app.TicksDeps{Claims: pgadapter.NewClaims(st.Pool), Metrics: metrics, Prefix: cfg.SubjectPrefix, Handlers: work.handlers()})
	if err != nil {
		return abort(err)
	}
	tickSub, err := ticks.Subscribe(runCtx, bus)
	if err != nil {
		return abort(fmt.Errorf("join the scheduled ticks: %w", err))
	}
	defer func() { _ = tickSub.Close() }()
	log.Info("serving scheduled ticks", "ticks", ticks.Served())

	// Housekeeping with no other driver: partitions are made four days ahead and would run out, the usage guard would never be dropped, and the
	// bus would never be trimmed. They are the same ticks, under the same claim, so a scheduler that also publishes them does no harm.
	for name, every := range map[string]time.Duration{"partitions": housekeepingEvery, "idem.purge": housekeepingEvery, "trim": housekeepingEvery, "usage.rollup": rollupEvery} {
		r.start(runCtx, name+" tick", every, func(ctx context.Context) error {
			_, err := ticks.Do(ctx, name, nil)
			return err
		})
	}

	// The operator's requests (R112): paymentd records them, and this worker — the one with the sole durable writer — does them.
	adminWorker, err := app.NewAdminWorker(app.AdminWorkerDeps{
		Store: pgadapter.NewAdminOps(st.Pool, system.Clock{}), Executors: work.adminExecutors(ticks, dead, pgadapter.NewDeadLetters(st.Pool, system.Clock{})),
		Metrics: metrics, Log: log, Lease: adminWithin,
	})
	if err != nil {
		return abort(err)
	}
	r.startWithin(runCtx, "operator requests", adminPollEvery, adminWithin, func(ctx context.Context) error {
		for range 20 { // a burst of requests is worked through; the rest wait for the next look
			did, err := adminWorker.RunOne(ctx)
			if err != nil || !did {
				return err
			}
		}
		return nil
	})
	r.start(runCtx, "operator request gauges", adminGaugeEvery, adminWorker.ExportGauges)

	r.startWithin(runCtx, "subdrift tick", driftEvery, driftWithin, func(ctx context.Context) error {
		_, err := ticks.Do(ctx, "subdrift", nil)
		return err
	})

	err = r.run(runCtx)
	stop()
	<-relayDone
	<-delivered
	if perr := <-paid; perr != nil && err == nil {
		err = perr
	}
	return err
}

// serveOps serves /healthz and /metrics for the process. The worker takes no calls; this is for the platform.
func serveOps(addr string, metrics http.Handler, log *slog.Logger) (*http.Server, error) {
	var ln net.Listener
	var err error
	if path, ok := strings.CutPrefix(addr, "unix:"); ok {
		_ = os.Remove(path)
		ln, err = (&net.ListenConfig{}).Listen(context.Background(), "unix", path)
	} else {
		ln, err = (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("PAYMENT_WORKER_ADDR: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, `{"status":"ok"}`+"\n")
	})
	mux.Handle("GET /metrics", metrics)
	srv := &http.Server{
		Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	shown := ln.Addr().String()
	if ln.Addr().Network() == "unix" {
		shown = "unix:" + shown
	}
	log.Info("listening", "transport", "ops", "addr", shown)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("ops listener failed", "error", err.Error())
		}
	}()
	return srv, nil
}
