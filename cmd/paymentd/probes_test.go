package main

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/truongpx396/intel-payment/metering/ports"
)

type ready struct{}

func (ready) Check(context.Context) ports.ReadyReport { return ports.ReadyReport{Migrations: "head"} }

// What only this process knows — a bus connection closed for good, a stop in progress — takes it out of rotation.
func TestAFlagTurnsAReadyServiceAway(t *testing.T) {
	t.Parallel()
	down := &atomic.Bool{}
	f := flagged{Readiness: ready{}, why: "the NATS connection is closed", on: down}
	if rep := f.Check(t.Context()); !rep.Ready() {
		t.Fatalf("not ready before anything happened: %v", rep.Problems)
	}
	down.Store(true)
	if rep := f.Check(t.Context()); rep.Ready() || len(rep.Problems) != 1 || rep.Problems[0] != f.why {
		t.Fatalf("problems = %v, want the one reason", rep.Problems)
	}
}
