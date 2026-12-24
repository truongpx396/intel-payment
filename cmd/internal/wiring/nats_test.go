package wiring

import (
	"sync/atomic"
	"testing"

	"github.com/nats-io/nats.go"
)

// The connection is never given up: an outage of the bus longer than the library's sixty attempts must not leave the
// process publishing to a closed connection until somebody restarts it.
func TestTheNATSConnectionReconnectsForEver(t *testing.T) {
	t.Parallel()
	o := nats.GetDefaultOptions()
	for _, opt := range natsOptions(Watch{}, &atomic.Bool{}) {
		if err := opt(&o); err != nil {
			t.Fatal(err)
		}
	}
	if o.MaxReconnect != -1 || o.ReconnectWait != natsReconnectWait || o.ClosedCB == nil || o.DisconnectedErrCB == nil || o.ReconnectedCB == nil {
		t.Fatalf("MaxReconnect = %d, ReconnectWait = %v, handlers set = %v/%v/%v: want it retried for ever and every change heard",
			o.MaxReconnect, o.ReconnectWait, o.DisconnectedErrCB != nil, o.ReconnectedCB != nil, o.ClosedCB != nil)
	}
}
