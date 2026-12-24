package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"

	"github.com/truongpx396/intel-payment/billing/adapters/driving/webhookhttp"
	billingapp "github.com/truongpx396/intel-payment/billing/app"
	billingports "github.com/truongpx396/intel-payment/billing/ports"
	"github.com/truongpx396/intel-payment/cmd/internal/entitlements"
	"github.com/truongpx396/intel-payment/cmd/internal/envcfg"
	eventsd "github.com/truongpx396/intel-payment/cmd/internal/events"
	"github.com/truongpx396/intel-payment/cmd/internal/payments"
	"github.com/truongpx396/intel-payment/cmd/internal/wiring"
	entports "github.com/truongpx396/intel-payment/entitlement/ports"
	"github.com/truongpx396/intel-payment/events"
	"github.com/truongpx396/intel-payment/metering"
	pgarchive "github.com/truongpx396/intel-payment/metering/adapters/driven/archive/postgres"
	otelmetrics "github.com/truongpx396/intel-payment/metering/adapters/driven/otel"
	pgadapter "github.com/truongpx396/intel-payment/metering/adapters/driven/postgres"
	"github.com/truongpx396/intel-payment/metering/adapters/driven/system"
	"github.com/truongpx396/intel-payment/metering/adapters/driving/auth"
	"github.com/truongpx396/intel-payment/metering/adapters/driving/grpcserver"
	"github.com/truongpx396/intel-payment/metering/adapters/driving/resthandler"
	"github.com/truongpx396/intel-payment/metering/app"
	"github.com/truongpx396/intel-payment/metering/ports"
)

// serve parses the settings, wires the engine to its stores and runs both transports until ctx is done.
func serve(ctx context.Context, getenv func(string) string, _, stderr io.Writer) int {
	s, err := parseSettings(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "paymentd %s: %v\n", version, err)
		return 2
	}
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: s.LogLevel})).With("version", version)
	for _, w := range s.Warnings() {
		log.Warn("configuration leaves something permissive", "warning", w)
	}
	if err := runService(ctx, s, log, getenv); err != nil {
		log.Error("paymentd stopped", "error", err.Error())
		return 1
	}
	log.Info("stopped")
	return 0
}

// service is the wired engine and the things that must be closed with it.
type service struct {
	http *http.Server
	// metrics serves /metrics and nothing else on a listener of its own, or is nil while the API listener is private and serves it.
	metrics *http.Server
	grpc    *grpc.Server
	// stopped and health are how the service says it is stopping: /readyz on one door, grpc.health.v1 on the other.
	stopped atomic.Bool
	health  *health.Server
	closers []func()
}

func (s *service) close() {
	for i := len(s.closers) - 1; i >= 0; i-- {
		s.closers[i]()
	}
}

// unready makes both doors answer that the service is going, while they go on serving.
func (s *service) unready() {
	s.stopped.Store(true)
	s.health.Shutdown()
}

func runService(ctx context.Context, s settings, log *slog.Logger, getenv func(string) string) error {
	svc, err := wire(ctx, s, log, getenv)
	if err != nil {
		return err
	}
	defer svc.close()

	httpLn, err := listen(s.HTTPAddr)
	if err != nil {
		return fmt.Errorf("PAYMENT_HTTP_ADDR: %w", err)
	}
	grpcLn, err := listen(s.GRPCAddr)
	if err != nil {
		_ = httpLn.Close()
		return fmt.Errorf("PAYMENT_GRPC_ADDR: %w", err)
	}
	var metricsLn net.Listener
	if svc.metrics != nil {
		if metricsLn, err = listen(s.MetricsAddr); err != nil {
			_ = httpLn.Close()
			_ = grpcLn.Close()
			return fmt.Errorf("PAYMENT_METRICS_ADDR: %w", err)
		}
	}
	secure := s.TLSCertFile != ""
	log.Info("listening", "transport", "http", "addr", describe(httpLn), "tls", secure)
	log.Info("listening", "transport", "grpc", "addr", describe(grpcLn), "tls", secure)
	if metricsLn != nil {
		log.Info("listening", "transport", "metrics", "addr", describe(metricsLn), "tls", false) // a scraper's listener: plain HTTP, inside the network that may reach it
	}

	errc := make(chan error, 3)
	go func() {
		var err error
		if secure {
			err = svc.http.ServeTLS(httpLn, "", "")
		} else {
			err = svc.http.Serve(httpLn)
		}
		if !errors.Is(err, http.ErrServerClosed) {
			errc <- fmt.Errorf("http: %w", err)
		}
	}()
	go func() {
		if err := svc.grpc.Serve(grpcLn); err != nil {
			errc <- fmt.Errorf("grpc: %w", err)
		}
	}()
	if metricsLn != nil {
		go func() {
			if err := svc.metrics.Serve(metricsLn); !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("metrics: %w", err)
			}
		}()
	}

	select {
	case <-ctx.Done():
		log.Info("stopping", "delay", s.ShutdownDelay.String(), "timeout", s.ShutdownTimeout.String())
		svc.unready()
		time.Sleep(s.ShutdownDelay) // a balancer learns of a stop after the process does; until then its calls are served
		return svc.drain(s.ShutdownTimeout)
	case err := <-errc:
		_ = svc.http.Close()
		if svc.metrics != nil {
			_ = svc.metrics.Close()
		}
		svc.grpc.Stop()
		return err
	}
}

// drain stops the service the way a deploy needs: both listeners stop taking new calls at once, then the calls
// already taken are answered — a Record in flight settles, or the engine journals it, and is never dropped. A
// stop that waited for ever would hold a deploy hostage, so past timeout it cuts what is left and says so; the
// caller of a cut call got an error and retries with the same Idempotency-Key, which is booked once.
func (s *service) drain(timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	done := make(chan struct{}, 3)
	stopping := 2
	go func() { _ = s.http.Shutdown(ctx); done <- struct{}{} }()
	go func() { s.grpc.GracefulStop(); done <- struct{}{} }()
	if s.metrics != nil {
		stopping++
		go func() { _ = s.metrics.Shutdown(ctx); done <- struct{}{} }()
	}
	for range stopping {
		select {
		case <-done:
		case <-ctx.Done():
			_ = s.http.Close()
			if s.metrics != nil {
				_ = s.metrics.Close()
			}
			s.grpc.Stop()
			return fmt.Errorf("calls were still in flight after %v and were cut: raise PAYMENT_SHUTDOWN_TIMEOUT if deploys outlast it", timeout)
		}
	}
	return nil
}

// wire connects the stores, checks what must be true before money is served, and builds both transports.
func wire(ctx context.Context, s settings, log *slog.Logger, getenv func(string) string) (*service, error) {
	cfg := s.Engine
	svc := &service{}
	ok := false
	defer func() {
		if !ok {
			svc.close()
		}
	}()

	st, err := wiring.Open(ctx, cfg, "paymentd", 0)
	if err != nil {
		return nil, err
	}
	svc.closers = append(svc.closers, st.Close)
	metrics, metricsHandler, err := otelmetrics.NewPrometheus(otelmetrics.WithDefs(slices.Concat(billingports.MetricCatalog, entports.MetricCatalog, events.MetricCatalog)...))
	if err != nil {
		return nil, err
	}
	busDown := &atomic.Bool{}
	bus, closeBus, err := wiring.NewBus(ctx, envcfg.Bus{Kind: s.Bus, URL: s.BusURL, Retention: s.BusRetention}, cfg, st.Redis,
		wiring.Watch{Log: log, Metrics: metrics, Closed: func() { busDown.Store(true) }})
	if err != nil {
		return nil, err
	}
	svc.closers = append(svc.closers, closeBus)
	// Entitlements: what a plan unlocks, and — through the same resolution — how large a limit that names one is. Without a source
	// a limit sized by a plan would answer every Admit with a 503 quota_unavailable.
	ent, err := entitlements.Open(ctx, entitlements.Common{
		Pool: st.Pool, Clock: system.Clock{}, Metrics: metrics, Bus: bus, Log: log, Settings: s.Entitlements, SubjectPrefix: cfg.SubjectPrefix,
	})
	if err != nil {
		return nil, err
	}
	svc.closers = append(svc.closers, ent.Close)
	pricers := wiring.Pricers(cfg.MaxOperationAmount)
	deps := app.Deps{
		Pricers: pricers, Balance: st.Hot, Books: st.Books, Limits: st.Config, Pools: st.Config, RateCards: st.Config, Journal: st.Journal, Bus: bus,
		Quotas: ent.Quotas, Usage: st.Hot, Ledger: st.Books, Clock: system.Clock{}, IDs: &system.IDs{}, Metrics: metrics, Log: log,
		Rollup: pgadapter.NewUsage(st.Pool), // the credits snapshot's burn rate, series and breakdown (the worker keeps the rollup current)
	}
	if cfg.LedgerGranularity == metering.GranularityRollup {
		deps.Archive = pgarchive.New(st.Pool)
	}
	engine, err := app.NewService(cfg, deps)
	if err != nil {
		return nil, err
	}
	var writer ports.ConfigWriter = pgadapter.NewConfigWriter(st.Pool) // the engine is given the port, never the adapter
	admin, err := app.NewAdmin(cfg, pricers, writer)
	if err != nil {
		return nil, err
	}

	// The operator's requests (R112): paymentd has no writer, so it records them — with the person and the reason — and the worker does them.
	adminOps, err := app.NewAdminOperations(app.AdminOperationsDeps{
		Store: pgadapter.NewAdminOps(st.Pool, system.Clock{}), Metrics: metrics, Shards: cfg.Shards, MaxAmount: cfg.MaxOperationAmount, Kinds: []app.AdminKind{payments.SubdriftKind()},
	})
	if err != nil {
		return nil, err
	}

	// The door a payment provider knocks on. Payments are always served: an account that does not exist or is inactive is
	// answered 404 unknown_account, so a deployment with no provider account is a deployment with no payments.
	common := payments.Common{
		Books: payments.OpenBooks(st.Pool, system.Clock{}, s.Payments), Getenv: getenv, Clock: system.Clock{}, Metrics: metrics, Bus: bus, Log: log,
		Settings: s.Payments, SubjectPrefix: cfg.SubjectPrefix,
	}
	ingress, err := payments.NewIngress(common)
	if err != nil {
		return nil, err
	}
	door, err := webhookhttp.New(webhookhttp.Config{Ingress: ingress, MaxBody: billingapp.DefaultMaxBody, Logger: log})
	if err != nil {
		return nil, err
	}

	// The routes a host's backend calls to sell and to manage what was sold. They have no Meter: they cannot grant a credit.
	sell, err := payments.NewSell(common, s.Selling)
	if err != nil {
		return nil, err
	}
	host, err := payments.NewDoor(common, sell)
	if err != nil {
		return nil, err
	}
	hostRoutes, err := payments.V1Routes(host.Routes())
	if err != nil {
		return nil, err
	}

	entRoutes, err := ent.REST(log)
	if err != nil {
		return nil, err
	}
	entRPC, err := ent.GRPC(log)
	if err != nil {
		return nil, err
	}
	feedRoutes, err := eventsd.FeedRoutes(st.Pool, system.Clock{}, log)
	if err != nil {
		return nil, err
	}

	// /metrics has no credential: with a listener of its own the API listener does not serve it at all.
	apiMetrics := metricsHandler
	if s.MetricsAddr != "" {
		apiMetrics = nil
	}
	var ready ports.Readiness = readiness{db: st.DB, ms: st.Migrations, books: st.Books, shards: cfg.Shards}
	ready = flagged{Readiness: ready, why: "the NATS connection is closed", on: busDown}
	ready = flagged{Readiness: ready, why: "the service is stopping", on: &svc.stopped}
	handler, err := resthandler.New(resthandler.Config{
		Meter: engine, Balance: engine, Credits: engine, Ledger: st.Books, Transfers: st.Books, Admin: admin, Operations: adminOps, Drift: pgadapter.NewDrift(st.Pool),
		Auth: s.Authenticator, Clock: system.Clock{}, Logger: log, Legacy429ForLimits: s.Legacy429,
		Ready: ready, Metrics: apiMetrics, RequestTimeout: s.RequestTimeout,
		Extra: slices.Concat([]resthandler.Route{{Method: http.MethodPost, Path: webhookhttp.Path, Surface: resthandler.Webhook, Handler: door}}, hostRoutes, entRoutes, feedRoutes),
	})
	if err != nil {
		return nil, err
	}
	rpc, err := grpcserver.New(engine, engine)
	if err != nil {
		return nil, err
	}

	tlsCfg, err := serverTLS(s)
	if err != nil {
		return nil, err
	}
	serverLog := slog.NewLogLogger(log.Handler(), slog.LevelWarn) // the server's own complaints are lines like any other
	svc.http = &http.Server{
		Handler: handler, TLSConfig: tlsCfg, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: httpWriteTimeout, IdleTimeout: 2 * time.Minute, ErrorLog: serverLog,
	}
	if s.MetricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", metricsHandler)
		svc.metrics = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: httpWriteTimeout, IdleTimeout: 2 * time.Minute, ErrorLog: serverLog}
	}
	svc.grpc = grpc.NewServer(grpcOptions(s.Authenticator, log, tlsCfg)...)
	rpc.Register(svc.grpc)
	entRPC.Register(svc.grpc)
	svc.health = health.NewServer()
	healthpb.RegisterHealthServer(svc.grpc, grpcHealth{Server: svc.health, ready: ready})
	ok = true
	return svc, nil
}

// The bounds of one gRPC connection. A connection is aged out so that the balancer in front spreads callers again after a
// rollout, and a caller that pings to keep its connection open is not disconnected for it (the library's default refuses
// more than one ping in five minutes).
const (
	grpcMaxStreams      = 1024             // calls one connection multiplexes; the next waits
	grpcMinClientPing   = 10 * time.Second // the most often a caller may ping
	grpcPingAfter       = 2 * time.Minute  // the server pings a connection that has been silent this long,
	grpcPingTimeout     = 20 * time.Second // and drops it if nothing answers
	grpcMaxConnIdle     = 15 * time.Minute
	grpcMaxConnAge      = 30 * time.Minute
	grpcMaxConnAgeGrace = time.Minute // longer than a request may take, so ageing a connection cuts no call
)

// grpcOptions is how paymentd serves gRPC: a panic becomes one failed call whatever raised it, then the caller is
// authenticated.
func grpcOptions(a auth.Authenticator, log *slog.Logger, tlsCfg *tls.Config) []grpc.ServerOption {
	opts := []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(grpcserver.RecoveryInterceptor(log), openProbes(grpcserver.AuthInterceptor(a, log))),
		grpc.MaxConcurrentStreams(grpcMaxStreams),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: grpcMinClientPing, PermitWithoutStream: true}),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time: grpcPingAfter, Timeout: grpcPingTimeout,
			MaxConnectionIdle: grpcMaxConnIdle, MaxConnectionAge: grpcMaxConnAge, MaxConnectionAgeGrace: grpcMaxConnAgeGrace,
		}),
	}
	if tlsCfg != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(tlsCfg)))
	}
	return opts
}

// serverTLS is the listeners' TLS configuration, or nil when none is configured. Callers are asked for a
// certificate and one that is offered is verified against the private CA; whether a call needs one is the
// authenticator's decision, so a probe with none can still reach /healthz and /readyz.
func serverTLS(s settings) (*tls.Config, error) {
	if s.TLSCertFile == "" {
		return nil, nil
	}
	cert, err := tls.LoadX509KeyPair(s.TLSCertFile, s.TLSKeyFile)
	if err != nil {
		return nil, fmt.Errorf("PAYMENT_TLS_CERT_FILE / PAYMENT_TLS_KEY_FILE: %w", err)
	}
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	if s.Auth == authMTLS {
		pem, err := os.ReadFile(s.TLSClientCAFile)
		if err != nil {
			return nil, fmt.Errorf("PAYMENT_TLS_CLIENT_CA_FILE: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("PAYMENT_TLS_CLIENT_CA_FILE holds no PEM certificate")
		}
		cfg.ClientCAs, cfg.ClientAuth = pool, tls.VerifyClientCertIfGiven
	}
	return cfg, nil
}

// listen opens a TCP address, or a unix socket for "unix:/path".
func listen(addr string) (net.Listener, error) {
	if path, ok := strings.CutPrefix(addr, "unix:"); ok {
		_ = os.Remove(path) // a socket left by a process that did not stop cleanly
		return (&net.ListenConfig{}).Listen(context.Background(), "unix", path)
	}
	return (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
}

func describe(ln net.Listener) string {
	if ln.Addr().Network() == "unix" {
		return "unix:" + ln.Addr().String()
	}
	return ln.Addr().String()
}
