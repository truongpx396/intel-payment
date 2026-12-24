package app_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/truongpx396/intel-payment/billing/contracts"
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
