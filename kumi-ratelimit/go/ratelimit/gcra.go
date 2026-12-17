package ratelimit

import "time"

type gcraState struct {
	tat time.Time
}

func applyGCRA(state gcraState, now time.Time, policy Policy) (gcraState, Decision) {
	interval := time.Second / time.Duration(policy.RequestsPerSecond)
	tolerance := interval * time.Duration(policy.readBurst())
	tat := state.tat
	if tat.Before(now) {
		tat = now
	}
	next := tat.Add(interval)
	allowAt := next.Add(-tolerance)
	if now.Before(allowAt) {
		return state, Decision{RetryAfter: allowAt.Sub(now), ResetAfter: tat.Sub(now)}
	}
	remaining := int64((tolerance - next.Sub(now)) / interval)
	return gcraState{tat: next}, Decision{Allowed: true, Remaining: max(remaining, 0), ResetAfter: next.Sub(now)}
}
