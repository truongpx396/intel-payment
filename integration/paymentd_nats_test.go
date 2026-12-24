//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/truongpx396/intel-payment/internal/chaos"
)

// A bus that has gone away is said out loud, and so is its return: a service that loses NATS keeps answering, so its log
// is where an operator finds out that nothing is reaching the hosts that consume it.
func TestPaymentdSaysWhenItLosesNATSAndWhenItHasItBack(t *testing.T) {
	t.Parallel()
	realm, dsn := seededRealm(t)
	proxy, err := chaos.NewProxy(strings.TrimPrefix(natsSrv.URL, "nats://"))
	must(t, err)
	t.Cleanup(proxy.Close)
	prefix := fmt.Sprintf("pdnats%d", seq.Add(1))
	d := startPaymentd(t, paymentdEnv(realm, dsn, "PAYMENT_BUS", "nats_jetstream", "PAYMENT_BUS_URL", "nats://"+proxy.Addr(), "PAYMENT_SUBJECT_PREFIX", prefix))
	awaitReady(t, d, &http.Client{Timeout: 10 * time.Second}, d.httpURL(t))

	says := func(what, msg string) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); !strings.Contains(d.logs.String(), msg); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s, and the log says nothing of it (want %q)", what, msg)
			}
		}
	}
	proxy.Cut()
	says("NATS is gone", "the NATS connection was lost")
	proxy.Restore()
	says("NATS is back", "the NATS connection is back")
}
