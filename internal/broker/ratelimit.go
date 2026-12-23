package broker

import (
	"maps"
	"net/netip"
	"time"
)

// rate is a token bucket that holds burst tokens and gains one every interval. Its whole state is one
// time on the monotonic clock, the instant the bucket is full again, so a bucket costs one word and
// the arithmetic is exact.
type rate struct {
	every time.Duration
	burst int
}

// wait returns how long until the bucket full again at full holds a token. Zero or less means it holds
// one now.
func (r rate) wait(full, now time.Duration) time.Duration {
	return r.take(full, now) - now - time.Duration(r.burst)*r.every
}

// take returns the bucket's state once one token is gone.
func (r rate) take(full, now time.Duration) time.Duration {
	return max(full, now) + r.every
}

// sourceBuckets are one source's buckets.
type sourceBuckets struct {
	registrations time.Duration
}

// idle reports whether every bucket is full again, so that forgetting the source changes nothing.
func (s sourceBuckets) idle(now time.Duration) bool {
	return s.registrations <= now
}

// limiter holds what the rate limits have spent. It lives in memory, so a restart fills every bucket.
// Broker.mu guards it.
//
// The table of sources holds only those with a bucket that is not full. Once it holds as many as it
// may, every further source shares the overflow buckets. Making room by dropping a drained source
// would hand that source a fresh burst.
type limiter struct {
	sources  map[netip.Addr]sourceBuckets
	overflow sourceBuckets

	// registrations is the bucket all sources share.
	registrations time.Duration

	// refused counts the registrations refused since the last log line, and lastRefused is the source
	// of the latest one.
	refused     int
	lastRefused netip.Addr
}

func newLimiter() limiter {
	return limiter{sources: map[netip.Addr]sourceBuckets{}}
}

// prune forgets the sources whose buckets are full again.
func (l *limiter) prune(now time.Duration) {
	maps.DeleteFunc(l.sources, func(_ netip.Addr, s sourceBuckets) bool { return s.idle(now) })
}

func (l Limits) sourceRegistrations() rate {
	return rate{every: l.RegistrationSourceEvery, burst: l.RegistrationSourceBurst}
}

// allRegistrations is the ceiling across sources. Its burst is one minute's allowance.
func (l Limits) allRegistrations() rate {
	return rate{every: max(time.Minute/time.Duration(l.RegistrationsPerMinute), 1), burst: l.RegistrationsPerMinute}
}

// takeRegistrationLocked takes one registration from the source's bucket and from the shared one.
//
// When either is empty it takes from neither, so a source over its own limit drains nothing that others
// use. It returns how long until both hold a token, and zero when the registration may go on.
func (b *Broker) takeRegistrationLocked(source netip.Addr) time.Duration {
	l := &b.limits
	now := b.cfg.Clock.Now()

	entry, known := l.sources[source]
	if !known && len(l.sources) >= b.cfg.Limits.SourceTable {
		l.prune(now)
	}

	overflow := !known && len(l.sources) >= b.cfg.Limits.SourceTable
	if overflow {
		entry = l.overflow
	}

	own, all := b.cfg.Limits.sourceRegistrations(), b.cfg.Limits.allRegistrations()

	if wait := max(own.wait(entry.registrations, now), all.wait(l.registrations, now)); wait > 0 {
		l.refused++
		l.lastRefused = source

		return wait
	}

	entry.registrations = own.take(entry.registrations, now)
	l.registrations = all.take(l.registrations, now)

	if overflow {
		l.overflow = entry
	} else {
		l.sources[source] = entry
	}

	return 0
}

// sweepLimitsLocked forgets idle sources and logs the refusals since the last sweep. One line for each
// refusal would let a flood fill the log.
func (b *Broker) sweepLimitsLocked() {
	b.limits.prune(b.cfg.Clock.Now())

	if b.limits.refused == 0 {
		return
	}

	b.cfg.Logger.Warn("registrations refused by the rate limit", "count", b.limits.refused,
		"last_source", b.limits.lastRefused)

	b.limits.refused = 0
}
