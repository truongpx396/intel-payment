package app

import (
	"sync"
	"time"

	"github.com/truongpx396/intel-payment/metering/ports"
)

// coalesceWindow is how often one (scope, limit, kind) may publish a warning or a block. A warning
// repeats on every request past a threshold; money intents never collapse, notifications do
// (bus-subjects.md: "billing.warn and billing.blocked are coalesced; intents are not").
const coalesceWindow = time.Minute

// coalesceBound is how many publications are remembered at once. A storm over more keys than this forgets the oldest,
// which may then publish again inside its window.
const coalesceBound = 1 << 15

// coalescer suppresses repeats of an event within a window. It is per process and best effort: a
// second replica may publish once more, which the receiving side already tolerates. Every call is
// cheap however many keys there are: it is on the path of every warning and denial.
type coalescer struct {
	clock  ports.Clock
	window time.Duration
	mu     sync.Mutex
	last   map[string]struct{} // the keys in queue
	queue  []publication       // what is still remembered, oldest first
}

type publication struct {
	key string
	at  time.Time
}

func newCoalescer(c ports.Clock, w time.Duration) *coalescer {
	return &coalescer{clock: c, window: w, last: map[string]struct{}{}}
}

// allow reports whether key may publish now, and records it if so.
func (c *coalescer) allow(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now() // under the lock, so the queue is in time order
	for len(c.queue) > 0 && now.Sub(c.queue[0].at) >= c.window {
		c.forgetOldest()
	}
	if _, ok := c.last[key]; ok {
		return false
	}
	if len(c.queue) >= coalesceBound {
		c.forgetOldest()
	}
	c.last[key] = struct{}{}
	c.queue = append(c.queue, publication{key: key, at: now})
	return true
}

func (c *coalescer) forgetOldest() {
	delete(c.last, c.queue[0].key)
	c.queue[0] = publication{} // let the key be collected
	c.queue = c.queue[1:]
}
