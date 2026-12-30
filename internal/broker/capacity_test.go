package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/wire"
)

// newCappedHarness is a broker that holds at most limit unapproved labels, each for a day.
func newCappedHarness(t *testing.T, limit int) *harness {
	t.Helper()

	return newHarness(t, func(c *Config) {
		c.Limits.UnapprovedLabels = limit
		c.Limits.UnapprovedExpiry = 24 * time.Hour
	})
}

func machine(i int) nodeID {
	return nodeID{Machine: fmt.Sprintf("m-%03d", i), UID: 501, Key: fmt.Sprintf("key-%03d", i)}
}

func labelFor(n nodeID) string { return DeriveLabel(n.Machine, n.UID) }

func fingerprintOf(n nodeID) string { return wire.Fingerprint(keyHash(n.Key)) }

func (h *harness) hasLabel(n nodeID) bool {
	_, ok := h.data().Labels[labelFor(n)]

	return ok
}

func (h *harness) unapprovedCount() int {
	d := h.data()
	count := 0

	for label := range d.Labels {
		if unapprovedLabel(d, label) {
			count++
		}
	}

	return count
}

func (h *harness) stateCount() int {
	h.b.mu.Lock()
	defer h.b.mu.Unlock()

	return len(h.b.nodes)
}

// TestAFloodStopsAtTheCap catches a registration path that adds a label past the cap, one that evicts
// a busier label than the idlest, and an eviction that leaves the label's state in memory.
func TestAFloodStopsAtTheCap(t *testing.T) {
	h := newCappedHarness(t, 3)
	h.pastGrace()

	for i := range 3 {
		h.register(machine(i))
		h.pass(time.Second)
	}

	before := h.writes()

	h.register(machine(3))

	if got := h.writes() - before; got != 1 {
		t.Errorf("an eviction and its registration took %d writes, want 1", got)
	}

	for i := 4; i < 20; i++ {
		h.pass(time.Second)
		h.register(machine(i))
	}

	d := h.data()

	if got := h.unapprovedCount(); got != 3 {
		t.Errorf("unapproved labels = %d, want the cap of 3", got)
	}

	if len(d.Nodes) != 3 || len(d.Pins) != 3 || h.stateCount() != 3 {
		t.Errorf("nodes %d, pins %d, states in memory %d, want 3 of each", len(d.Nodes), len(d.Pins), h.stateCount())
	}

	for i := 17; i < 20; i++ {
		if !h.hasLabel(machine(i)) {
			t.Errorf("machine %d was evicted, though others were idle longer", i)
		}
	}
}

type oversizeTest struct {
	Name     string
	Machine  int
	Host     int
	User     int
	Version  int
	Accepted bool
}

var oversizeTests = []oversizeTest{
	{Name: "every field at the limit", Machine: 256, Host: 256, User: 256, Version: 256, Accepted: true},
	{Name: "machine ID over", Machine: 257, Host: 8, User: 8},
	{Name: "host name over", Machine: 8, Host: 257, User: 8},
	{Name: "user name over", Machine: 8, Host: 8, User: 257},
	{Name: "a host name of megabytes", Machine: 8, Host: 7 << 20, User: 8},
	{Name: "node version over", Machine: 8, Host: 8, User: 8, Version: 257},
	{Name: "a node version of megabytes", Machine: 8, Host: 8, User: 8, Version: 7 << 20},
}

// TestARegistrationFieldOverItsLimitWritesNothing catches a size limit that is checked after the store
// write, or not at all.
func TestARegistrationFieldOverItsLimitWritesNothing(t *testing.T) {
	for _, test := range oversizeTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			before := h.writes()
			n := nodeID{Machine: strings.Repeat("m", test.Machine), UID: 501, Key: "key"}

			resp := h.do(http.MethodPost, wire.PathRegister, n, wire.Register{
				Version: wire.Current, MachineID: n.Machine, UID: n.UID,
				Host: strings.Repeat("h", test.Host), User: strings.Repeat("u", test.User),
				NodeVersion: strings.Repeat("v", test.Version),
			})

			if test.Accepted {
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status %d, want the registration accepted", resp.StatusCode)
				}

				return
			}

			var e wire.Error
			if err := json.NewDecoder(resp.Body).Decode(&e); err != nil {
				t.Fatal(err)
			}

			if resp.StatusCode != http.StatusRequestEntityTooLarge || e.Code != wire.CodeTooLarge {
				t.Errorf("status %d code %q, want a size refusal", resp.StatusCode, e.Code)
			}

			if h.writes() != before || h.stateCount() != 0 || len(h.data().Labels) != 0 {
				t.Errorf("a refused registration wrote %d times and left %d states", h.writes()-before, h.stateCount())
			}
		})
	}
}

func TestAPairingHashOverItsLimitWritesNothing(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)

	before := h.writes()
	resp := h.do(http.MethodPost, wire.PathPair, laptop, wire.Pair{Version: wire.Current, PairingHash: strings.Repeat("a", 129)})

	if resp.StatusCode != http.StatusRequestEntityTooLarge || h.writes() != before {
		t.Errorf("status %d after %d writes, want a size refusal and none", resp.StatusCode, h.writes()-before)
	}

	if status, _ := h.pair(laptop, "a real code"); status != http.StatusOK {
		t.Errorf("a hash of the usual length: status %d", status)
	}
}

// TestAnIdleUnapprovedLabelExpiresWithEverythingThatNamesIt catches a removal that leaves a record
// behind, which a host that later takes the label would inherit.
func TestAnIdleUnapprovedLabelExpiresWithEverythingThatNamesIt(t *testing.T) {
	h := newCappedHarness(t, 10)
	h.twoNodes()

	label := labelFor(laptop)

	if status, _ := h.pair(laptop, "code"); status != http.StatusOK {
		t.Fatal("pairing failed")
	}

	h.claim(laptop, "lapses", wire.ReachUser, name("a"), "a")
	h.claim(laptop, "ended", wire.ReachUser, name("b"), "b")

	if rec := h.admin(http.MethodPost, AdminPathBreak, map[string]string{"lease_id": "ended"}); rec.Code/100 != 2 {
		t.Fatalf("break: %d %s", rec.Code, rec.Body)
	}

	h.edit(func(d *Data) {
		d.Bindings[label] = BindingRecord{LastBoundUser: "user"}
		d.Sessions[label] = map[string]SessionRecord{"session": {}}
	})

	h.pastGrace()
	h.b.Sweep()

	if v := h.b.Leases(); len(v) != 1 || v[0].State != wire.StateLapsed || len(h.b.Facts()) != 1 {
		t.Fatalf("setup: leases %+v, facts %+v", v, h.b.Facts())
	}

	h.pass(24 * time.Hour)
	h.b.Sweep()

	d := h.data()
	_, node := d.Nodes[laptop.key().String()]
	_, row := d.Labels[label]
	_, pin := d.Pins[label]
	_, code := d.PairingCodes[label]

	if node || row || pin || code {
		t.Errorf("left behind: node %v, row %v, pin %v, pairing code %v", node, row, pin, code)
	}

	if _, bound := d.Bindings[label]; bound || len(d.Sessions[label]) != 0 {
		t.Errorf("left behind: bindings %v, sessions %v", d.Bindings, d.Sessions)
	}

	if len(h.b.Leases()) != 0 || len(h.b.Facts()) != 0 || len(d.Leases) != 0 {
		t.Errorf("leases %v, facts %v, stored %v", h.b.Leases(), h.b.Facts(), d.Leases)
	}

	h.b.mu.Lock()
	defer h.b.mu.Unlock()

	if len(h.b.nodes) != 0 || len(h.b.contacts.at) != 0 || len(h.b.dl) != 0 {
		t.Errorf("memory: %d states, %d contacts, %d deadlines", len(h.b.nodes), len(h.b.contacts.at), len(h.b.dl))
	}
}

// TestRemovingALabelDropsTheDelegationsToIt catches a removal that leaves a delegation behind for the
// next holder of the label. A delegation protects a label from expiry and eviction, so only the removal
// itself can show this.
func TestRemovingALabelDropsTheDelegationsToIt(t *testing.T) {
	d := &Data{Delegations: map[string]map[string]time.Time{
		"only":  {"gone": wallStart},
		"mixed": {"gone": wallStart, "kept": wallStart},
	}}

	removeLabelsInto(d, &gstate{}, []string{"gone"})

	if len(d.Delegations) != 1 || len(d.Delegations["mixed"]) != 1 {
		t.Errorf("delegations = %v, want only the one to the label that stayed", d.Delegations)
	}
}

// TestALabelThatHoldsADelegationIsNeverRemoved catches an expiry or eviction that strips a delegation. A
// user grants one with a sign-in, to a label nobody approved yet, and it takes effect once the label is
// bound. Only a proof of the same kind may take it away.
func TestALabelThatHoldsADelegationIsNeverRemoved(t *testing.T) {
	h := newCappedHarness(t, 2)

	user, err := h.b.AdmitUser(createIssuer, "coworker", "c@example.com", h.wall.Now())
	if err != nil {
		t.Fatal(err)
	}

	h.register(laptop)

	if _, err := h.b.GrantDelegation(createIssuer, "coworker", labelFor(laptop), h.wall.Now()); err != nil {
		t.Fatal(err)
	}

	h.pass(48 * time.Hour)
	h.b.Sweep()

	for i := range 6 {
		h.pass(time.Second)
		h.register(machine(i))
	}

	if _, ok := h.data().Delegations[user.ID][labelFor(laptop)]; !ok || !h.hasLabel(laptop) {
		t.Errorf("label kept %v, delegations %v", h.hasLabel(laptop), h.data().Delegations)
	}
}

type survivorTest struct {
	Name string

	// Prepare gives the registered label of the laptop the state the case is about.
	Prepare  func(t *testing.T, h *harness)
	Survives bool
}

var survivorTests = []survivorTest{
	{Name: "pinned", Survives: true, Prepare: func(t *testing.T, h *harness) {
		if _, err := h.b.Approve(labelFor(laptop), fingerprintOf(laptop)); err != nil {
			t.Fatal(err)
		}
	}},
	{Name: "awaited", Survives: true, Prepare: func(t *testing.T, h *harness) {
		if _, err := h.b.Approve(labelFor(laptop), "0000-0000-0000-0000"); err != nil {
			t.Fatal(err)
		}
	}},
	{Name: "forgotten", Survives: true, Prepare: func(t *testing.T, h *harness) {
		if err := h.b.Forget(labelFor(laptop)); err != nil {
			t.Fatal(err)
		}
	}},
	{Name: "open stream", Survives: true, Prepare: func(t *testing.T, h *harness) {
		h.openStream(laptop)
	}},
	{Name: "live lease", Survives: true, Prepare: func(t *testing.T, h *harness) {
		h.claim(laptop, "L1", wire.ReachUser, name("svc"), "a")

		// The lease stays live, since the broker's monotonic clock does not move past its term.
		h.b.mu.Lock()
		h.b.dl["L1"] = 1000 * time.Hour
		h.b.mu.Unlock()
	}},
	{Name: "lapsed lease only", Prepare: func(t *testing.T, h *harness) {
		h.claim(laptop, "L1", wire.ReachUser, name("svc"), "a")
	}},
	{Name: "nothing", Prepare: func(*testing.T, *harness) {}},
}

// TestWhatProtectsALabel catches expiry or eviction that removes a label holding authority or in use,
// and one that lets a lapsed lease hold a place under the cap.
func TestWhatProtectsALabel(t *testing.T) {
	for _, test := range survivorTests {
		t.Run("expiry/"+test.Name, func(t *testing.T) {
			h := newCappedHarness(t, 10)
			h.register(laptop)
			test.Prepare(t, h)

			h.pass(25 * time.Hour)
			h.b.Sweep()

			if got := h.hasLabel(laptop); got != test.Survives {
				t.Errorf("label kept = %v, want %v", got, test.Survives)
			}
		})

		t.Run("flood/"+test.Name, func(t *testing.T) {
			h := newCappedHarness(t, 2)
			h.register(laptop)
			test.Prepare(t, h)

			h.pastGrace()

			for i := range 6 {
				h.pass(time.Second)
				h.register(machine(i))
			}

			if got := h.hasLabel(laptop); got != test.Survives {
				t.Errorf("label kept = %v, want %v", got, test.Survives)
			}
		})
	}
}

// TestARefusalAtTheCapNamesTheWayInAndLeavesNoState catches a refusal that builds the node's state
// anyway, writes, or leaves the operator without the command that lets the machine in.
func TestARefusalAtTheCapNamesTheWayInAndLeavesNoState(t *testing.T) {
	h := newCappedHarness(t, 1)
	h.register(laptop)
	h.openStream(laptop)
	h.pastGrace()

	before := h.writes()

	_, e := h.tryRegister(studio)
	if e == nil || e.Code != wire.CodeUnavailable {
		t.Fatalf("registration past a full cap = %+v", e)
	}

	fp := fingerprintOf(studio)
	for _, want := range []string{"nitipan broker approve " + fp, "nitipan broker admit-machine " + fp} {
		if !strings.Contains(e.Message, want) {
			t.Errorf("refusal %q does not say %q", e.Message, want)
		}
	}

	if h.writes() != before || h.stateCount() != 1 {
		t.Errorf("a refusal wrote %d times and left %d states", h.writes()-before, h.stateCount())
	}

	if _, e := h.tryRegister(laptop); e != nil {
		t.Errorf("a label the store holds is not held to the cap: %+v", e)
	}
}

// TestAStoreOverTheCapLosesOnlyUnprotectedLabels catches an eviction that takes a protected label to
// reach the cap, or one that stops at a single label while more may go.
func TestAStoreOverTheCapLosesOnlyUnprotectedLabels(t *testing.T) {
	var limit int

	h := newHarness(t, func(c *Config) { c.Limits.UnapprovedLabels = limit })

	for i := range 5 {
		h.register(machine(i))
		h.pass(time.Second)
	}

	limit = 2
	h.restart(nil)

	for i := range 3 {
		h.register(machine(i))
		h.openStream(machine(i))
	}

	h.pastGrace()
	h.register(machine(5))

	for i, kept := range []bool{true, true, true, false, false, true} {
		if got := h.hasLabel(machine(i)); got != kept {
			t.Errorf("machine %d kept = %v, want %v", i, got, kept)
		}
	}
}

// TestAnEvictedNodeThatStayedUpHandlesItsNewEvents catches event IDs that start over when the broker
// drops a node's state. The node remembers the IDs it handled, so it would ack a reused one without
// handling the event.
func TestAnEvictedNodeThatStayedUpHandlesItsNewEvents(t *testing.T) {
	h := newCappedHarness(t, 1)
	h.pastGrace()
	h.register(laptop)

	first, err := h.b.Enqueue(laptop.key(), "test", 1)
	if err != nil {
		t.Fatal(err)
	}

	h.pass(time.Second)
	h.register(studio)

	if h.hasLabel(laptop) {
		t.Fatal("setup: the laptop was not evicted")
	}

	h.pass(time.Second)
	h.register(laptop)

	second, err := h.b.Enqueue(laptop.key(), "test", 2)
	if err != nil {
		t.Fatal(err)
	}

	if first == second {
		t.Errorf("event ID %s was used again after the eviction", first)
	}
}

type staleHandlerTest struct {
	Name string
	Body any
	Run  func(b *Broker, w http.ResponseWriter, r *http.Request, key NodeKey)
}

var staleHandlerTests = []staleHandlerTest{
	{Name: "stream", Run: (*Broker).handleStream},
	{Name: "heartbeat", Run: (*Broker).handleHeartbeat, Body: wire.Heartbeat{Version: wire.Current}},
	{Name: "snapshot", Run: (*Broker).handleSnapshot, Body: wire.Snapshot{Version: wire.Current}},
	{Name: "ack", Run: (*Broker).handleAck, Body: wire.Ack{Version: wire.Current, EventID: "e"}},
	{Name: "claim", Run: (*Broker).handleClaim, Body: wire.Claim{
		Version: wire.Current, ID: "L1", Reach: wire.ReachUser, Entries: name("svc"), Derivation: 1, Anchor: "a", Holder: holder("a"),
	}},
	{Name: "renew", Run: (*Broker).handleRenew, Body: wire.Renew{Version: wire.Current}},
	{Name: "release", Run: (*Broker).handleRelease, Body: wire.Release{Version: wire.Current, RequestID: "r", ID: "L1"}},
	{Name: "break", Run: (*Broker).handleBreak, Body: wire.Break{Version: wire.Current, RequestID: "r", ID: "L1"}},
	{Name: "fence report", Run: (*Broker).handleFence, Body: wire.FenceReport{Version: wire.Current, Token: 1}},
	{Name: "mail send", Run: (*Broker).handleMailSend, Body: wire.MailSend{Version: wire.Current}},
	{Name: "mail ack", Run: (*Broker).handleMailAck, Body: wire.MailAck{Version: wire.Current}},
	{Name: "mail report", Run: (*Broker).handleMailReport, Body: wire.MailReport{Version: wire.Current, Complete: true}},
	{Name: "mail status", Run: (*Broker).handleMailStatus, Body: wire.MailStatusRequest{Version: wire.Current, ID: mailIDs[0]}},
}

// TestAHandlerWritesNothingForANodeRemovedAfterItsKeyWasChecked catches a handler that trusts the key
// check made before it took the lock. A forget or an eviction can land in between. Calling the handler
// directly after the removal is that interleaving.
func TestAHandlerWritesNothingForANodeRemovedAfterItsKeyWasChecked(t *testing.T) {
	for _, test := range staleHandlerTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.register(laptop)

			if err := h.b.Forget(labelFor(laptop)); err != nil {
				t.Fatal(err)
			}

			h.b.mu.Lock()
			clear(h.b.nodes)
			h.b.mu.Unlock()

			// A message whose sender was detached names no label, as a node with no record does.
			h.edit(func(d *Data) {
				d.Mail[mailIDs[0]] = MailRecord{
					ID: mailIDs[0], Kind: wire.EventMail, ToLabel: "elsewhere", Stage: wire.StageQueued,
					StageAt: h.wall.Now(), EnqueuedAt: h.wall.Now(),
				}
			})

			before := h.writes()

			body, err := json.Marshal(test.Body)
			if err != nil {
				t.Fatal(err)
			}

			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
			r.Header.Set("Authorization", "Bearer "+laptop.Key)

			// A stream that attached anyway returns at once, so it cannot hang the test.
			ctx, cancel := context.WithCancel(r.Context())
			cancel()

			w := httptest.NewRecorder()
			test.Run(h.b, w, r.WithContext(ctx), laptop.key())

			if w.Code != http.StatusUnauthorized {
				t.Errorf("status %d, want the key refused", w.Code)
			}

			if h.writes() != before || h.stateCount() != 0 || len(h.data().Leases) != 0 {
				t.Errorf("wrote %d times, %d states, %d leases", h.writes()-before, h.stateCount(), len(h.data().Leases))
			}
		})
	}
}

type heldLabelTest struct {
	Name string
	Hold func(d *Data, label string)
}

var heldLabelTests = []heldLabelTest{
	{Name: "minimal row", Hold: func(d *Data, label string) {
		d.Labels[label] = LabelRecord{MachineID: studio.Machine, UID: studio.UID}
	}},
	{Name: "tombstone", Hold: func(d *Data, label string) {
		d.Tombstones[label] = TombstoneRecord{MachineID: studio.Machine, UID: studio.UID}
	}},
}

// TestADeletedLabelStaysItsMachines catches a collision check that reads only full rows, and an expiry
// or eviction that removes what holds a deleted label.
func TestADeletedLabelStaysItsMachines(t *testing.T) {
	for _, test := range heldLabelTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, func(c *Config) {
				c.Limits.UnapprovedLabels = 1
				c.Limits.UnapprovedExpiry = time.Hour
				c.Derive = func(machineID string, uid int) string {
					if machineID == studio.Machine || machineID == laptop.Machine {
						return "shared-label"
					}

					return DeriveLabel(machineID, uid)
				}
			})

			h.edit(func(d *Data) { test.Hold(d, "shared-label") })
			h.pass(48 * time.Hour)

			h.register(machine(1))
			h.b.Sweep()

			if _, e := h.tryRegister(laptop); e == nil || e.Code != wire.CodeLabelConflict {
				t.Fatalf("another machine took the label: %+v", e)
			}

			h.pass(time.Second)

			if _, e := h.tryRegister(studio); e != nil {
				t.Fatalf("the label's own machine: %+v", e)
			}

			// A held label is not yet counted, so its machine's registration is held to the cap.
			if got := h.unapprovedCount(); got != 1 {
				t.Errorf("unapproved labels = %d, want the cap of 1", got)
			}
		})
	}
}

// writeStore returns the store file's contents with edit applied, for a restart from them.
func (h *harness) writeStore(edit func(map[string]any)) []byte {
	h.t.Helper()

	raw, err := os.ReadFile(h.path)
	if err != nil {
		h.t.Fatal(err)
	}

	var full map[string]any
	if err := json.Unmarshal(raw, &full); err != nil {
		h.t.Fatal(err)
	}

	edit(full)

	out, err := json.Marshal(full)
	if err != nil {
		h.t.Fatal(err)
	}

	return out
}

func labelsOf(d *Data) []string {
	return slices.Sorted(maps.Keys(d.Labels))
}
