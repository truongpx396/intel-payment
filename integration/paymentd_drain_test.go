//go:build integration

package integration

import (
	"net/http"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// A balancer learns that an instance is going some seconds after the instance does. Told to wait, paymentd first says so,
// on /readyz and on the gRPC health service, while it goes on serving what it is still sent, and only then stops.
func TestPaymentdSaysItIsStoppingBeforeItStops(t *testing.T) {
	t.Parallel()
	const delay = 5 * time.Second
	realm, dsn := seededRealm(t)
	d := startPaymentd(t, paymentdEnv(realm, dsn, "PAYMENT_SHUTDOWN_DELAY", delay.String()))
	base, grpcAddr := d.httpURL(t), d.listening(t, "grpc")
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}} // a new connection each time, as a new caller makes
	awaitReady(t, d, c, base)

	conn, err := grpc.NewClient(grpcAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	// A probe carries no token.
	health := func() (healthpb.HealthCheckResponse_ServingStatus, error) {
		res, err := healthpb.NewHealthClient(conn).Check(t.Context(), &healthpb.HealthCheckRequest{})
		return res.GetStatus(), err
	}
	if status, err := health(); err != nil || status != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("gRPC health of a ready service = %v, %v; want SERVING", status, err)
	}

	signalled := time.Now()
	must(t, d.cmd.Process.Signal(syscall.SIGTERM))

	for deadline := signalled.Add(2 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		res, err := c.Get(base + "/readyz")
		if err != nil {
			t.Fatalf("/readyz after SIGTERM: %v; a balancer that has not heard yet is being refused", err)
		}
		_ = res.Body.Close()
		if res.StatusCode == http.StatusServiceUnavailable {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("/readyz still answers %d, 2 s after SIGTERM: nothing tells the balancer to stop sending", res.StatusCode)
		}
	}
	if status, err := health(); err != nil || status != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("gRPC health of a stopping service = %v, %v; want NOT_SERVING", status, err)
	}
	if code, body := httpDo(t, c, "GET", base+"/v1/admin/operations/00000000-0000-0000-0000-000000000000", serviceToken, ""); code != http.StatusNotFound {
		t.Fatalf("a call during the delay = %d %s; want it served as ever", code, body)
	}

	if code := d.waitExit(t, delay+15*time.Second); code != 0 {
		t.Fatalf("paymentd exited %d; logs:\n%s", code, d.logs.String())
	}
	if took := time.Since(signalled); took < delay {
		t.Fatalf("paymentd stopped after %v, before the %v it was told to wait", took, delay)
	}
}
