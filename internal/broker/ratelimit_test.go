package broker

import (
	"net/netip"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/monoclock"
	"github.com/space-armada/nitipan/internal/wire"
)

// bucketBroker is a broker with nothing but its limiter, which is all a rule about the limits needs.
func bucketBroker(limits Limits) (*Broker, *monoclock.Fake) {
	clock := monoclock.NewFake(time.Hour)

	return &Broker{cfg: Config{Clock: clock, Limits: limits.withDefaults()}, limits: newLimiter()}, clock
}

func source(i int) netip.Addr {
	return netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)})
}

// taken counts the registrations admitted over window, the instant it ends included, from sources that
// each try as often as they can.
func taken(b *Broker, clock *monoclock.Fake, window time.Duration, sources int) int {
	const step = 250 * time.Millisecond

	var n int

	for at := time.Duration(0); ; at += step {
		for i := range sources {
			for b.takeRegistrationLocked(source(i)) == 0 {
				n++
			}
		}

		if at >= window {
			return n
		}

		clock.Advance(step)
	}
}

type rateRuleTest struct {
	Name string

	// Sources is how many sources try, over Window.
	Sources int
	Window  time.Duration

	// AtLeast is what the rule needs admitted.
	AtLeast int
}

var rateRuleTests = []rateRuleTest{
	{Name: "all sources register twice the label cap in one term", Sources: 100, Window: DefaultTerm,
		AtLeast: 2 * DefaultLimits.UnapprovedLabels},
	{Name: "one source registers 150 times in one term", Sources: 1, Window: DefaultTerm, AtLeast: 150},
}

// TestTheDefaultLimitsKeepTheirRules catches a later change to one constant that stops unapproved
// labels, or an office behind one address, from coming back after a restart.
func TestTheDefaultLimitsKeepTheirRules(t *testing.T) {
	for _, test := range rateRuleTests {
		t.Run(test.Name, func(t *testing.T) {
			b, clock := bucketBroker(Limits{})

			if got := taken(b, clock, test.Window, test.Sources); got < test.AtLeast {
				t.Errorf("%d admitted, want at least %d", got, test.AtLeast)
			}
		})
	}
}

// TestSnapshotsLeaveMostOfTheWriteRateToOtherCalls catches a label cap, a term, or a ceiling changed
// so that a full cap of connected machines, one writing snapshot each a term, starves every other call.
func TestSnapshotsLeaveMostOfTheWriteRateToOtherCalls(t *testing.T) {
	perMinute := float64(DefaultLimits.UnapprovedLabels) * float64(time.Minute) / float64(DefaultTerm)

	if atMost := float64(DefaultLimits.WritesPerMinute) / 5; perMinute > atMost {
		t.Errorf("snapshots take %.0f writes a minute, want at most %.0f", perMinute, atMost)
	}
}

// TestOneSourceGetsItsBurstAndThenItsRate pins the per-source bucket to its numbers: 50 at once, then
// one every 3 s, which makes 150 in a term only when the instant the term ends counts.
func TestOneSourceGetsItsBurstAndThenItsRate(t *testing.T) {
	b, clock := bucketBroker(Limits{})

	for i := range DefaultLimits.RegistrationSourceBurst {
		if wait := b.takeRegistrationLocked(source(1)); wait != 0 {
			t.Fatalf("registration %d of the burst waits %s", i+1, wait)
		}
	}

	for range 3 {
		if wait := b.takeRegistrationLocked(source(1)); wait != DefaultLimits.RegistrationSourceEvery {
			t.Fatalf("past the burst the wait is %s, want %s: a refusal must take nothing", wait, DefaultLimits.RegistrationSourceEvery)
		}
	}

	clock.Advance(DefaultLimits.RegistrationSourceEvery - time.Nanosecond)

	if b.takeRegistrationLocked(source(1)) == 0 {
		t.Fatal("a token arrived early")
	}

	clock.Advance(time.Nanosecond)

	if wait := b.takeRegistrationLocked(source(1)); wait != 0 {
		t.Fatalf("a token is due and the wait is %s", wait)
	}

	b, clock = bucketBroker(Limits{})

	if got := taken(b, clock, DefaultTerm-time.Second, 1); got != 149 {
		t.Errorf("%d admitted before the term ends, want 149", got)
	}
}

// TestASourceOverItsLimitDrainsNothingShared catches a refused attempt that takes a token of the shared
// bucket, which would let one noisy host use up everyone's allowance.
func TestASourceOverItsLimitDrainsNothingShared(t *testing.T) {
	b, _ := bucketBroker(Limits{RegistrationSourceBurst: 2, RegistrationsPerMinute: 4})

	for range 100 {
		b.takeRegistrationLocked(source(1))
	}

	for i := range 2 {
		if wait := b.takeRegistrationLocked(source(2 + i)); wait != 0 {
			t.Fatalf("another source waits %s after one hit its own limit", wait)
		}
	}

	if b.takeRegistrationLocked(source(9)) == 0 {
		t.Fatal("the shared bucket admits more than its minute's allowance at once")
	}
}

// TestAFloodBelowTheCeilingCannotEvictAWaitingMachine catches limits under which a machine being paired
// stops being safe. It registers at least once every retry while its code is unexpired. A flood admitted
// in one such gap must not fill the label cap, or the machine becomes the idlest label.
func TestAFloodBelowTheCeilingCannotEvictAWaitingMachine(t *testing.T) {
	l := DefaultLimits
	refill := int(wire.MaxNodeBackoff / l.allRegistrations().every)

	if got := l.RegistrationsPerMinute + refill; got >= l.UnapprovedLabels {
		t.Errorf("a flood can register %d times between two retries of a waiting node, and the cap is %d", got, l.UnapprovedLabels)
	}
}

// TestTheTableOfSourcesIsBounded catches a table that grows with every new address, and one that makes
// room by forgetting a drained source, which would hand it a fresh burst.
func TestTheTableOfSourcesIsBounded(t *testing.T) {
	b, clock := bucketBroker(Limits{SourceTable: 3, RegistrationSourceBurst: 2, RegistrationsPerMinute: 1000})

	for i := range 3 {
		b.takeRegistrationLocked(source(i))
		b.takeRegistrationLocked(source(i))
	}

	// Every further source shares one bucket of the same size.
	var admitted int

	for i := range 50 {
		if b.takeRegistrationLocked(source(100+i)) == 0 {
			admitted++
		}
	}

	if admitted != 2 || len(b.limits.sources) != 3 {
		t.Errorf("%d admitted past a full table of %d sources, want the 2 of the shared bucket", admitted, len(b.limits.sources))
	}

	if b.takeRegistrationLocked(source(0)) == 0 {
		t.Error("a drained source in the table got a fresh burst")
	}

	clock.Advance(time.Minute)

	if wait := b.takeRegistrationLocked(source(200)); wait != 0 || len(b.limits.sources) != 1 {
		t.Errorf("once the buckets refilled, a new source waits %s among %d sources", wait, len(b.limits.sources))
	}
}
