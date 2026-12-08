// Package backoff computes retry delays: exponential growth between a
// minimum and a maximum, with optional jitter so that many clients do not
// come back in step. It only does the arithmetic; the caller sleeps.
//
//	b := backoff.Policy{Min: 500 * time.Millisecond, Max: 30 * time.Second}
//	for attempt := 0; ; attempt++ {
//		if err := dial(); err == nil {
//			break
//		}
//		time.Sleep(backoff.Jitter(b.Delay(attempt)))
//	}
package backoff

import (
	"math/rand/v2"
	"time"
)

// Policy is Min doubled per attempt, capped at Max.
type Policy struct {
	Min time.Duration
	Max time.Duration // <= 0 means no cap
}

// Delay returns the wait before retry number attempt (0 = the first
// retry): Min, 2*Min, 4*Min, ... never more than Max. A negative attempt
// counts as 0.
func (p Policy) Delay(attempt int) time.Duration {
	d := p.Min
	if d <= 0 {
		return 0
	}
	for i := 0; i < attempt; i++ {
		if p.Max > 0 && d >= p.Max {
			break
		}
		if d > (1<<62)/2 { // doubling would overflow
			if p.Max > 0 {
				return p.Max
			}
			return d
		}
		d *= 2
	}
	if p.Max > 0 && d > p.Max {
		return p.Max
	}
	return d
}

// Jitter spreads d over [d/2, d].
func Jitter(d time.Duration) time.Duration {
	half := d / 2
	if half <= 0 {
		return d
	}
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

// Counter is a Policy with the attempt count kept for the caller, for a
// single retry loop. It is not safe for concurrent use.
type Counter struct {
	Policy
	attempt int
}

// Next returns the delay for the current attempt and advances.
func (c *Counter) Next() time.Duration {
	d := c.Delay(c.attempt)
	c.attempt++
	return d
}

// Reset starts over at Min, after a success.
func (c *Counter) Reset() { c.attempt = 0 }
