package broker

import (
	"net/url"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/oidc/oidctest"
	"github.com/space-armada/nitipan/internal/wire"
)

var bobsMachine = nodeID{Machine: "machine-v", UID: 501, Key: "key-v"}

// refusedCoworker builds a broker where a coworker's machine holds a lapsed lease, the cross-user features
// are off, and more than 30 days have passed.
func refusedCoworker(t *testing.T) *harness {
	t.Helper()

	iss := oidctest.New(t, "v-sub", "v@example.com")
	h, page := pageHarness(t, iss)

	if _, err := h.b.AdmitUser(iss.URL, "v-sub", "v@example.com", h.wall.Now()); err != nil {
		t.Fatal(err)
	}

	label := h.registerOver(bobsMachine, true).Label

	if status, _ := h.pair(bobsMachine, "alpha-bravo-charlie-delta"); status/100 != 2 {
		t.Fatalf("pairing: status %d", status)
	}

	if status, body := page.Submit("bind", url.Values{"label": {label}, "code": {"alpha-bravo-charlie-delta"}}); status/100 != 2 {
		t.Fatalf("binding: %d %s", status, body)
	}

	if rec := h.enableCrossUser(); rec.Code/100 != 2 {
		t.Fatalf("turning cross-user features on: %d %s", rec.Code, rec.Body)
	}

	h.claim(bobsMachine, "L-v", wire.ReachUser, name("v"), "v")

	if rec := h.admin("POST", AdminPathCrossUser, map[string]bool{"enable": false}); rec.Code/100 != 2 {
		t.Fatalf("turning cross-user features off: %d %s", rec.Code, rec.Body)
	}

	h.lapse()
	h.pass(31 * 24 * time.Hour)
	h.b.Sweep()

	return h
}

// TestARefusedCoworkerKeepsItsLapsedLeases catches the 30-day drop applied to a machine that the broker
// itself keeps from making contact.
func TestARefusedCoworkerKeepsItsLapsedLeases(t *testing.T) {
	h := refusedCoworker(t)

	if got := len(h.b.Leases()); got != 1 {
		t.Fatalf("%d leases while the features are off, want the coworker's", got)
	}

	if rec := h.enableCrossUser(); rec.Code/100 != 2 {
		t.Fatalf("turning cross-user features on: %d %s", rec.Code, rec.Body)
	}

	// The sweeper runs before the coworker's node has had its next try.
	h.pass(testTerm / 10)
	h.b.Sweep()

	h.registerOver(bobsMachine, true)

	if got := h.renew(bobsMachine, "L-v"); got[0].Code != wire.CodeRevived {
		t.Errorf("renewal = %+v, want the lease revived", got[0])
	}
}

// TestTheDropAppliesAgainATermAfterTheFeaturesComeBackOn catches lapsed leases kept for good once their
// label was refused for a while.
func TestTheDropAppliesAgainATermAfterTheFeaturesComeBackOn(t *testing.T) {
	h := refusedCoworker(t)

	if rec := h.enableCrossUser(); rec.Code/100 != 2 {
		t.Fatalf("turning cross-user features on: %d %s", rec.Code, rec.Body)
	}

	h.pass(testTerm + time.Second)
	h.b.Sweep()

	if got := len(h.b.Leases()); got != 0 {
		t.Errorf("%d leases a term after the features came back, want the unseen one dropped", got)
	}
}

// TestTurningTheFeaturesOnAgainDoesNotRestartTheWait catches a repeat of the enable command that puts off
// the drop for every label.
func TestTurningTheFeaturesOnAgainDoesNotRestartTheWait(t *testing.T) {
	h := refusedCoworker(t)

	enable := func() {
		t.Helper()

		if rec := h.enableCrossUser(); rec.Code/100 != 2 {
			t.Fatalf("turning cross-user features on: %d %s", rec.Code, rec.Body)
		}
	}

	enable()
	h.pass(testTerm * 3 / 4)
	enable()
	h.pass(testTerm / 2)
	h.b.Sweep()

	if got := len(h.b.Leases()); got != 0 {
		t.Errorf("%d leases past a term after the features came back, want the unseen one dropped", got)
	}
}
