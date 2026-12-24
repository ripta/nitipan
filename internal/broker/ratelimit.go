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
	registrations, writes time.Duration
}

// idle reports whether every bucket is full again, so that forgetting the source changes nothing.
func (s sourceBuckets) idle(now time.Duration) bool {
	return s.registrations <= now && s.writes <= now
}

// refusals counts what a limit refused since the last log line, and names the latest source.
type refusals struct {
	count int
	last  netip.Addr
}

func (r *refusals) add(source netip.Addr) {
	r.count++
	r.last = source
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

	// registrations and writes are the buckets all sources share.
	registrations, writes time.Duration

	refusedRegistrations, refusedWrites refusals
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

func (l Limits) sourceWrites() rate {
	return rate{every: max(time.Second/time.Duration(l.WriteSourcePerSecond), 1), burst: l.WriteSourceBurst}
}

// allWrites is the ceiling across sources. Its burst is one minute's allowance.
func (l Limits) allWrites() rate {
	return rate{every: max(time.Minute/time.Duration(l.WritesPerMinute), 1), burst: l.WritesPerMinute}
}

// takeRegistrationLocked takes one registration, as takeLocked does.
func (b *Broker) takeRegistrationLocked(source netip.Addr) time.Duration {
	wait := b.takeLocked(source, func(s *sourceBuckets) *time.Duration { return &s.registrations },
		b.cfg.Limits.sourceRegistrations(), &b.limits.registrations, b.cfg.Limits.allRegistrations())
	if wait > 0 {
		b.limits.refusedRegistrations.add(source)
	}

	return wait
}

// takeWriteLocked takes one writing call, as takeLocked does.
func (b *Broker) takeWriteLocked(source netip.Addr) time.Duration {
	return b.takeLocked(source, func(s *sourceBuckets) *time.Duration { return &s.writes },
		b.cfg.Limits.sourceWrites(), &b.limits.writes, b.cfg.Limits.allWrites())
}

// takeLocked takes one token from the source's bucket, which mine picks, and from the shared one.
//
// When either is empty it takes from neither, so a source over its own limit drains nothing that others
// use. It returns how long until both hold a token, and zero when the call may go on.
func (b *Broker) takeLocked(source netip.Addr, mine func(*sourceBuckets) *time.Duration, own rate, shared *time.Duration,
	all rate) time.Duration {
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

	bucket := mine(&entry)

	if wait := max(own.wait(*bucket, now), all.wait(*shared, now)); wait > 0 {
		return wait
	}

	*bucket = own.take(*bucket, now)
	*shared = all.take(*shared, now)

	if overflow {
		l.overflow = entry
	} else {
		l.sources[source] = entry
	}

	return 0
}

// refusalLog is one limit's refusals and the line that reports them.
type refusalLog struct {
	message string
	refused *refusals
}

// sweepLimitsLocked forgets idle sources and logs the refusals since the last sweep. One line for each
// refusal would let a flood fill the log.
func (b *Broker) sweepLimitsLocked() {
	b.limits.prune(b.cfg.Clock.Now())

	for _, r := range []refusalLog{
		{"registrations refused by the rate limit", &b.limits.refusedRegistrations},
		{"writing calls refused by the rate limit", &b.limits.refusedWrites},
	} {
		if r.refused.count == 0 {
			continue
		}

		b.cfg.Logger.Warn(r.message, "count", r.refused.count, "last_source", r.refused.last)
		r.refused.count = 0
	}
}
