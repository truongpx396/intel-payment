//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/truongpx396/intel-payment/events"
	"github.com/truongpx396/intel-payment/events/adapters/driven/postgres"
	"github.com/truongpx396/intel-payment/internal/pgtest"
	mcontracts "github.com/truongpx396/intel-payment/metering/contracts"
)

// event_deliveries is the busiest table here: a statement that names one delivery reaches it by its primary key, at any
// size, and an id that is not a UUID is still only "not found".
func TestADeliveryIsFoundByItsPrimaryKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tr := pgtest.Traced(t, pg.NewDB(t))
	s := postgres.NewStore(tr.Pool, mcontracts.NewFakeClock(time.Now()))
	const absent = "0190b6a0-0000-7000-8000-000000000000"
	// A backlog whose deliveries all fall due at one instant, so that the only index that narrows anything is the one on id.
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, seed := range []string{
		`INSERT INTO event_endpoints (realm, url, secret_ref, event_types) VALUES ('acme', 'https://example.com/hook', 'env:HOOK', '{credits.low}')`,
		`INSERT INTO outbound_events (id, realm, type, payload, source) SELECT gen_random_uuid(), 'acme', 'credits.low', '{}', 's' || n FROM generate_series(1, 2000) n`,
		`INSERT INTO event_deliveries (event_id, endpoint_id, next_attempt_at) SELECT e.id, p.id, '2030-01-01Z' FROM outbound_events e, event_endpoints p`,
		`ANALYZE event_deliveries`,
	} {
		if _, err := tr.Pool.Exec(ctx, seed); err != nil {
			t.Fatal(err)
		}
	}
	tr.Forget()

	for _, id := range []string{absent, "not-a-uuid", ""} {
		if err := s.Delivered(ctx, id, 200, at); !errors.Is(err, events.ErrNotFound) {
			t.Fatalf("Delivered(%q) = %v, want ErrNotFound", id, err)
		}
		if err := s.Failed(ctx, id, at, events.Failure{Next: at}); !errors.Is(err, events.ErrNotFound) {
			t.Fatalf("Failed(%q) = %v, want ErrNotFound", id, err)
		}
		if err := s.Redeliver(ctx, id, at); !errors.Is(err, events.ErrNotFound) {
			t.Fatalf("Redeliver(%q) = %v, want ErrNotFound", id, err)
		}
	}

	checked, unkeyed := tr.Unkeyed(t, "event_deliveries", "id")
	if checked == 0 {
		t.Fatal("no statement on event_deliveries was recorded: the check checked nothing")
	}
	for _, sql := range unkeyed {
		t.Errorf("reads the whole table to find one delivery: %s", sql)
	}
}
