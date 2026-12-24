// Package tracing joins a binary's calls to its callers' traces. It is off unless a collector is named
// (PAYMENT_OTLP_ENDPOINT), and nothing below cmd knows about it: the transports, the Redis client and the Postgres pool
// are instrumented from outside. A nil *Tracing is "off", and every method of it may be called.
package tracing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc/filters"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
)

// Tracing sends one process's spans to a collector.
type Tracing struct {
	provider *sdktrace.TracerProvider
	tracer   trace.Tracer
}

// Start sends spans to endpoint over OTLP/HTTP, keeping ratio of the traces that start here; a caller's own decision is
// honoured. An empty endpoint is off. A collector that cannot be reached is warned about and never slows a call.
func Start(ctx context.Context, service, version, endpoint string, ratio float64, log *slog.Logger) (*Tracing, error) {
	if endpoint == "" {
		return nil, nil
	}
	exporter, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(endpoint))
	if err != nil {
		return nil, fmt.Errorf("tracing: %w", err)
	}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { log.Warn("tracing", "error", err.Error()) }))
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", service), attribute.String("service.version", version))),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))),
	)
	return &Tracing{provider: provider, tracer: provider.Tracer("intel-payment")}, nil
}

// Shutdown sends what is buffered.
func (t *Tracing) Shutdown(ctx context.Context) error {
	if t == nil {
		return nil
	}
	return t.provider.Shutdown(ctx)
}

// Route gives one HTTP route a server span, named for the route and not for the path, which carries ids. A public route
// (a webhook) starts a trace of its own rather than joining one a stranger asked for.
func (t *Tracing) Route(name string, public bool, h http.Handler) http.Handler {
	if t == nil {
		return h
	}
	opts := []otelhttp.Option{
		otelhttp.WithTracerProvider(t.provider), otelhttp.WithPropagators(propagation.TraceContext{}),
		otelhttp.WithSpanNameFormatter(func(string, *http.Request) string { return name }),
	}
	if public {
		opts = append(opts, otelhttp.WithPublicEndpointFn(func(*http.Request) bool { return true }))
	}
	return otelhttp.NewHandler(h, name, opts...)
}

// GRPC gives every call a server span, the health probes apart.
func (t *Tracing) GRPC() []grpc.ServerOption {
	if t == nil {
		return nil
	}
	return []grpc.ServerOption{grpc.StatsHandler(otelgrpc.NewServerHandler(
		otelgrpc.WithTracerProvider(t.provider), otelgrpc.WithPropagators(propagation.TraceContext{}),
		otelgrpc.WithFilter(filters.Not(filters.HealthCheck())),
	))}
}

// child starts a span for work done inside a traced call. Outside one (a poll, a tick) it starts nothing: a trace that
// begins at a Redis command says nothing about what it was for.
func (t *Tracing) child(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx, nil
	}
	return t.tracer.Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
}

func end(span trace.Span, err error) {
	if span == nil {
		return
	}
	if err != nil && !errors.Is(err, goredis.Nil) && !errors.Is(err, pgx.ErrNoRows) {
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}

// Redis traces the commands of a client. A span names the command and never its keys or arguments.
func (t *Tracing) Redis(c goredis.UniversalClient) {
	if t != nil {
		c.AddHook(redisHook{t})
	}
}

type redisHook struct{ t *Tracing }

func (redisHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func (h redisHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		ctx, span := h.t.child(ctx, "redis "+cmd.Name(), attribute.String("db.system.name", "redis"))
		err := next(ctx, cmd)
		end(span, err)
		return err
	}
}

func (h redisHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		ctx, span := h.t.child(ctx, "redis pipeline", attribute.String("db.system.name", "redis"), attribute.Int("db.operation.batch.size", len(cmds)))
		err := next(ctx, cmds)
		end(span, err)
		return err
	}
}

// Postgres traces the statements of a pool. A span carries the statement's text, whose values are all parameters, and
// never the values.
func (t *Tracing) Postgres(cfg *pgxpool.Config) {
	if t != nil {
		cfg.ConnConfig.Tracer = pgTracer{t}
	}
}

type pgTracer struct{ t *Tracing }

type pgSpan struct{}

func (p pgTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	verb, _, _ := strings.Cut(strings.TrimSpace(d.SQL), " ")
	verb, _, _ = strings.Cut(verb, "\n")
	ctx, span := p.t.child(ctx, "postgres "+strings.ToUpper(verb), attribute.String("db.system.name", "postgresql"), attribute.String("db.query.text", d.SQL))
	return context.WithValue(ctx, pgSpan{}, span)
}

func (pgTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	span, _ := ctx.Value(pgSpan{}).(trace.Span)
	end(span, d.Err)
}

func (p pgTracer) TraceBatchStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceBatchStartData) context.Context {
	ctx, span := p.t.child(ctx, "postgres batch", attribute.String("db.system.name", "postgresql"), attribute.Int("db.operation.batch.size", d.Batch.Len()))
	return context.WithValue(ctx, pgSpan{}, span)
}

func (pgTracer) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}

func (pgTracer) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceBatchEndData) {
	span, _ := ctx.Value(pgSpan{}).(trace.Span)
	end(span, d.Err)
}

// LogHandler adds the trace and span of a call to the lines logged with its context. Where nothing is traced it adds
// nothing.
func LogHandler(h slog.Handler) slog.Handler { return logHandler{h} }

type logHandler struct{ slog.Handler }

func (h logHandler) Handle(ctx context.Context, r slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		r.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	return h.Handler.Handle(ctx, r)
}

func (h logHandler) WithAttrs(a []slog.Attr) slog.Handler { return logHandler{h.Handler.WithAttrs(a)} }
func (h logHandler) WithGroup(name string) slog.Handler   { return logHandler{h.Handler.WithGroup(name)} }
