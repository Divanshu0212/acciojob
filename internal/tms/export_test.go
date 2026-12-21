package tms

import "time"

// PauseFor pauses every lane for d, as a 429 would (tests only).
func (c *Client) PauseFor(d time.Duration) { c.lanes.pause(time.Now().Add(d)) }

// Backoff exposes the jitter computation (tests only).
func Backoff(p RetryPolicy, attempt int, seed uint64) time.Duration {
	return p.backoff(attempt, newJitterSource(seed))
}
