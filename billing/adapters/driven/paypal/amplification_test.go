package paypal_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/truongpx396/intel-payment/billing/domain"
)

// The webhook route takes anyone's post, and PayPal is the only one who can say whether it is genuine: without a budget a
// sender who knows the route spends this deployment's calls to PayPal as fast as they can type, until PayPal rate-limits
// it and every genuine delivery waits behind the forgeries.
func TestForgeriesSpendOnlyABudgetOfVerifyCalls(t *testing.T) {
	t.Parallel()
	p, fx := setup(t) // the clock does not move: nothing is paid back while the flood arrives
	body, good := fx.SignedPaymentSucceeded()
	forged := good.Clone()
	forged.Set("PAYPAL-TRANSMISSION-SIG", "made up")
	const sent = 500
	for range sent {
		if _, err := p.VerifyWebhook(ctx(), fx.Account(), body, forged); err == nil {
			t.Fatal("a forged delivery verified")
		}
	}
	if n := fx.Count(http.MethodPost, verifyPath); n > 100 {
		t.Fatalf("%d forgeries made %d calls to PayPal at one instant", sent, n)
	}
}

// PayPal signs with SHA256withRSA and serves its certificate from its own domain. A delivery that says otherwise is refused
// without asking PayPal anything.
func TestADeliveryThatPayPalCannotHaveSentCostsNoCall(t *testing.T) {
	t.Parallel()
	p, fx := setup(t)
	body, good := fx.SignedPaymentSucceeded()
	with := func(h, v string) http.Header {
		c := good.Clone()
		c.Set(h, v)
		return c
	}
	for name, hdr := range map[string]http.Header{
		"an algorithm PayPal does not use": with("PAYPAL-AUTH-ALGO", "none"),
		"a certificate over plain http":    with("PAYPAL-CERT-URL", "http://api.paypal.com/v1/notifications/certs/CERT-X"),
		"a certificate of someone else's":  with("PAYPAL-CERT-URL", "https://certs.example.com/CERT-X"),
		"a host that only ends the same":   with("PAYPAL-CERT-URL", "https://notpaypal.com/CERT-X"),
		"a host that only starts the same": with("PAYPAL-CERT-URL", "https://api.paypal.com.example.com/CERT-X"),
		"a name before the host":           with("PAYPAL-CERT-URL", "https://api.paypal.com@example.com/CERT-X"),
		"a certificate url that is not":    with("PAYPAL-CERT-URL", "CERT-X"),
	} {
		if _, err := p.VerifyWebhook(ctx(), fx.Account(), body, hdr); !errors.Is(err, domain.ErrInvalidSignature) {
			t.Errorf("%s: err = %v, want ErrInvalidSignature", name, err)
		}
	}
	if len(fx.Requests()) != 0 {
		t.Fatalf("PayPal was called for deliveries that could be refused on their face: %d requests", len(fx.Requests()))
	}
}
