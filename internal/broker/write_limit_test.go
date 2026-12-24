package broker

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/wire"
)

// oneWrite gives each source one writing call, which does not come back while the test runs.
func oneWrite(c *Config) {
	c.Limits.WriteSourceBurst = 1
	c.Limits.WriteSourcePerSecond = 1
}

// useUpWrites spends the writes of the tests' one source.
func (h *harness) useUpWrites() {
	h.b.mu.Lock()
	defer h.b.mu.Unlock()

	for h.b.takeWriteLocked(sourceKey(sourceAddress("127.0.0.1:1", nil, nil))) == 0 {
	}
}

type limitedWriteTest struct {
	Name string

	// Prepare sets up what the call writes about, and Call makes the i-th call of its kind.
	Prepare func(h *harness)
	Path    string
	Call    func(h *harness, i int) any

	// ApprovedStatus is what an approved node's second call gets, when it is not a plain success.
	ApprovedStatus int
}

var limitedWriteTests = []limitedWriteTest{
	{Name: "claim", Path: wire.PathClaim, Call: func(_ *harness, i int) any {
		return claimOf("C"+strconv.Itoa(i), "path-"+strconv.Itoa(i))
	}},
	{Name: "release of nothing", Path: wire.PathRelease, Call: func(_ *harness, i int) any {
		return wire.Release{Version: wire.Current, RequestID: "R" + strconv.Itoa(i), ID: "gone", Cause: wire.CauseReleased, Holder: holder("a")}
	}},
	{Name: "break", Path: wire.PathBreak, Call: func(_ *harness, i int) any {
		return wire.Break{Version: wire.Current, RequestID: "B" + strconv.Itoa(i), ID: "gone", By: holder("a")}
	}},
	{Name: "fence report", Path: wire.PathFence, Call: func(h *harness, i int) any {
		return wire.FenceReport{Version: wire.Current, Token: uint64(h.wall.Now().UnixMicro()) + uint64(i)}
	}},
	{Name: "pairing", Path: wire.PathPair, Call: func(_ *harness, i int) any {
		return wire.Pair{Version: wire.Current, PairingHash: HashPairingCode("code " + strconv.Itoa(i))}
	}, ApprovedStatus: http.StatusConflict},
	{Name: "mail ack", Path: wire.PathMailAck, Prepare: seedMail, Call: func(_ *harness, i int) any {
		return wire.MailAck{Version: wire.Current, ID: fakeID(i + 1), Outcome: wire.MailStored}
	}},
	{Name: "mail report", Path: wire.PathMailReport, Prepare: seedMail, Call: func(_ *harness, i int) any {
		return wire.MailReport{Version: wire.Current, Stored: []string{fakeID(i + 1)}}
	}},
}

// seedMail gives the laptop's label two messages, as a sender's node would.
func seedMail(h *harness) {
	label := labelFor(laptop)

	h.edit(func(d *Data) {
		for i := range 2 {
			d.Mail[fakeID(i+1)] = MailRecord{
				ID: fakeID(i + 1), Kind: wire.EventMail, ToLabel: label, Stage: wire.StageQueued, EnqueuedAt: h.wall.Now(), Body: "hello",
			}
		}
	})
}

// TestAWritingCallOfAnUnapprovedNodeIsHeldToTheRate catches a writing call the limits miss, and a
// refusal that writes the store or does not say when to come back.
func TestAWritingCallOfAnUnapprovedNodeIsHeldToTheRate(t *testing.T) {
	for _, test := range limitedWriteTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, oneWrite)
			h.register(laptop)

			if test.Prepare != nil {
				test.Prepare(h)
			}

			if status, _, e := h.post(laptop, test.Path, test.Call(h, 0), nil); status >= http.StatusBadRequest {
				t.Fatalf("the first call: status %d: %s", status, e.Message)
			}

			before := h.writes()

			status, retry, e := h.post(laptop, test.Path, test.Call(h, 1), nil)
			if status != http.StatusTooManyRequests || e.Code != wire.CodeUnavailable || retry != "1" {
				t.Errorf("status %d, code %q, Retry-After %q, want a rate refusal", status, e.Code, retry)
			}

			if h.writes() != before {
				t.Errorf("the refusal wrote the store %d times", h.writes()-before)
			}

			h.approve(laptop, labelFor(laptop))

			want := max(test.ApprovedStatus, http.StatusOK)

			status, _, e = h.post(laptop, test.Path, test.Call(h, 1), nil)
			if status != want && (want != http.StatusOK || status >= http.StatusBadRequest) {
				t.Errorf("an approved node got status %d: %s", status, e.Message)
			}
		})
	}
}

type unchangedCallTest struct {
	Name, Path string
	Body       any
}

var unchangedCallTests = []unchangedCallTest{
	{Name: "mail report", Path: wire.PathMailReport, Body: wire.MailReport{Version: wire.Current, Complete: true}},
	{Name: "fence report", Path: wire.PathFence, Body: wire.FenceReport{Version: wire.Current, Token: 1}},
	{Name: "mail ack", Path: wire.PathMailAck, Body: wire.MailAck{Version: wire.Current, ID: fakeID(1), Outcome: wire.MailStored}},
	{Name: "snapshot", Path: wire.PathSnapshot, Body: wire.Snapshot{Version: wire.Current}},
}

// TestACallThatChangesNothingTakesNoWrite catches a charge on a call that writes nothing, which a node
// sends again and again, and a limit on it.
func TestACallThatChangesNothingTakesNoWrite(t *testing.T) {
	for _, test := range unchangedCallTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, oneWrite)
			h.register(laptop)

			// The claim takes the one write. It also puts the counter above the token the fence report names.
			h.claim(laptop, "L1", wire.ReachUser, name("a"), "a")
			h.pass(time.Second)

			if status, _, e := h.post(laptop, test.Path, test.Body, nil); status >= http.StatusBadRequest {
				t.Fatalf("status %d: %s", status, e.Message)
			}

			if status, _, e := h.claimOK(laptop, "L2", "b"); status != http.StatusOK {
				t.Errorf("the next claim got status %d, so the call took a write: %s", status, e.Message)
			}

			h.useUpWrites()

			if status, _, e := h.post(laptop, test.Path, test.Body, nil); status >= http.StatusBadRequest {
				t.Errorf("with the rate used up: status %d: %s", status, e.Message)
			}
		})
	}
}

// TestAHeldReleaseASnapshotAndAHeartbeatPassWithEveryRateUsedUp catches a limit on the calls that keep
// a lease safe.
func TestAHeldReleaseASnapshotAndAHeartbeatPassWithEveryRateUsedUp(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.Limits.WritesPerMinute = 1
		c.Limits.UnapprovedResults = 1
	})
	h.register(laptop)
	h.claim(laptop, "L1", wire.ReachUser, name("a"), "a")
	h.useUpWrites()

	if status := h.snapshot(laptop, rec("anchor-L1")); status >= http.StatusBadRequest {
		t.Errorf("snapshot: status %d", status)
	}

	if status := h.call(laptop, wire.PathHeartbeat, wire.Heartbeat{Version: wire.Current}, nil); status >= http.StatusBadRequest {
		t.Errorf("heartbeat: status %d", status)
	}

	release := wire.Release{Version: wire.Current, RequestID: "R1", ID: "L1", Cause: wire.CauseReleased, Holder: holder("a")}
	if status, _, e := h.post(laptop, wire.PathRelease, release, nil); status != http.StatusOK {
		t.Errorf("release: status %d: %s", status, e.Message)
	}
}

// TestASnapshotThatWritesDrawsOnTheRate catches a rate that counts only the calls it can refuse, so a
// snapshot's writes would not leave less of it for others.
func TestASnapshotThatWritesDrawsOnTheRate(t *testing.T) {
	h := newHarness(t, oneWrite)
	h.register(laptop)
	h.claim(laptop, "one", wire.ReachUser, name("a"), "a")

	if rec := h.admin(http.MethodPost, AdminPathBreak, map[string]string{"lease_id": "one"}); rec.Code/100 != 2 {
		t.Fatalf("break: %d %s", rec.Code, rec.Body)
	}

	h.pass(time.Second)
	h.snapshotAcked(laptop, []string{"one"})

	if status, _, _ := h.claimOK(laptop, "two", "b"); status != http.StatusTooManyRequests {
		t.Errorf("status %d after a writing snapshot took the one write, want a rate refusal", status)
	}
}

// TestALiveRenewalIsNeverRefusedAndARefusedRevivalIsNotAnEnd catches a rate that refuses or charges a
// renewal within term, one that fails the whole call over a revival, and a refused revival answered as
// a lease that is gone, which would make the node drop it.
func TestALiveRenewalIsNeverRefusedAndARefusedRevivalIsNotAnEnd(t *testing.T) {
	h := newHarness(t, oneWrite)
	h.register(laptop)
	h.approve(laptop, labelFor(laptop))
	h.claim(laptop, "lapses", wire.ReachUser, name("a"), "a")
	h.pass(testTerm / 2)
	h.claim(laptop, "lives", wire.ReachUser, name("b"), "b")
	h.pass(testTerm/2 + time.Second)
	h.b.Sweep()

	// The pin goes, so the node is limited again.
	h.edit(func(d *Data) { delete(d.Pins, labelFor(laptop)) })
	h.useUpWrites()

	before := h.writes()

	got := h.renew(laptop, "lapses", "lives")
	if got[0].Code != wire.CodeNotRenewed || got[0].Lease != nil || got[0].LapsedMillis != 0 {
		t.Errorf("the revival = %+v, want not renewed", got[0])
	}

	if got[1].Code != wire.CodeRenewed || got[1].Lease == nil {
		t.Errorf("the live lease = %+v, want renewed", got[1])
	}

	if h.writes() != before {
		t.Errorf("the renewal wrote the store %d times", h.writes()-before)
	}

	h.pass(time.Second)

	if got := h.renew(laptop, "lapses"); got[0].Code != wire.CodeRevived {
		t.Errorf("the revival after the rate refilled = %+v", got[0])
	}
}
