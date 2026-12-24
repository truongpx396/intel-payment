//go:build integration

package integration

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
)

// What paymentd writes is collected as JSON lines. The HTTP server's own complaints (a failed handshake, a broken
// connection) are lines like any other, not text in another format that a collector drops or misreads.
func TestTheHTTPServersOwnErrorsAreLoggedAsEveryOtherLineIs(t *testing.T) {
	t.Parallel()
	pki := newPKI(t)
	realm, dsn := seededRealm(t)
	d := startPaymentd(t, paymentdEnv(realm, dsn, "PAYMENT_TLS_CERT_FILE", pki.serverCert, "PAYMENT_TLS_KEY_FILE", pki.serverKey))
	addr := d.listening(t, "http")

	conn, err := net.Dial("tcp", addr)
	must(t, err)
	_, err = conn.Write([]byte("this is not a handshake\r\n\r\n"))
	must(t, err)
	must(t, conn.Close())

	eventually(t, 10*time.Second, "the failed handshake to be logged", func() bool {
		return strings.Contains(d.logs.String(), "TLS handshake error")
	})
	for _, line := range strings.Split(strings.TrimSpace(d.logs.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("not a JSON log line: %q", line)
		}
	}
}
