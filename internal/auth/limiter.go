package auth

import (
	"sync"
	"time"

	"github.com/jlrickert/cli-toolkit/clock"
)

const (
	// maxFailures failed sign-ins within failureWindow lock a key out until
	// the window has passed.
	maxFailures   = 5
	failureWindow = 10 * time.Minute
	// limiterCap bounds the table, so a flood of made-up usernames cannot
	// grow it without limit.
	limiterCap = 10000
)

// limiter slows password guessing. It counts failures per key (a username
// and a client address) in memory. It is per process: with several servers
// an attacker gets maxFailures per server, which is still a small number.
type limiter struct {
	clock clock.Clock
	mu    sync.Mutex
	seen  map[string]*failures
}

type failures struct {
	count int
	first time.Time
}

func newLimiter(c clock.Clock) *limiter {
	return &limiter{clock: c, seen: map[string]*failures{}}
}

// allow reports whether another attempt may be made for key.
func (l *limiter) allow(key string) bool { return l.allowN(key, maxFailures) }

// allowN is allow with a limit of n in place of maxFailures.
func (l *limiter) allowN(key string, n int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, ok := l.seen[key]
	if !ok {
		return true
	}
	if l.clock.Now().Sub(f.first) > failureWindow {
		delete(l.seen, key)
		return true
	}
	return f.count < n
}

// fail records a failed attempt for key.
func (l *limiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	if f, ok := l.seen[key]; ok && now.Sub(f.first) <= failureWindow {
		f.count++
		return
	}
	if len(l.seen) >= limiterCap {
		for k, f := range l.seen {
			if now.Sub(f.first) > failureWindow {
				delete(l.seen, k)
			}
		}
		if len(l.seen) >= limiterCap {
			// Still full of live entries: start over instead of growing.
			l.seen = map[string]*failures{}
		}
	}
	l.seen[key] = &failures{count: 1, first: now}
}

// reset forgets key after a successful sign-in.
func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.seen, key)
}
