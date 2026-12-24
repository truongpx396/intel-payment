//go:build integration

package integration

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	meteringv1 "github.com/truongpx396/intel-payment/api/meteringv1"
	"github.com/truongpx396/intel-payment/metering/domain"
)

// collector is an OTLP/HTTP trace receiver that keeps what it is sent.
type collector struct {
	*httptest.Server
	mu    sync.Mutex
	spans []*tracepb.Span
}

func newCollector(t *testing.T) *collector {
	t.Helper()
	c := &collector{}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req coltracepb.ExportTraceServiceRequest
		if r.URL.Path != "/v1/traces" || proto.Unmarshal(b, &req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, rs := range req.GetResourceSpans() {
			for _, ss := range rs.GetScopeSpans() {
				c.spans = append(c.spans, ss.GetSpans()...)
			}
		}
	}))
	t.Cleanup(c.Close)
	return c
}

// of is the names of the spans of one trace, by kind.
func (c *collector) of(trace string, kind tracepb.Span_SpanKind) (names []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.spans {
		if hex.EncodeToString(s.GetTraceId()) == trace && s.GetKind() == kind {
			names = append(names, s.GetName())
		}
	}
	return names
}

// Told where to send them, paymentd joins a caller's trace: the request, what it asked of Redis and of Postgres, and
// the lines it logged on the way all carry the caller's trace id.
func TestPaymentdJoinsTheCallersTrace(t *testing.T) {
	t.Parallel()
	col := newCollector(t)
	realm, dsn := seededRealm(t)
	sc := domain.Scope{Realm: domain.Realm(realm), Kind: "workspace", ID: fmt.Sprintf("w-%d", seq.Add(1))}
	openScope(t, redis.Addr, realm, dsn, sc)
	d := startPaymentd(t, paymentdEnv(realm, dsn, "PAYMENT_OTLP_ENDPOINT", col.URL))
	c := &http.Client{Timeout: 10 * time.Second}
	base := d.httpURL(t)
	awaitReady(t, d, c, base)

	const admit, record, rpc = "0af7651916cd43dd8448eb211c80319c", "1af7651916cd43dd8448eb211c80319c", "2af7651916cd43dd8448eb211c80319c"
	parent := func(trace string) string { return "00-" + trace + "-b7ad6b7169203331-01" }
	scopeJSON := fmt.Sprintf(`{"kind":%q,"id":%q}`, sc.Kind, sc.ID)
	if code, body := httpDo(t, c, "POST", base+"/v1/admit", serviceToken, `{"scope":`+scopeJSON+`,"resource":"llm.chat"}`, "traceparent", parent(admit)); code != 402 {
		t.Fatalf("admit on an empty scope = %d %s", code, body)
	}
	unpriced := `{"scope":` + scopeJSON + `,"resource":"llm.chat","rate_key":"nobody","occurred_at":"` + time.Now().UTC().Format(time.RFC3339Nano) + `","quantities":[{"unit":"in","amount":1}]}`
	if code, body := httpDo(t, c, "POST", base+"/v1/record", serviceToken, unpriced, "traceparent", parent(record), "Idempotency-Key", "r-1"); code != 422 {
		t.Fatalf("record of an unknown rate key = %d %s", code, body)
	}
	conn, err := grpc.NewClient(d.listening(t, "grpc"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+serviceToken, "traceparent", parent(rpc))
	_, err = meteringv1.NewMeteringClient(conn).GetBalance(ctx, &meteringv1.BalanceRequest{Scope: &meteringv1.Scope{Kind: sc.Kind, Id: sc.ID}})
	must(t, err)

	must(t, d.cmd.Process.Signal(syscall.SIGTERM)) // what is buffered is sent before the process ends
	if code := d.waitExit(t, 30*time.Second); code != 0 {
		t.Fatalf("exit %d", code)
	}

	if got := col.of(admit, tracepb.Span_SPAN_KIND_SERVER); !slices.Equal(got, []string{"POST /v1/admit"}) {
		t.Fatalf("server spans of the admit's trace: %q", got)
	}
	if got := col.of(rpc, tracepb.Span_SPAN_KIND_SERVER); len(got) != 1 || !strings.Contains(got[0], "GetBalance") {
		t.Fatalf("server spans of the gRPC call's trace: %q", got)
	}
	calls := col.of(admit, tracepb.Span_SPAN_KIND_CLIENT)
	for _, want := range []string{"redis ", "postgres "} {
		if !slices.ContainsFunc(calls, func(n string) bool { return strings.HasPrefix(n, want) }) {
			t.Errorf("no %sspan in the admit's trace; it has %q", want, calls)
		}
	}
	var logged bool
	for _, line := range strings.Split(d.logs.String(), "\n") {
		var rec struct {
			Msg   string `json:"msg"`
			Trace string `json:"trace_id"`
			Span  string `json:"span_id"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && strings.HasPrefix(rec.Msg, "usage could not be priced") {
			logged = rec.Trace == record && len(rec.Span) == 16
		}
	}
	if !logged {
		t.Errorf("the line logged while recording does not carry the trace it belongs to:\n%s", d.logs.String())
	}
}
