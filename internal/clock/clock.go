// SPDX-License-Identifier: Apache-2.0

// Package clock is where logic has the time from: whatever depends on it is given a clock.
package clock

import "time"

// Clock is a source of time.
type Clock struct {
	Now   func() time.Duration // since some moment
	Ticks <-chan time.Time
	Alarm func(time.Duration) <-chan time.Time // once, after so long
}

// New gives the machine's own, that ticks as often as asked for.
func New(every time.Duration) Clock {
	start := time.Now()
	return Clock{Now: func() time.Duration { return time.Since(start) }, Ticks: time.NewTicker(every).C, Alarm: time.After}
}

// Date is a number that no earlier start of a program was given: the milliseconds since 1970.
func Date() uint64 { return uint64(time.Now().UnixMilli()) }

// In is the moment that is so much later, for what waits by itself and wants it told so, as a socket does.
func In(d time.Duration) time.Time { return time.Now().Add(d) }
