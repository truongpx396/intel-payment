package wiring

import (
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/truongpx396/intel-payment/metering/ports"
)

// Watch is what a bus connection reports to. Every field may be left out.
type Watch struct {
	Log     *slog.Logger  // default: slog.Default()
	Metrics ports.Metrics // default: none
	// Closed is called if the connection is closed for good while the process still wants it.
	Closed func()
}

// The reconnect policy of the NATS connection: for as long as the process runs, two seconds apart, with jitter so that a
// server coming back is not met by every instance at once. The library's own default gives up after sixty attempts, two
// minutes or so, and closes the connection for good.
const (
	natsReconnectWait      = 2 * time.Second
	natsReconnectJitter    = 500 * time.Millisecond
	natsReconnectJitterTLS = 2 * time.Second
)

// natsOptions is how the process dials NATS. stopping is set before the process closes the connection itself, which is
// no news.
func natsOptions(w Watch, stopping *atomic.Bool) []nats.Option {
	if w.Log == nil {
		w.Log = slog.Default()
	}
	saw := func(event string) {
		if w.Metrics != nil {
			w.Metrics.Count(ports.MetricBusConnection, 1, ports.Labels{"event": event})
		}
	}
	return []nats.Option{
		nats.Name("intel-payment"),
		nats.Timeout(5 * time.Second),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(natsReconnectWait),
		nats.ReconnectJitter(natsReconnectJitter, natsReconnectJitterTLS),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if !stopping.Load() {
				saw("disconnected")
				w.Log.Warn("the NATS connection was lost; hosts that consume the bus hear nothing until it is back", "error", err)
			}
		}),
		nats.ReconnectHandler(func(*nats.Conn) {
			saw("reconnected")
			w.Log.Info("the NATS connection is back")
		}),
		nats.ClosedHandler(func(c *nats.Conn) {
			if stopping.Load() {
				return
			}
			saw("closed")
			w.Log.Error("the NATS connection is closed for good; restart the process", "error", c.LastError())
			if w.Closed != nil {
				w.Closed()
			}
		}),
	}
}
