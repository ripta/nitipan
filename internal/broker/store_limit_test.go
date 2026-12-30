package broker

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/wire"
)

// claimOK claims path for the node and reports the status with the refusal, if any.
func (h *harness) claimOK(n nodeID, id, path string) (status int, retry string, refusal wire.Error) {
	h.t.Helper()

	return h.post(n, wire.PathClaim, claimOf(id, path), nil)
}

type storeLimitTest struct {
	Name   string
	Limits Limits

	// Admitted is how many claims of one path each the node is granted, and Says what the refusal of the
	// next one names.
	Admitted int
	Says     string
}

var storeLimitTests = []storeLimitTest{
	{Name: "leases", Limits: Limits{UnapprovedLeases: 2}, Admitted: 2, Says: "at most 2 leases"},
	{Name: "results", Limits: Limits{UnapprovedResults: 3}, Admitted: 3, Says: "at most 3 request results"},
	{Name: "bytes", Limits: Limits{UnapprovedBytes: 2500}, Admitted: 2, Says: "at most 2500 bytes"},
}

// TestAnUnapprovedNodeStopsAtItsCounts catches a count or budget that is not enforced, one whose
// refusal does not say which limit it was, and a refusal that writes the store.
func TestAnUnapprovedNodeStopsAtItsCounts(t *testing.T) {
	for _, test := range storeLimitTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, func(c *Config) { c.Limits = test.Limits })
			h.register(laptop)

			for i := range test.Admitted {
				if status, _, e := h.claimOK(laptop, "L"+string(rune('A'+i)), string(rune('a'+i))); status != http.StatusOK {
					t.Fatalf("claim %d: status %d: %s", i, status, e.Message)
				}
			}

			before := h.writes()

			status, retry, e := h.claimOK(laptop, "over", "over")
			if status != http.StatusTooManyRequests || e.Code != wire.CodeUnavailable || retry != "" {
				t.Fatalf("status %d, code %q, Retry-After %q, want a limit refusal with no retry time", status, e.Code, retry)
			}

			if !strings.Contains(e.Message, test.Says) || !strings.Contains(e.Message, "nitipan broker approve "+labelFor(laptop)) {
				t.Errorf("the refusal names neither the limit nor the way past it: %s", e.Message)
			}

			if h.writes() != before {
				t.Errorf("the refusal wrote the store %d times", h.writes()-before)
			}

			h.approve(laptop, labelFor(laptop))

			if status, _, e := h.claimOK(laptop, "over", "over"); status != http.StatusOK {
				t.Errorf("an approved node got status %d: %s", status, e.Message)
			}
		})
	}
}

type endFactTest struct {
	Name string

	// End turns the laptop's lease "one" into an end fact.
	End func(h *harness)
}

var endFactTests = []endFactTest{
	{Name: "ended", End: func(h *harness) {
		if rec := h.admin(http.MethodPost, AdminPathBreak, map[string]string{"lease_id": "one"}); rec.Code/100 != 2 {
			h.t.Fatalf("break: %d %s", rec.Code, rec.Body)
		}
	}},
	{Name: "taken", End: func(h *harness) {
		h.pass(testTerm + time.Second)
		h.claim(studio, "taker", wire.ReachUser, name("a"), "s")
	}},
}

// TestAnEndFactCountsUntilItsNodeAcksIt catches a count of live leases only, with which a node could
// pile up end facts, and a fact that still counts after its ack.
func TestAnEndFactCountsUntilItsNodeAcksIt(t *testing.T) {
	for _, test := range endFactTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, func(c *Config) { c.Limits.UnapprovedLeases = 2 })
			h.twoNodes()
			h.claimOK(laptop, "one", "a")
			h.claimOK(laptop, "two", "b")

			test.End(h)

			if status, _, _ := h.claimOK(laptop, "three", "c"); status != http.StatusTooManyRequests {
				t.Fatalf("status %d with an unacked end fact, want a limit refusal", status)
			}

			h.snapshotAcked(laptop, []string{"one"}, rec("anchor-two"))

			if status, _, e := h.claimOK(laptop, "three", "c"); status != http.StatusOK {
				t.Errorf("status %d after the ack: %s", status, e.Message)
			}
		})
	}
}

// TestARefusedBreakLeavesTheLeaseAlone catches a handler that acts on a change the count refused to
// write, such as forgetting the deadline of the lease, which the next sweep would then lapse.
func TestARefusedBreakLeavesTheLeaseAlone(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Limits.UnapprovedResults = 1 })
	h.twoNodes()

	// A sweep lapses nothing within the grace that follows a start.
	h.pastGrace()
	h.claim(studio, "theirs", wire.ReachUser, name("a"), "s")
	h.claim(laptop, "mine", wire.ReachUser, name("b"), "a")

	before := h.writes()

	status, _, e := h.post(laptop, wire.PathBreak, wire.Break{
		Version: wire.Current, RequestID: "B1", ID: "theirs", Force: true, By: holder("a"),
	}, nil)
	if status != http.StatusTooManyRequests || h.writes() != before {
		t.Fatalf("status %d after %d writes: %s", status, h.writes()-before, e.Message)
	}

	h.b.Sweep()

	for _, l := range h.b.Leases() {
		if l.ID == "theirs" && l.State != wire.StateLive {
			t.Errorf("the lease is %s after a refused break", l.State)
		}
	}
}

// TestAHeldLeaseIsReleasedPastEveryCount catches a release refused by a count, which would leave the
// node renewing a lease its user gave up. Its result is stored and counts all the same.
func TestAHeldLeaseIsReleasedPastEveryCount(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.Limits.UnapprovedResults = 1
		c.Limits.UnapprovedBytes = 1500
	})
	h.register(laptop)
	h.claim(laptop, "L1", wire.ReachUser, name("a"), "a")

	var res wire.Result

	status, _, e := h.post(laptop, wire.PathRelease, wire.Release{
		Version: wire.Current, RequestID: "R1", ID: "L1", Cause: wire.CauseReleased, Holder: holder("a"),
	}, &res)
	if status != http.StatusOK || res.Code != wire.CodeReleased || len(h.b.Leases()) != 0 {
		t.Fatalf("status %d, code %q, %d leases: %s", status, res.Code, len(h.b.Leases()), e.Message)
	}

	if _, ok := h.data().Outcomes["R1"]; !ok {
		t.Error("the release stored no result")
	}

	if status, _, _ := h.claimOK(laptop, "L2", "b"); status != http.StatusTooManyRequests {
		t.Errorf("status %d, want the two stored results to count", status)
	}
}

// TestARemovedLabelsResultsAreGone catches results that outlive their label, which a retry from a new
// host with the same machine ID would be answered from.
func TestARemovedLabelsResultsAreGone(t *testing.T) {
	h := newCappedHarness(t, 10)
	h.register(laptop)
	h.claim(laptop, "L1", wire.ReachUser, name("a"), "a")
	h.pastGrace()
	h.b.Sweep()

	h.pass(48 * time.Hour)
	h.b.Sweep()

	if h.hasLabel(laptop) {
		t.Fatal("setup: the label did not expire")
	}

	if d := h.data(); len(d.Outcomes) != 0 {
		t.Fatalf("%d results outlived their label", len(d.Outcomes))
	}

	h.register(laptop)
	h.claim(laptop, "L1", wire.ReachUser, name("a"), "a")

	if len(h.b.Leases()) != 1 {
		t.Error("the retry of the removed label's claim did not run again")
	}
}

// TestARefusedGrantTakesNothing catches a claim refused by a count that still takes the lapsed lease it
// covers, or leaves a deadline behind for the lease it did not grant.
func TestARefusedGrantTakesNothing(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Limits.UnapprovedLeases = 1 })
	h.twoNodes()
	h.pastGrace()
	h.claim(studio, "theirs", wire.ReachUser, name("a"), "s")
	h.pass(testTerm + time.Second)
	h.claim(laptop, "mine", wire.ReachUser, name("b"), "a")
	h.b.Sweep()

	if status, _, e := h.claimOK(laptop, "over", "a"); status != http.StatusTooManyRequests {
		t.Fatalf("status %d: %s", status, e.Message)
	}

	h.b.mu.Lock()
	_, deadline := h.b.dl["over"]
	h.b.mu.Unlock()

	if deadline {
		t.Error("the refused claim left a deadline")
	}

	if got := h.renew(studio, "theirs"); got[0].Code != wire.CodeRevived {
		t.Errorf("the lapsed lease = %+v, want it revived", got[0])
	}
}

// TestARefusedBreakOfOnesOwnLeaseLeavesItAlone catches a handler that forgets the deadline of a lease
// whose end the count refused to write, which the next sweep would then lapse.
func TestARefusedBreakOfOnesOwnLeaseLeavesItAlone(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Limits.UnapprovedResults = 1 })
	h.register(laptop)
	h.pastGrace()
	h.claim(laptop, "mine", wire.ReachUser, name("a"), "a")

	status, _, e := h.post(laptop, wire.PathBreak, wire.Break{
		Version: wire.Current, RequestID: "B1", ID: "mine", Force: true, By: holder("a"),
	}, nil)
	if status != http.StatusTooManyRequests {
		t.Fatalf("status %d: %s", status, e.Message)
	}

	h.b.Sweep()

	if got := h.b.Leases(); len(got) != 1 || got[0].State != wire.StateLive {
		t.Errorf("leases after a refused break: %+v", got)
	}
}

type fullStoreTest struct {
	Name   string
	Limits Limits
}

var fullStoreTests = []fullStoreTest{
	{Name: "at the result count", Limits: Limits{UnapprovedResults: 1}},
	{Name: "at the byte budget", Limits: Limits{UnapprovedBytes: 900}},
}

// TestAReleaseThatFindsNothingIsAnsweredPastTheCounts catches a refusal of it, after which the node
// keeps the sidecar and asks again on every pass, and a result stored past the limit.
func TestAReleaseThatFindsNothingIsAnsweredPastTheCounts(t *testing.T) {
	for _, test := range fullStoreTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, func(c *Config) { c.Limits = test.Limits })
			h.register(laptop)
			h.claim(laptop, "L1", wire.ReachUser, name("a"), "a")

			release := wire.Release{
				Version: wire.Current, RequestID: "R1", ID: "gone", Cause: wire.CauseHolderDead, Holder: holder("a"),
			}
			before := h.writes()

			for range 2 {
				var res wire.Result

				status, _, e := h.post(laptop, wire.PathRelease, release, &res)
				if status != http.StatusOK || res.Code != wire.CodeNotFound {
					t.Fatalf("status %d, code %q: %s", status, res.Code, e.Message)
				}
			}

			if _, ok := h.data().Outcomes["R1"]; ok || h.writes() != before {
				t.Errorf("stored a result past the limit, after %d writes", h.writes()-before)
			}
		})
	}
}
