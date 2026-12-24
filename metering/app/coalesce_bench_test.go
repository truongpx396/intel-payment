package app

import (
	"strconv"
	"testing"
	"time"
)

// Every op is a scope not seen before, inside one window: the worst a denial storm asks of it.
func BenchmarkCoalescerStorm(b *testing.B) {
	c := newCoalescer(&stepClock{now: time.Unix(1_700_000_000, 0)}, time.Minute)
	i := 0
	for b.Loop() {
		i++
		c.allow(strconv.Itoa(i))
	}
}
