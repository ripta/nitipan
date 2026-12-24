package broker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/space-armada/nitipan/internal/repoid"
	"github.com/space-armada/nitipan/internal/wire"
)

// largestClaim is a claim of exactly the default limit in marshaled bytes. Its description and paths
// are made of characters the encoder expands six times, which is the worst a stored copy can do.
func largestClaim(t *testing.T, id, root string) wire.Claim {
	t.Helper()

	req := claimOf(id, "")
	req.Description = strings.Repeat("<", DefaultLimits.ClaimDescription)
	req.Entries = nil

	size := func() int {
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}

		return len(raw)
	}

	for i := 0; size() < DefaultLimits.Claim-1024; i++ {
		req.Entries = append(req.Entries, repoid.New([]string{root}, fmt.Sprintf("%03d/%s", i, strings.Repeat("<", 100)), false, false))
	}

	// Plain characters close the gap exactly.
	last := &req.Entries[len(req.Entries)-1]
	last.Path += strings.Repeat("p", DefaultLimits.Claim-size())

	if got := size(); got != DefaultLimits.Claim {
		t.Fatalf("setup: the claim is %d bytes, want %d", got, DefaultLimits.Claim)
	}

	return req
}

// TestAGrantedClaimWithNoOverlapsIsStoredWhole catches limits under which the largest claim the broker
// takes is granted, and then stored cut, so a retry of it loses part of the answer.
func TestAGrantedClaimWithNoOverlapsIsStoredWhole(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)

	req := largestClaim(t, "L1", rootA)

	var res wire.Result
	if status, _, e := h.post(laptop, wire.PathClaim, req, &res); status != http.StatusOK || res.Code != wire.CodeGranted {
		t.Fatalf("status %d, code %q: %s", status, res.Code, e.Message)
	}

	stored, size := h.storedOf("L1")
	if size > DefaultLimits.StoredResult {
		t.Errorf("the stored result is %d bytes, over %d", size, DefaultLimits.StoredResult)
	}

	if !slices.EqualFunc(stored.Lease.Entries, res.Lease.Entries, repoid.Equal) || stored.Lease.Description != req.Description {
		t.Error("the stored result was cut")
	}
}

// TestTheByteBudgetHoldsSeveralOfTheLargestClaims catches a budget that a change to one constant leaves
// too small for honest work from a machine nobody approved.
func TestTheByteBudgetHoldsSeveralOfTheLargestClaims(t *testing.T) {
	const several = 3

	h := newHarness(t, nil)
	h.register(laptop)

	for i := range several {
		id := fmt.Sprintf("L%d", i)

		var res wire.Result

		status, _, e := h.post(laptop, wire.PathClaim, largestClaim(t, id, strings.Repeat(string(rune('c'+i)), 40)), &res)
		if status != http.StatusOK || res.Code != wire.CodeGranted {
			t.Fatalf("claim %d of %d: status %d, code %q: %s", i+1, several, status, res.Code, e.Message)
		}
	}
}

type smallPairTest struct {
	Name  string
	Claim wire.Claim
}

var smallPairTests = []smallPairTest{
	// The smallest claim the broker takes, which makes the most results for each byte.
	{Name: "the smallest claim", Claim: wire.Claim{
		Version: wire.Current, ID: "01JM0000000000000000000000", Reach: wire.ReachUser, Entries: name(""), Derivation: 1, Anchor: "a",
		Holder: wire.Holder{Key: "k", Agent: "a"},
	}},
	{Name: "a claim from an agent session", Claim: wire.Claim{
		Version: wire.Current, ID: "01JM0000000000000000000000", Reach: wire.ReachUser, Entries: name("services/api"), Derivation: 1,
		Anchor: "01JM0000000000000000000002", ActingFor: "alpha-bravo-charlie-delta", Description: "refactor the storage layer",
		Holder: wire.Holder{
			Key: "0123456789abcdef0123456789abcdef", Agent: "claude-code", SessionID: "0b8f1c52-7d1e-4a2b-9c43-5e6f7a8b9c0d",
			Handle: "abandon-ability-able-about", PID: 99999, User: "a-user-name",
		},
	}},
}

// TestTheByteBudgetBindsBeforeTheResultCountForSmallPairs catches a result count so low that it refuses
// claim and release pairs of small claims while most of the byte budget is unused.
func TestTheByteBudgetBindsBeforeTheResultCountForSmallPairs(t *testing.T) {
	for _, test := range smallPairTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.register(laptop)

			h.post(laptop, wire.PathClaim, test.Claim, nil)
			h.post(laptop, wire.PathRelease, wire.Release{
				Version: wire.Current, RequestID: "01JM0000000000000000000001", ID: test.Claim.ID, Cause: wire.CauseReleased,
				Holder: test.Claim.Holder,
			}, nil)

			h.b.mu.Lock()
			use, err := useOf(h.b.g, laptop.key())
			h.b.mu.Unlock()

			if err != nil || use.results != 2 || use.leases != 0 {
				t.Fatalf("setup: use %+v, %v", use, err)
			}

			atCount, atBudget := DefaultLimits.UnapprovedResults/2, DefaultLimits.UnapprovedBytes/use.bytes
			t.Logf("a pair stores %d bytes: %d pairs at the result count, %d at the byte budget", use.bytes, atCount, atBudget)

			if atCount <= atBudget {
				t.Errorf("the result count stops small pairs at %d, before the byte budget's %d", atCount, atBudget)
			}
		})
	}
}
