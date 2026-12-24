package app_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/truongpx396/intel-payment/billing/app"
	"github.com/truongpx396/intel-payment/billing/contracts"
	"github.com/truongpx396/intel-payment/billing/domain"
	"github.com/truongpx396/intel-payment/billing/ports"
	mports "github.com/truongpx396/intel-payment/metering/ports"
)

// While a provider cannot verify, what arrives is stored unread for later, and who sent it is unknown. That store is
// bounded per account: past the bound a delivery is refused with a 503, which a genuine sender retries.
func TestParkedDeliveriesAreBoundedPerAccount(t *testing.T) {
	t.Parallel()
	h := contracts.NewHarness()
	g := ingressUnderTest(t, h)
	h.Provider.SetDown(true)
	const sent, bound = 1500, 1000
	refused := 0
	for i := range sent {
		body := []byte(fmt.Sprintf(`{"id":"evt_%d"}`, i))
		res := g.Handle(contracts.Ctx(), string(contracts.ProviderName), contracts.AccountID, body, h.Provider.Sign(contracts.AccountID, body, h.Clock.Now()))
		if res.Status == http.StatusServiceUnavailable {
			refused++
		}
	}
	if n := len(h.Inbox.Rows()); n > bound || refused != sent-n {
		t.Fatalf("%d deliveries that nobody could verify: %d stored (bound %d), %d refused", sent, n, bound, refused)
	}
}

// throttled is a provider whose budget of verify calls is spent.
type throttled struct{ ports.PaymentProvider }

func (throttled) VerifyWebhook(context.Context, domain.ProviderAccount, []byte, http.Header) (domain.Event, error) {
	return domain.Event{}, domain.ErrVerificationThrottled
}

// A delivery the budget has no room for is neither accepted nor stored: the provider is told to send it again.
func TestAThrottledDeliveryIsSentBackAndStoredNowhere(t *testing.T) {
	t.Parallel()
	h := contracts.NewHarness()
	providers := h.Providers()
	providers[contracts.ProviderName] = throttled{providers[contracts.ProviderName]}
	g, err := app.NewIngress(app.IngressDeps{Providers: providers, Accounts: h.Accounts, Inbox: h.Inbox, Metrics: h.Metrics, Clock: h.Clock,
		MaxBody: contracts.MaxWebhookBody, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	res := g.Handle(t.Context(), string(contracts.ProviderName), contracts.AccountID, []byte(`{}`), http.Header{})
	if res.Status != http.StatusServiceUnavailable || res.Code != "verification_throttled" || len(h.Inbox.Rows()) != 0 {
		t.Fatalf("answer = %d %q with %d rows stored; want 503 verification_throttled and none", res.Status, res.Code, len(h.Inbox.Rows()))
	}
	if n := h.Metrics.Counter(ports.MetricWebhookRefused, mports.Labels{"provider": string(contracts.ProviderName), "reason": "throttled"}); n != 1 {
		t.Fatalf("billing_webhook_refused_total{reason=throttled} = %d, want 1", n)
	}
}
