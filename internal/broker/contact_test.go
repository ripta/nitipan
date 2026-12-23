package broker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/monoclock"
	"github.com/space-armada/nitipan/internal/wire"
)

// awakeOnly reads a fake clock without the time it slept, as Go's monotonic clock does.
type awakeOnly struct{ c *monoclock.Fake }

func (a awakeOnly) Now() time.Duration {
	slept, _ := a.c.Slept()

	return a.c.Now() - slept
}

func (h *harness) heartbeat(n nodeID) {
	h.t.Helper()

	status := h.call(n, wire.PathHeartbeat, wire.Heartbeat{Version: wire.Current}, nil)
	if status != http.StatusNoContent {
		h.t.Fatalf("heartbeat of %s: status %d", n.Machine, status)
	}
}

func (h *harness) sleep(d time.Duration) {
	h.clock.Sleep(d)
	h.wall.Set(h.wall.Now().Add(d))
}

// TestAConnectedNodeKeepsItsLabelAcrossARestartAndAnUpgrade catches an expiry that reads the
// registration time, a last contact that never reaches the store, and a first start that expires labels
// by times an older broker set.
func TestAConnectedNodeKeepsItsLabelAcrossARestartAndAnUpgrade(t *testing.T) {
	h := newCappedHarness(t, 10)
	h.register(laptop)

	// Three times the expiry period, with a heartbeat each hour and no stream to protect the label.
	for range 72 {
		h.pass(time.Hour)
		h.heartbeat(laptop)
		h.b.Sweep()
	}

	h.restart(nil)
	h.pastGrace()
	h.b.Sweep()

	if !h.hasLabel(laptop) {
		t.Fatal("a connected node lost its label across a restart")
	}

	// A store from before the upgrade holds only the registration time, and no stamp.
	old := h.writeStore(func(full map[string]any) {
		delete(full, "contact_stamped")

		labels, _ := full["labels"].(map[string]any)

		row, ok := labels[labelFor(laptop)].(map[string]any)
		if !ok {
			t.Fatal("setup: the store holds no row for the laptop")
		}

		row["last_seen"] = wallStart.Format(time.RFC3339Nano)
	})

	h.restart(old)
	h.pastGrace()
	h.b.Sweep()

	if !h.hasLabel(laptop) {
		t.Fatal("the first start after the upgrade expired a label it had not stamped")
	}

	// The node went offline just before the upgrade, so it keeps a full period from that start.
	h.pass(24*time.Hour - 2*testTerm)
	h.b.Sweep()

	if !h.hasLabel(laptop) {
		t.Fatal("the label expired within a period of the first start")
	}

	h.pass(2 * testTerm)
	h.b.Sweep()

	if h.hasLabel(laptop) {
		t.Fatal("the label outlived a full period from the first start")
	}
}

func TestBindingsShowsTheLastContactOfAConnectedNode(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)

	if _, err := h.b.Approve(labelFor(laptop), fingerprintOf(laptop)); err != nil {
		t.Fatal(err)
	}

	h.pass(30 * time.Minute)

	before := h.writes()
	h.heartbeat(laptop)

	var ans AdminBindings
	if err := json.Unmarshal(h.admin(http.MethodGet, AdminPathBindings, nil).Body.Bytes(), &ans); err != nil {
		t.Fatal(err)
	}

	if len(ans.Bindings) != 1 || !ans.Bindings[0].LastSeen.Equal(h.wall.Now()) {
		t.Errorf("bindings = %+v, want last seen %s", ans.Bindings, h.wall.Now())
	}

	if h.writes() != before {
		t.Errorf("a heartbeat wrote the store %d times", h.writes()-before)
	}
}

// TestOpeningStreamsInALoopWritesNothing catches a save on stream open or close, which any registered
// key could drive as fast as it likes.
func TestOpeningStreamsInALoopWritesNothing(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)

	before := h.writes()

	for range 20 {
		h.pass(time.Second)
		_, resp, cancel := h.openStream(laptop)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("stream: status %d", resp.StatusCode)
		}

		cancel()
		h.b.Sweep()
	}

	if h.writes() != before {
		t.Errorf("the loop wrote the store %d times", h.writes()-before)
	}
}

// TestLastContactIsSavedOncePerInterval catches a save on every heartbeat or every sweep, and one that
// never happens.
func TestLastContactIsSavedOncePerInterval(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Limits.ContactSaveInterval = 10 * time.Minute })
	h.twoNodes()

	before := h.writes()

	// Three intervals of a heartbeat and a sweep every minute.
	for range 30 {
		h.pass(time.Minute)
		h.heartbeat(laptop)
		h.heartbeat(studio)
		h.b.Sweep()
	}

	if got := h.writes() - before; got != 3 {
		t.Errorf("three intervals took %d writes, want 3", got)
	}

	for _, n := range []nodeID{laptop, studio} {
		if got := h.data().Labels[labelFor(n)].LastSeen; !got.Equal(h.wall.Now()) {
			t.Errorf("stored last seen of %s = %s, want %s", n.Machine, got, h.wall.Now())
		}
	}

	for range 100 {
		h.b.Sweep()
	}

	h.pass(time.Minute)
	h.heartbeat(laptop)
	h.pass(time.Minute)

	// Another write carries the changed time, so the sweeper has nothing left to save for it.
	h.register(machine(1))

	if got := h.data().Labels[labelFor(laptop)].LastSeen; !got.Equal(h.wall.Now().Add(-time.Minute)) {
		t.Errorf("a write made for another reason did not carry the time: %s", got)
	}
}

func TestAPairingCallCountsAsContact(t *testing.T) {
	h := newCappedHarness(t, 2)
	h.pastGrace()
	h.register(laptop)
	h.pass(time.Second)
	h.register(studio)
	h.pass(time.Second)

	if status, _ := h.pair(laptop, "code"); status != http.StatusOK {
		t.Fatal("pairing failed")
	}

	h.pass(time.Second)
	h.register(machine(1))

	if !h.hasLabel(laptop) || h.hasLabel(studio) {
		t.Errorf("after pairing, labels = %v, want the studio evicted and not the laptop", labelsOf(h.data()))
	}
}

type graceTest struct {
	Name string

	// Interrupt puts the broker at the start of a new grace, with the laptop long idle.
	Interrupt func(h *harness)
}

var graceTests = []graceTest{
	{Name: "a start", Interrupt: func(h *harness) {
		h.pass(48 * time.Hour)
		h.restart(nil)
	}},
	{Name: "a wake the timer saw", Interrupt: func(h *harness) {
		h.sleep(48 * time.Hour)
		h.b.Sweep()
	}},
	{Name: "a wake no timer saw yet", Interrupt: func(h *harness) {
		h.sleep(48 * time.Hour)
	}},
}

// TestNothingExpiresOrIsEvictedDuringTheGrace catches an expiry that runs before connected nodes came
// back, and sleep detection that only the timer runs. A request handled right after a wake must not
// expire anything.
func TestNothingExpiresOrIsEvictedDuringTheGrace(t *testing.T) {
	for _, test := range graceTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, func(c *Config) {
				c.Limits.UnapprovedLabels = 2
				c.Limits.UnapprovedExpiry = 24 * time.Hour
				if fake, ok := c.Clock.(*monoclock.Fake); ok {
					c.Awake = awakeOnly{fake}
				}
			})

			h.register(laptop)
			h.register(studio)
			h.pastGrace()
			test.Interrupt(h)

			// The studio is the first thing the broker hears from.
			h.snapshot(studio)

			if !h.hasLabel(laptop) {
				t.Fatal("a label expired during the grace")
			}

			if _, e := h.tryRegister(machine(1)); e == nil || e.Code != wire.CodeUnavailable {
				t.Fatalf("a new label at a full cap during the grace = %+v, want refused", e)
			}

			h.pastGrace()
			h.b.Sweep()

			if h.hasLabel(laptop) {
				t.Fatal("the idle label stayed once the grace was over")
			}
		})
	}
}

// TestARepeatRegistrationWritesNothing catches a repeat that still stamps the stored times, which
// made every retry of an unpaired or reconnecting node rewrite the whole store.
func TestARepeatRegistrationWritesNothing(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)

	before := h.writes()

	for range 5 {
		h.pass(time.Second)
		h.register(laptop)
	}

	if got := h.writes() - before; got != 0 {
		t.Errorf("repeats wrote the store %d times", got)
	}

	if got := h.b.Pending(); len(got) != 1 || len(got[0].Keys) != 1 || !got[0].Keys[0].At.Equal(h.wall.Now()) {
		t.Errorf("pending = %+v, want the last presentation at %s", got, h.wall.Now())
	}

	h.b.mu.Lock()
	contact, conn := h.b.lastContactLocked(labelFor(laptop)), h.b.nodes[laptop.key()].conn
	h.b.mu.Unlock()

	if !contact.Equal(h.wall.Now()) || conn != 6 {
		t.Errorf("last contact %s after %d connections, want %s after 6", contact, conn, h.wall.Now())
	}
}

type changedRegistrationTest struct {
	Name string

	// Change edits the registration that follows the first one.
	Change func(*wire.Register)
}

var changedRegistrationTests = []changedRegistrationTest{
	{Name: "host name", Change: func(r *wire.Register) { r.Host = "renamed" }},
	{Name: "user name", Change: func(r *wire.Register) { r.User = "renamed" }},
	{Name: "mail capability", Change: func(r *wire.Register) { r.MailCapability = wire.MailCapability }},
	{Name: "scheme", Change: func(r *wire.Register) { r.HTTPS = false }},
}

// TestARegistrationThatChangesSomethingIsWritten catches a comparison that misses a stored field.
func TestARegistrationThatChangesSomethingIsWritten(t *testing.T) {
	for _, test := range changedRegistrationTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			req := wire.Register{Version: wire.Current, MachineID: laptop.Machine, UID: laptop.UID, User: "u", Host: "h", HTTPS: true}

			if status := h.call(laptop, wire.PathRegister, req, nil); status != http.StatusOK {
				t.Fatalf("register: status %d", status)
			}

			before := h.writes()
			test.Change(&req)

			if status := h.call(laptop, wire.PathRegister, req, nil); status != http.StatusOK {
				t.Fatalf("register: status %d", status)
			}

			if got := h.writes() - before; got != 1 {
				t.Errorf("the change wrote the store %d times, want once", got)
			}
		})
	}
}

// TestPresentationTimesAreSavedInBatches catches a time that stays in memory for good, which a restart
// would lose, and a save for each repeat.
func TestPresentationTimesAreSavedInBatches(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Limits.ContactSaveInterval = 10 * time.Minute })
	h.register(laptop)

	hash := keyHash(laptop.Key)
	before := h.writes()

	h.pass(time.Minute)
	h.register(laptop)
	h.b.Sweep()

	if h.writes() != before {
		t.Fatalf("a repeat within the interval wrote %d times", h.writes()-before)
	}

	h.pass(10 * time.Minute)
	h.b.Sweep()

	want := h.wall.Now().Add(-10 * time.Minute)
	if got := h.data().Pins[labelFor(laptop)].Pending[hash]; h.writes() != before+1 || !got.Equal(want) {
		t.Errorf("after the interval %d writes stored %s, want one storing %s", h.writes()-before, got, want)
	}
}

// TestPendingKeysAreEvictedByLastPresentation catches an eviction by first presentation, which would drop
// a key the machine went back to and presented a moment ago. A repeat that writes nothing is always from
// the key holding the node, whose stored time is already the latest, so the order needs no time that is
// only in memory.
func TestPendingKeysAreEvictedByLastPresentation(t *testing.T) {
	h := newHarness(t, nil)

	key := func(i int) nodeID {
		return nodeID{Machine: laptop.Machine, UID: laptop.UID, Key: fmt.Sprintf("key-%d", i)}
	}

	for i := range maxPendingKeys {
		h.pass(time.Second)
		h.register(key(i))
	}

	// The first key takes the node back.
	h.pass(time.Second)
	h.register(key(0))
	h.pass(time.Second)
	h.register(key(maxPendingKeys))

	pending := h.data().Pins[labelFor(laptop)].Pending

	if _, ok := pending[keyHash(key(0).Key)]; !ok {
		t.Error("the key presented a moment ago was evicted")
	}

	if _, ok := pending[keyHash(key(1).Key)]; ok || len(pending) != maxPendingKeys {
		t.Errorf("%d pending keys, want %d without the one presented longest ago", len(pending), maxPendingKeys)
	}
}

// TestARefusedPingIsNotContact catches a ping that keeps a waiting machine's label from being the
// idlest, which would let a host that only pings hold the cap.
func TestARefusedPingIsNotContact(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)

	h.edit(func(d *Data) { d.CrossUserEnabled = true })

	contact := func() time.Time {
		h.b.mu.Lock()
		defer h.b.mu.Unlock()

		return h.b.lastContactLocked(labelFor(laptop))
	}

	was := contact()
	h.pass(time.Hour)

	if status := h.call(laptop, wire.PathPing, wire.Ping{Version: wire.Current}, nil); status != http.StatusForbidden {
		t.Fatalf("ping: status %d, want a refusal", status)
	}

	if got := contact(); !got.Equal(was) {
		t.Errorf("a refused ping moved last contact from %s to %s", was, got)
	}
}
