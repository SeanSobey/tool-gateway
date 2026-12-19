package core

import (
	"fmt"
	"sync"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/policy"
)

// limiter holds the counts behind rule limits: the recent calls
// for each rate limit (a sliding window) and the calls running for each
// concurrency limit. A key is a rule id with the tenant and person, so a
// rule's limits count one person's calls in one tenant. Everything is in
// memory: the counts start again when the core restarts, and when a new
// policy version gives a rule a new id.
type limiter struct {
	mu      sync.Mutex
	calls   map[string][]time.Time // oldest first
	running map[string]int
}

func newLimiter() *limiter {
	return &limiter{calls: map[string][]time.Time{}, running: map[string]int{}}
}

func limitKey(ruleID, tenantID, personID string) string {
	return ruleID + "|" + tenantID + "|" + personID
}

// recent drops the calls of a key that fell out of its window and returns
// what is left. Called with mu held.
func (l *limiter) recent(key string, window time.Duration, now time.Time) []time.Time {
	ts := l.calls[key]
	cut := 0
	for cut < len(ts) && !ts[cut].After(now.Add(-window)) {
		cut++
	}
	ts = ts[cut:]
	if len(ts) == 0 {
		delete(l.calls, key)
		return nil
	}
	l.calls[key] = ts
	return ts
}

// rateExceeded says which rate limit, if any, has no room at now. It
// changes no count; the simulator and decide call it.
func (l *limiter) rateExceeded(rates []policy.KeyedRate, tenantID, personID string, now time.Time) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rateExceededLocked(rates, tenantID, personID, now)
}

func (l *limiter) rateExceededLocked(rates []policy.KeyedRate, tenantID, personID string, now time.Time) string {
	for _, r := range rates {
		window := time.Duration(r.WindowSeconds) * time.Second
		if len(l.recent(limitKey(r.RuleID, tenantID, personID), window, now)) >= r.Calls {
			return fmt.Sprintf("rate limit of %d calls in %ds reached (rule %s)", r.Calls, r.WindowSeconds, r.RuleID)
		}
	}
	return ""
}

// take records one call against every rate limit and takes a slot under
// every concurrency limit, all or nothing, under one lock, so concurrent
// calls never exceed a limit. It returns a release function for the slots,
// or the reason it refused.
func (l *limiter) take(e *policy.Effective, tenantID, personID string, now time.Time) (func(), string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if why := l.rateExceededLocked(e.Rates, tenantID, personID, now); why != "" {
		return nil, why
	}
	for _, c := range e.Concurrency {
		if l.running[limitKey(c.RuleID, tenantID, personID)] >= c.Max {
			return nil, fmt.Sprintf("concurrency limit of %d reached (rule %s)", c.Max, c.RuleID)
		}
	}
	for _, r := range e.Rates {
		key := limitKey(r.RuleID, tenantID, personID)
		l.calls[key] = append(l.calls[key], now)
	}
	var keys []string
	for _, c := range e.Concurrency {
		key := limitKey(c.RuleID, tenantID, personID)
		l.running[key]++
		keys = append(keys, key)
	}
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, k := range keys {
			if l.running[k]--; l.running[k] <= 0 {
				delete(l.running, k)
			}
		}
	}, ""
}

// giveBack removes the rate hits take recorded at the given time, for a
// call that then did not run (the scope's budget refused it, or the backend
// never started).
func (l *limiter) giveBack(e *policy.Effective, tenantID, personID string, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range e.Rates {
		key := limitKey(r.RuleID, tenantID, personID)
		ts := l.calls[key]
		for i := len(ts) - 1; i >= 0; i-- {
			if ts[i].Equal(at) {
				ts = append(ts[:i], ts[i+1:]...)
				break
			}
		}
		if len(ts) == 0 {
			delete(l.calls, key)
		} else {
			l.calls[key] = ts
		}
	}
}
