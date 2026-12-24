package envcfg_test

import (
	"strings"
	"testing"
	"time"

	billing "github.com/truongpx396/intel-payment/billing/domain"
	"github.com/truongpx396/intel-payment/cmd/internal/envcfg"
)

// R097: what the payment layer is told. The knobs are few — how far a signature's timestamp may be from now, how long
// entitlements hold after a failed payment, how often the webhook inbox is worked, how long a processed event is kept —
// and each is checked the way every other is: an unusable value stops the service at start, naming the variable, and
// never becomes a default nobody chose.

func read(env map[string]string) (envcfg.Payments, error) {
	r := envcfg.NewReader(func(k string) string { return env[k] })
	p := r.Payments()
	return p, r.Err()
}

func TestThePaymentDefaultsAreTheDocumentedOnes(t *testing.T) {
	t.Parallel()
	p, err := read(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := envcfg.Payments{WebhookTolerance: 5 * time.Minute, DunningGrace: 7 * 24 * time.Hour, WebhookTick: 5 * time.Second, EventRetention: 90 * 24 * time.Hour,
		Underpayment: billing.UnderpaymentHoldZero, PayPalVerifyPerSecond: 10, MaxParked: 1000}
	if p != want {
		t.Fatalf("defaults %+v, want %+v", p, want)
	}
}

func TestEveryPaymentVariableLandsInItsField(t *testing.T) {
	t.Parallel()
	p, err := read(map[string]string{
		"PAYMENT_WEBHOOK_TOLERANCE": "90s", "PAYMENT_DUNNING_GRACE_DAYS": "3", "PAYMENT_WEBHOOK_TICK_INTERVAL": "750ms",
		"PAYMENT_PAYMENT_EVENT_RETENTION": "30d", "PAYMENT_UNDERPAYMENT_POLICY": "hold",
		"PAYMENT_PAYPAL_VERIFY_PER_SECOND": "25", "PAYMENT_WEBHOOK_MAX_PARKED": "200",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := envcfg.Payments{WebhookTolerance: 90 * time.Second, DunningGrace: 3 * 24 * time.Hour, WebhookTick: 750 * time.Millisecond, EventRetention: 30 * 24 * time.Hour,
		Underpayment: billing.UnderpaymentHold, PayPalVerifyPerSecond: 25, MaxParked: 200}
	if p != want {
		t.Fatalf("got %+v, want %+v", p, want)
	}
}

func TestRetentionIsAcceptedInDaysAndInHours(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]time.Duration{"7d": 7 * 24 * time.Hour, "90d": 90 * 24 * time.Hour, "365d": 365 * 24 * time.Hour, "168h": 168 * time.Hour, "2160h": 2160 * time.Hour} {
		p, err := read(map[string]string{"PAYMENT_PAYMENT_EVENT_RETENTION": in})
		if err != nil || p.EventRetention != want {
			t.Errorf("%q: got %v, %v; want %v", in, p.EventRetention, err, want)
		}
	}
}

func TestAnUnusablePaymentValueStopsTheServiceNamingTheVariable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, value string }{
		// A tolerance of nothing rejects every delivery; one past an hour makes a captured delivery replayable for that long.
		{"PAYMENT_WEBHOOK_TOLERANCE", "0"}, {"PAYMENT_WEBHOOK_TOLERANCE", "0s"}, {"PAYMENT_WEBHOOK_TOLERANCE", "-5m"},
		{"PAYMENT_WEBHOOK_TOLERANCE", "five minutes"}, {"PAYMENT_WEBHOOK_TOLERANCE", "61m"}, {"PAYMENT_WEBHOOK_TOLERANCE", "2h"},
		// A grace of zero would silently become the default; days are a whole number.
		{"PAYMENT_DUNNING_GRACE_DAYS", "0"}, {"PAYMENT_DUNNING_GRACE_DAYS", "-1"}, {"PAYMENT_DUNNING_GRACE_DAYS", "7d"},
		{"PAYMENT_DUNNING_GRACE_DAYS", "1.5"}, {"PAYMENT_DUNNING_GRACE_DAYS", "366"}, {"PAYMENT_DUNNING_GRACE_DAYS", "a week"},
		// A tick of nothing spins on an idle inbox.
		{"PAYMENT_WEBHOOK_TICK_INTERVAL", "0"}, {"PAYMENT_WEBHOOK_TICK_INTERVAL", "0ms"}, {"PAYMENT_WEBHOOK_TICK_INTERVAL", "-1s"},
		{"PAYMENT_WEBHOOK_TICK_INTERVAL", "often"}, {"PAYMENT_WEBHOOK_TICK_INTERVAL", "10m"},
		// Retention must outlast a provider's redelivery: a floor of a week, and a unit.
		{"PAYMENT_PAYMENT_EVENT_RETENTION", "6d"}, {"PAYMENT_PAYMENT_EVENT_RETENTION", "0d"}, {"PAYMENT_PAYMENT_EVENT_RETENTION", "0"},
		{"PAYMENT_PAYMENT_EVENT_RETENTION", "-30d"}, {"PAYMENT_PAYMENT_EVENT_RETENTION", "90"}, {"PAYMENT_PAYMENT_EVENT_RETENTION", "forever"},
		{"PAYMENT_PAYMENT_EVENT_RETENTION", "d"}, {"PAYMENT_PAYMENT_EVENT_RETENTION", "1.5d"}, {"PAYMENT_PAYMENT_EVENT_RETENTION", "167h"},
		// How a payment below its plan's price is treated is one of three named policies. An unknown one is never replaced by a
		// default nobody chose: that is how a deployment that meant "hold" would find out it was granting.
		{"PAYMENT_UNDERPAYMENT_POLICY", "hold-all"}, {"PAYMENT_UNDERPAYMENT_POLICY", "HOLD"}, {"PAYMENT_UNDERPAYMENT_POLICY", "none"},
		{"PAYMENT_UNDERPAYMENT_POLICY", "true"}, {"PAYMENT_UNDERPAYMENT_POLICY", "hold zero"},
		// No verifications verifies nothing; a bound of nothing leaves what PayPal could not verify nowhere to wait.
		{"PAYMENT_PAYPAL_VERIFY_PER_SECOND", "0"}, {"PAYMENT_PAYPAL_VERIFY_PER_SECOND", "-1"}, {"PAYMENT_PAYPAL_VERIFY_PER_SECOND", "1001"},
		{"PAYMENT_PAYPAL_VERIFY_PER_SECOND", "2.5"}, {"PAYMENT_WEBHOOK_MAX_PARKED", "0"}, {"PAYMENT_WEBHOOK_MAX_PARKED", "lots"},
	} {
		_, err := read(map[string]string{tc.name: tc.value})
		if err == nil {
			t.Errorf("%s=%q was accepted", tc.name, tc.value)
			continue
		}
		if !strings.Contains(err.Error(), tc.name) {
			t.Errorf("%s=%q: the error does not name the variable: %v", tc.name, tc.value, err)
		}
	}
}

func TestEveryBadPaymentValueIsReportedAtOnce(t *testing.T) {
	t.Parallel()
	_, err := read(map[string]string{
		"PAYMENT_WEBHOOK_TOLERANCE": "0", "PAYMENT_DUNNING_GRACE_DAYS": "0", "PAYMENT_WEBHOOK_TICK_INTERVAL": "0", "PAYMENT_PAYMENT_EVENT_RETENTION": "1d",
	})
	if err == nil {
		t.Fatal("four bad values were accepted")
	}
	for _, name := range []string{"PAYMENT_WEBHOOK_TOLERANCE", "PAYMENT_DUNNING_GRACE_DAYS", "PAYMENT_WEBHOOK_TICK_INTERVAL", "PAYMENT_PAYMENT_EVENT_RETENTION"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s is not named, so the operator fixes one and finds the next at the next start: %v", name, err)
		}
	}
}

func TestEveryUnderpaymentPolicyIsAcceptedByItsName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]billing.UnderpaymentPolicy{
		"hold_zero": billing.UnderpaymentHoldZero, "hold": billing.UnderpaymentHold, "grant": billing.UnderpaymentGrant,
	} {
		p, err := read(map[string]string{"PAYMENT_UNDERPAYMENT_POLICY": in})
		if err != nil || p.Underpayment != want {
			t.Errorf("%q: got %q, %v; want %q", in, p.Underpayment, err, want)
		}
	}
}

// Tracing is off by default; a collector named without a path is sent to the standard one.
func TestTracingSettingsLandAndDefaultToOff(t *testing.T) {
	t.Parallel()
	for in, want := range map[[2]string]envcfg.Tracing{
		{"", ""}:                              {SampleRatio: 1},
		{"http://collector:4318", ""}:         {Endpoint: "http://collector:4318/v1/traces", SampleRatio: 1},
		{"https://c.example/otlp/v1", "0.25"}: {Endpoint: "https://c.example/otlp/v1", SampleRatio: 0.25},
	} {
		env := map[string]string{"PAYMENT_OTLP_ENDPOINT": in[0], "PAYMENT_TRACE_SAMPLE_RATIO": in[1]}
		r := envcfg.NewReader(func(k string) string { return env[k] })
		if got := r.Tracing(); got != want || r.Err() != nil {
			t.Errorf("%q: %+v, %v; want %+v", in, got, r.Err(), want)
		}
	}
}
