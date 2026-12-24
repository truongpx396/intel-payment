package paypal

import (
	"net/url"
	"strings"
	"sync"
	"time"
)

// The webhook route is anyone's to post to, and PayPal is the only one who can say whether a delivery is genuine. So what a
// sender can spend of this deployment's calls to PayPal is rationed, and what PayPal cannot have sent is refused first.

// DefaultVerifyPerSecond is how many deliveries of one account are sent to PayPal to be verified each second, sustained.
const DefaultVerifyPerSecond = 10

// verifyBurstSeconds is how many seconds' worth of verifications an account may ask for at once.
const verifyBurstSeconds = 5

// signingAlgorithm is the one PayPal signs a delivery with.
const signingAlgorithm = "SHA256withRSA"

// fromPayPal reports whether a delivery's certificate is where PayPal serves one: https, on paypal.com or under it.
func fromPayPal(certURL string) bool {
	u, err := url.Parse(certURL)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "paypal.com" || strings.HasSuffix(host, ".paypal.com")
}

// budget rations calls by account. It is the generic cell rate algorithm: one instant per account, whole durations, and
// an account nobody has asked about for a while owes nothing.
type budget struct {
	every time.Duration // what one call costs
	ahead time.Duration // how far ahead of now an account's spending may run

	mu   sync.Mutex
	paid map[string]time.Time // when each account's calls so far are paid back
}

func newBudget(perSecond int) *budget {
	every := time.Second / time.Duration(perSecond)
	return &budget{every: every, ahead: every * time.Duration(perSecond*verifyBurstSeconds-1), paid: map[string]time.Time{}}
}

// spend takes one call from account's budget, or reports that there is none.
func (b *budget) spend(account string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	from := b.paid[account]
	if from.Before(now) {
		from = now
	}
	if from.Sub(now) > b.ahead {
		return false
	}
	b.paid[account] = from.Add(b.every)
	return true
}
