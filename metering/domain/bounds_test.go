package domain_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/truongpx396/intel-payment/metering/domain"
)

// Every identifier a caller sends is stored, indexed or used as a key somewhere. One the books cannot index
// is the worst of them: the hot tier debits it, and the writer can then never book it. So each has a limit,
// and it is refused at the door, before anything moves.

var boundScope = domain.Scope{Realm: "t1", Kind: "workspace", ID: "w1"}

func boundEvent() domain.Event {
	return domain.Event{Scope: boundScope, Resource: "llm.chat", RateKey: "gpt", IdemKey: "k1", OccurredAt: time.Unix(1_700_000_000, 0)}
}

func pairs(n int, value string) map[string]string {
	m := map[string]string{}
	for i := range n {
		m["k"+strconv.Itoa(i)] = value
	}
	return m
}

func long(n int) string { return strings.Repeat("x", n) }

func refused(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("%s must be refused as invalid, got %v", what, err)
	}
}

func TestAnEventsIdentifiersAreBounded(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(*domain.Event){
		"an idem_key over 512 bytes":     func(e *domain.Event) { e.IdemKey = long(513) },
		"an idem_key with a NUL":         func(e *domain.Event) { e.IdemKey = "a\x00b" },
		"an idem_key with a newline":     func(e *domain.Event) { e.IdemKey = "a\nb" },
		"an idem_key that is not UTF-8":  func(e *domain.Event) { e.IdemKey = "a\xff" },
		"a rate_key over 128 bytes":      func(e *domain.Event) { e.RateKey = long(129) },
		"a resource over 128 bytes":      func(e *domain.Event) { e.Resource = long(129) },
		"a resource with a control byte": func(e *domain.Event) { e.Resource = "a\tb" },
		"a subject kind over 64 bytes":   func(e *domain.Event) { e.Subjects = domain.Subjects{long(65): "u"} },
		"a subject id over 256 bytes":    func(e *domain.Event) { e.Subjects = domain.Subjects{"user": long(257)} },
		"a subject id with a NUL":        func(e *domain.Event) { e.Subjects = domain.Subjects{"user": "u\x00"} },
		"more than 16 subjects":          func(e *domain.Event) { e.Subjects = domain.Subjects(pairs(17, "v")) },
		"more than 32 quantities": func(e *domain.Event) {
			e.Quantities = make([]domain.Quantity, 33)
			for i := range e.Quantities {
				e.Quantities[i] = domain.Quantity{Unit: "in"}
			}
		},
		"a unit over 64 bytes":            func(e *domain.Event) { e.Quantities = []domain.Quantity{{Unit: domain.Unit(long(65)), Amount: 1}} },
		"more than 32 attributes":         func(e *domain.Event) { e.Attributes = pairs(33, "v") },
		"an attribute name over 64 bytes": func(e *domain.Event) { e.Attributes = map[string]string{long(65): "v"} },
		"an attribute value over 1 KiB":   func(e *domain.Event) { e.Attributes = map[string]string{"k": long(1025)} },
		"an attribute value with a NUL":   func(e *domain.Event) { e.Attributes = map[string]string{"k": "\x00"} },
	} {
		e := boundEvent()
		spoil(&e)
		refused(t, name, e.Validate())
	}

	// At the limit is allowed: the limits are inclusive.
	e := boundEvent()
	e.IdemKey, e.RateKey, e.Resource = long(512), long(128), long(128)
	e.Subjects = domain.Subjects{long(64): long(256)}
	e.Attributes = map[string]string{long(64): long(1024)}
	e.Quantities = []domain.Quantity{{Unit: domain.Unit(long(64)), Amount: 1}}
	if err := e.Validate(); err != nil {
		t.Errorf("identifiers exactly at their limits are valid: %v", err)
	}
	e = boundEvent()
	e.Subjects, e.Attributes = domain.Subjects(pairs(16, "v")), pairs(32, "v")
	if err := e.Validate(); err != nil {
		t.Errorf("16 subjects and 32 attributes are valid: %v", err)
	}
}

func TestAGrantATransferAndAChargeAreBounded(t *testing.T) {
	t.Parallel()
	grant := domain.Grant{Scope: boundScope, Amount: 1, IdemKey: "k", Reason: "purchase"}
	transfer := domain.Transfer{From: boundScope, To: domain.Scope{Realm: "t1", Kind: "workspace", ID: "w2"}, Amount: 1, IdemKey: "k"}
	charge := domain.Charge{Scope: boundScope, Amount: 1, IdemKey: "k"}

	g := grant
	g.IdemKey = long(513)
	refused(t, "a grant's idem_key over 512 bytes", g.Validate())
	g = grant
	g.Reason = long(129)
	refused(t, "a grant's reason over 128 bytes", g.Validate())
	g = grant
	g.SourceKey, g.Amount = long(513), -1
	refused(t, "a grant's source_key over 512 bytes", g.Validate())
	g = grant
	g.Ref = map[string]string{"k": long(1025)}
	refused(t, "a grant's ref value over 1 KiB", g.Validate())

	x := transfer
	x.IdemKey = long(513)
	refused(t, "a transfer's idem_key over 512 bytes", x.Validate())
	x = transfer
	x.Reason = "a\x00"
	refused(t, "a transfer's reason with a NUL", x.Validate())
	x = transfer
	x.Ref = pairs(33, "v")
	refused(t, "a transfer with more than 32 refs", x.Validate())

	c := charge
	c.IdemKey = long(513)
	refused(t, "a charge's idem_key over 512 bytes", c.Validate())
	c = charge
	c.RateKey = long(129)
	refused(t, "a charge's rate_key over 128 bytes", c.Validate())
	c = charge
	c.Subjects = domain.Subjects{"job": long(257)}
	refused(t, "a charge's job over 256 bytes", c.Validate())

	// The keys the service builds itself must stay inside the limits: an auto top-up's carries the whole scope.
	g = grant
	g.IdemKey = "recharge:" + strings.Repeat("r", 64) + "/" + strings.Repeat("k", 32) + ":" + long(256) + ":2026-12-31:99"
	if err := g.Validate(); err != nil {
		t.Errorf("the longest key the service itself builds (%d bytes) must be accepted: %v", len(g.IdemKey), err)
	}
}

// FuzzAnIdemKeyIsValidExactlyWhenItCanBeBooked holds the bound to an independent statement of it.
func FuzzAnIdemKeyIsValidExactlyWhenItCanBeBooked(f *testing.F) {
	for _, seed := range []string{"", "k", long(512), long(513), "é" + long(510), "é" + long(511), "a\x00", "a\x1f", "a\x7f", "a\u0085", "a\xff", "日本語"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, key string) {
		want := len(key) >= 1 && len(key) <= 512 && utf8.ValidString(key) && !strings.ContainsFunc(key, unicode.IsControl)
		e := boundEvent()
		e.IdemKey = key
		if err := e.Validate(); (err == nil) != want {
			t.Fatalf("idem_key of %d bytes %q: valid=%v, want %v (%v)", len(key), key, err == nil, want, err)
		}
	})
}
