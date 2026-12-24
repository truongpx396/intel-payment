//go:build integration

package integration

import (
	"crypto/tls"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/truongpx396/intel-payment/metering/domain"
)

// Short-lived certificates are rotated under a running service. The files are what is served and what callers are
// verified against, so a rotation is picked up by the connections that follow, with no restart.
func TestRotatedCertificatesAreUsedWithoutARestart(t *testing.T) {
	t.Parallel()
	old, next := newPKI(t), newPKI(t)
	realm, dsn := seededRealm(t)
	sc := domain.Scope{Realm: domain.Realm(realm), Kind: "workspace", ID: fmt.Sprintf("w-%d", seq.Add(1))}
	openScope(t, redis.Addr, realm, dsn, sc)
	d := startPaymentd(t, paymentdEnv(realm, dsn,
		"PAYMENT_SERVICE_AUTH", "mtls", "PAYMENT_SERVICE_TOKENS", "-",
		"PAYMENT_SERVICE_CERTS", "billing:billing.internal:"+realm+":record+grant",
		"PAYMENT_TLS_CERT_FILE", old.serverCert, "PAYMENT_TLS_KEY_FILE", old.serverKey, "PAYMENT_TLS_CLIENT_CA_FILE", old.caFile))
	addr, grpcAddr := d.listening(t, "http"), d.listening(t, "grpc")
	url := fmt.Sprintf("https://%s/v1/balance?scope_kind=%s&scope_id=%s", addr, sc.Kind, sc.ID)
	// call dials anew, trusting one CA and presenting one certificate.
	call := func(p *pki) (int, error) {
		c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
			DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: p.pool, Certificates: []tls.Certificate{p.good}, MinVersion: tls.VersionTLS12},
		}}
		res, err := c.Get(url)
		if err != nil {
			return 0, err
		}
		_ = res.Body.Close()
		return res.StatusCode, nil
	}
	eventually(t, 30*time.Second, "the first certificates to be served", func() bool { code, _ := call(old); return code == 200 })

	for from, to := range map[string]string{next.serverCert: old.serverCert, next.serverKey: old.serverKey, next.caFile: old.caFile} {
		b, err := os.ReadFile(from)
		must(t, err)
		must(t, os.WriteFile(to, b, 0o600))
	}

	var last error
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		code, err := call(next)
		if code == 200 {
			break
		}
		if last = err; time.Now().After(deadline) {
			t.Fatalf("15 s after the files were replaced, the new certificates are not in use: %d %v", code, last)
		}
	}
	if code, err := call(old); err == nil && code == 200 {
		t.Fatal("a certificate from the CA that was rotated out is still let in")
	}
	// gRPC shares the listeners' TLS: it negotiates HTTP/2 and is given the new pair too.
	conn, err := grpc.NewClient(grpcAddr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: next.pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12})))
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	res, err := healthpb.NewHealthClient(conn).Check(t.Context(), &healthpb.HealthCheckRequest{})
	if err != nil || res.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("gRPC over the rotated certificates: %v %v", res.GetStatus(), err)
	}
}
