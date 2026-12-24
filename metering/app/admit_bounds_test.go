package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/truongpx396/intel-payment/metering/domain"
)

// Admit takes identifiers too: they key counters in the hot tier and label metrics.
func TestAnAdmitsIdentifiersAreBounded(t *testing.T) {
	t.Parallel()
	over := strings.Repeat("x", 129)
	many := make([]domain.Limit, 17)
	for i := range many {
		many[i] = domain.Limit{Name: strings.Repeat("n", i+1), Unit: domain.CreditUnit, Window: domain.Job, Max: 1}
	}
	for name, req := range map[string]domain.AdmitRequest{
		"a resource over 128 bytes": {Resource: over},
		"a subject id over 256":     {Subjects: domain.Subjects{"user": strings.Repeat("x", 257)}},
		"a limit name over 64":      {Limits: []domain.Limit{{Name: strings.Repeat("x", 65), Unit: domain.CreditUnit, Window: domain.Balance}}},
		"a limit name with a NUL":   {Limits: []domain.Limit{{Name: "a\x00", Unit: domain.CreditUnit, Window: domain.Balance}}},
		"more than 16 limits":       {Limits: many},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, rigOpt{})
			_, err := r.m.Admit(context.Background(), ws, req)
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("must be refused as invalid before the hot tier is asked, got %v", err)
			}
			if len(r.bal.admitted) != 0 {
				t.Fatal("the hot tier was asked")
			}
		})
	}
}
