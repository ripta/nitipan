package broker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/wire"
)

type heldOnlyTest struct {
	Name string

	// Run asks the broker about a label that only a minimal row or a tombstone holds.
	Run func(t *testing.T, h *harness, label string) error
}

var heldOnlyTests = []heldOnlyTest{
	{Name: "address", Run: func(_ *testing.T, h *harness, label string) error {
		_, err := h.b.ValidateAddress("someone@" + label)

		return err
	}},
	{Name: "approve", Run: func(_ *testing.T, h *harness, label string) error {
		_, err := h.b.Approve(label, "0000-0000-0000-0000")

		return err
	}},
	{Name: "forget", Run: func(_ *testing.T, h *harness, label string) error {
		return h.b.Forget(label)
	}},
	{Name: "delegation", Run: func(t *testing.T, h *harness, label string) error {
		if _, err := h.b.AdmitUser(createIssuer, "coworker", "c@example.com", h.wall.Now()); err != nil {
			t.Fatal(err)
		}

		_, err := h.b.GrantDelegation(createIssuer, "coworker", label, h.wall.Now())

		return err
	}},
}

// TestALabelOnlyHeldIsUnknown catches a command that treats a minimal row as a label it knows. Writing
// a pin or a delegation onto such a row would turn it into a label with authority.
func TestALabelOnlyHeldIsUnknown(t *testing.T) {
	for _, hold := range heldLabelTests {
		for _, test := range heldOnlyTests {
			t.Run(hold.Name+"/"+test.Name, func(t *testing.T) {
				h := newHarness(t, nil)
				label := labelFor(studio)

				h.edit(func(d *Data) { hold.Hold(d, label) })

				if err := test.Run(t, h, label); !errors.Is(err, ErrUnknownLabel) {
					t.Errorf("err = %v, want ErrUnknownLabel", err)
				}

				d := h.data()
				if _, pinned := d.Pins[label]; pinned || len(d.Delegations) != 0 {
					t.Errorf("wrote a pin %v or a delegation %v", pinned, d.Delegations)
				}

				if got := h.b.Pending(); len(got) != 0 {
					t.Errorf("pending lists %+v", got)
				}
			})
		}
	}
}

// TestMailToALabelOnlyHeldFindsNoMachine catches a send that reads a minimal row as a machine the broker
// has seen.
func TestMailToALabelOnlyHeldFindsNoMachine(t *testing.T) {
	h := newHarness(t, nil)
	h.mailNode(laptop, senderSession)

	label := labelFor(studio)
	h.edit(func(d *Data) { d.Labels[label] = LabelRecord{MachineID: studio.Machine, UID: studio.UID} })

	resp := h.send(laptop, mailIDs[0], "a-b-c-d@"+label, "hello", senderSession)

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(body), "does not know the machine label") {
		t.Errorf("answer = %d %s", resp.StatusCode, body)
	}
}

type deletableTest struct {
	Name string

	// Prepare gives the laptop's label the state the case is about.
	Prepare func(t *testing.T, h *harness, label string)

	Status  int
	Cleared bool
}

func registerAndForget(t *testing.T, h *harness, label string) {
	t.Helper()

	h.register(laptop)

	if err := h.b.Forget(label); err != nil {
		t.Fatal(err)
	}
}

func holdWith(holds ...heldLabelTest) func(*testing.T, *harness, string) {
	return func(_ *testing.T, h *harness, label string) {
		h.edit(func(d *Data) {
			for _, hold := range holds {
				hold.Hold(d, label)
			}
		})
	}
}

var deletableTests = []deletableTest{
	{Name: "forgotten", Status: http.StatusOK, Prepare: registerAndForget},
	{Name: "forgotten and registered again", Status: http.StatusOK, Prepare: func(t *testing.T, h *harness, label string) {
		registerAndForget(t, h, label)
		h.register(laptop)
	}},
	{Name: "unapproved", Status: http.StatusBadRequest, Prepare: func(_ *testing.T, h *harness, _ string) {
		h.register(laptop)
	}},
	{Name: "approved", Status: http.StatusBadRequest, Prepare: func(t *testing.T, h *harness, label string) {
		h.register(laptop)
		h.approve(laptop, label)
	}},
	{Name: "approved again after a forget", Status: http.StatusBadRequest, Prepare: func(t *testing.T, h *harness, label string) {
		registerAndForget(t, h, label)
		h.register(laptop)
		h.approve(laptop, label)
	}},
	{Name: "deleted, then registered again", Status: http.StatusBadRequest, Prepare: func(t *testing.T, h *harness, label string) {
		registerAndForget(t, h, label)

		if _, err := h.b.Delete(label); err != nil {
			t.Fatal(err)
		}

		h.register(laptop)
	}},
	{Name: "minimal row", Status: http.StatusOK, Cleared: true, Prepare: holdWith(heldLabelTests[0])},
	{Name: "tombstone", Status: http.StatusOK, Cleared: true, Prepare: holdWith(heldLabelTests[1])},
	{Name: "minimal row and tombstone", Status: http.StatusOK, Cleared: true, Prepare: holdWith(heldLabelTests...)},
	{Name: "unknown", Status: http.StatusNotFound, Prepare: func(*testing.T, *harness, string) {}},
}

// TestWhatADeleteAccepts catches a delete of a label that still holds authority or is in use, one that
// leaves a squatter's machine holding a label, and a refusal that does not say how to go on.
func TestWhatADeleteAccepts(t *testing.T) {
	for _, test := range deletableTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			label := labelFor(laptop)

			test.Prepare(t, h, label)

			before := h.writes()
			rec := h.admin(http.MethodPost, AdminPathDelete, map[string]string{"label": label})

			if rec.Code != test.Status {
				t.Fatalf("status %d %s, want %d", rec.Code, rec.Body, test.Status)
			}

			if test.Status != http.StatusOK {
				if h.writes() != before {
					t.Errorf("a refused delete wrote %d times", h.writes()-before)
				}

				if test.Status == http.StatusBadRequest && !strings.Contains(rec.Body.String(), "nitipan broker forget "+label) {
					t.Errorf("refusal %s does not say to forget the label first", rec.Body)
				}

				return
			}

			var ans AdminDeleted
			if err := json.Unmarshal(rec.Body.Bytes(), &ans); err != nil {
				t.Fatal(err)
			}

			d := h.data()
			_, row := d.Labels[label]
			_, tomb := d.Tombstones[label]

			if ans.Cleared != test.Cleared || row == test.Cleared || tomb == test.Cleared {
				t.Errorf("cleared %v, row %v, tombstone %v, want cleared %v", ans.Cleared, row, tomb, test.Cleared)
			}
		})
	}
}

// TestAClearRemovesWhatAnOlderBrokerCouldAdd catches a clear that drops only the row and the tombstone.
// An older broker grants a delegation to such a label, and may leave a refused approval naming it.
func TestAClearRemovesWhatAnOlderBrokerCouldAdd(t *testing.T) {
	for _, hold := range heldLabelTests {
		t.Run(hold.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			label := labelFor(studio)

			h.edit(func(d *Data) {
				hold.Hold(d, label)
				d.Delegations["some-user"] = map[string]time.Time{label: h.wall.Now()}
				d.MachineAdmissions["1111-1111-1111-1111"] = AdvanceRecord{
					At: h.wall.Now(), Refused: map[string]string{label: "why"},
				}
			})

			ans, err := h.b.Delete(label)
			if err != nil {
				t.Fatal(err)
			}

			d := h.data()
			if !ans.Cleared || ans.Delegations != 1 || len(d.Delegations) != 0 {
				t.Errorf("answer %+v, delegations %v", ans, d.Delegations)
			}

			if refused := d.MachineAdmissions["1111-1111-1111-1111"].Refused; len(refused) != 0 {
				t.Errorf("refusals naming the label stay: %v", refused)
			}
		})
	}
}

// deletedWorld is a forgotten label with something of every kind that names it.
type deletedWorld struct {
	h *harness

	label, other string

	// node is the laptop under the key it registered after the forget, and stream its open stream.
	node   nodeID
	stream *bufio.Reader

	user UserRecord
}

// Message IDs of a deletedWorld: one for the label, one it sent, one it sent itself, and one it sent that
// bounced back to it.
var (
	toDeleted   = fakeID(1)
	fromDeleted = fakeID(2)
	toItself    = fakeID(3)
	bouncedBack = fakeID(4)
)

type worldSend struct {
	from                  nodeID
	id, to, sourceSession string
}

func newDeletedWorld(t *testing.T) *deletedWorld {
	t.Helper()

	w := &deletedWorld{h: newHarness(t, nil)}
	h := w.h

	w.label = h.mailNode(laptop, senderSession)
	w.other = h.mailNode(studio, recipientSession)

	for _, m := range []worldSend{
		{studio, toDeleted, h.mailName(w.label, senderSession), recipientSession},
		{laptop, fromDeleted, h.mailName(w.other, recipientSession), senderSession},
		{laptop, toItself, h.mailName(w.label, senderSession), senderSession},
		{laptop, bouncedBack, h.mailName(w.other, recipientSession), senderSession},
	} {
		if resp := h.send(m.from, m.id, m.to, "hello", m.sourceSession); resp.StatusCode != http.StatusOK {
			t.Fatalf("send %s: status %d", m.id, resp.StatusCode)
		}
	}

	h.call(studio, wire.PathMailAck, wire.MailAck{Version: wire.Current, ID: bouncedBack, Outcome: wire.MailRefused}, nil)

	user, err := h.b.AdmitUser(createIssuer, "coworker", "c@example.com", h.wall.Now())
	if err != nil {
		t.Fatal(err)
	}

	w.user = user

	if _, err := h.b.GrantDelegation(createIssuer, "coworker", w.label, h.wall.Now()); err != nil {
		t.Fatal(err)
	}

	h.claim(laptop, "lapses", wire.ReachUser, name("a"), "a")
	h.claim(laptop, "ended", wire.ReachUser, name("b"), "b")

	if rec := h.admin(http.MethodPost, AdminPathBreak, map[string]string{"lease_id": "ended"}); rec.Code/100 != 2 {
		t.Fatalf("break: %d %s", rec.Code, rec.Body)
	}

	h.pastGrace()
	h.b.Sweep()
	h.claim(laptop, "live", wire.ReachUser, name("c"), "c")

	if err := h.b.Forget(w.label); err != nil {
		t.Fatal(err)
	}

	w.node = nodeID{Machine: laptop.Machine, UID: laptop.UID, Key: "after-the-forget"}
	h.registerMail(w.node)

	if status, _ := h.pair(w.node, "code"); status != http.StatusOK {
		t.Fatal("pairing failed")
	}

	if _, err := h.b.Approve(w.label, "0000-0000-0000-0000"); err != nil {
		t.Fatal(err)
	}

	w.stream, _, _ = h.openStream(w.node)

	if _, err := h.b.Enqueue(w.node.key(), "probe", map[string]string{}); err != nil {
		t.Fatal(err)
	}

	// The stream is open once the probe arrives, after any lease event still queued.
	nextKind(t, w.stream, "probe")

	return w
}

func (w *deletedWorld) delete(t *testing.T) AdminDeleted {
	t.Helper()

	ans, err := w.h.b.Delete(w.label)
	if err != nil {
		t.Fatal(err)
	}

	return ans
}

// TestADeleteRemovesEverythingThatNamesTheLabel catches a delete that leaves a record for whoever takes
// the label next, one split over several writes, and one whose answer does not say what went.
func TestADeleteRemovesEverythingThatNamesTheLabel(t *testing.T) {
	w := newDeletedWorld(t)
	h := w.h

	d := h.data()
	if len(d.Sessions[w.label]) == 0 || len(d.Delegations[w.user.ID]) == 0 || len(d.Leases) != 3 || len(h.b.Facts()) != 1 {
		t.Fatalf("setup: sessions %v, delegations %v, %d leases, %d facts", d.Sessions, d.Delegations, len(d.Leases), len(h.b.Facts()))
	}

	before := h.writes()
	ans := w.delete(t)

	if got := h.writes() - before; got != 1 {
		t.Errorf("the delete took %d writes, want 1", got)
	}

	want := AdminDeleted{
		Leases: []string{"lapses", "live"}, Bounced: 2, DroppedBounces: 1, Delegations: 1, Awaited: []string{"0000-0000-0000-0000"},
	}
	if !slices.Equal(ans.Leases, want.Leases) || ans.Bounced != want.Bounced || ans.DroppedBounces != want.DroppedBounces ||
		ans.Delegations != want.Delegations || !slices.Equal(ans.Awaited, want.Awaited) || ans.Cleared {
		t.Errorf("answer = %+v, want %+v", ans, want)
	}

	d = h.data()

	if row := d.Labels[w.label]; row != (LabelRecord{MachineID: laptop.Machine, UID: laptop.UID, Derivation: LabelDerivation}) {
		t.Errorf("row = %+v, want only the machine and the derivation", row)
	}

	wantTomb := TombstoneRecord{MachineID: laptop.Machine, UID: laptop.UID, Derivation: LabelDerivation, DeletedAt: h.wall.Now()}
	if got := d.Tombstones[w.label]; got != wantTomb {
		t.Errorf("tombstone = %+v, want %+v", got, wantTomb)
	}

	_, node := d.Nodes[laptop.key().String()]
	_, pin := d.Pins[w.label]
	_, code := d.PairingCodes[w.label]
	_, bound := d.Bindings[w.label]
	_, sessions := d.Sessions[w.label]

	if node || pin || code || bound || sessions || len(d.Delegations) != 0 {
		t.Errorf("left behind: node %v, pin %v, code %v, binding %v, sessions %v, delegations %v",
			node, pin, code, bound, sessions, d.Delegations)
	}

	if len(h.b.Leases()) != 0 || len(h.b.Facts()) != 0 || len(d.Leases) != 0 {
		t.Errorf("leases %v, facts %v, stored %d", h.b.Leases(), h.b.Facts(), len(d.Leases))
	}

	if got := d.Mail[toDeleted]; !got.Bounced || got.BounceReason != wire.ReasonDeleted {
		t.Errorf("mail for the label = %+v, want it bounced as deleted", got)
	}

	bounces := 0

	for _, m := range d.Mail {
		if m.Kind != wire.EventBounce {
			continue
		}

		bounces++

		if m.ToLabel != w.other || m.Orig != toDeleted {
			t.Errorf("bounce %+v, want only the one to the sender of the mail for the label", m)
		}
	}

	if bounces != 1 {
		t.Errorf("%d bounces wait, want 1", bounces)
	}

	sent := d.Mail[fromDeleted]
	if sent.FromLabel != "" || sent.FromSession != "" || sent.FromAddress == "" || sent.Bounced || sent.Stage != wire.StageQueued {
		t.Errorf("mail the label sent = %+v, want it detached and still queued", sent)
	}

	// Any record not listed above that names the label would be left for whoever takes it next. The minimal
	// row, the tombstone, and messages keep it by design.
	kept := *d
	kept.Labels = maps.Clone(d.Labels)
	delete(kept.Labels, w.label)
	kept.Tombstones, kept.Mail = nil, nil

	raw, err := json.Marshal(kept)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(raw), w.label) {
		t.Errorf("the store still names the label: %s", raw)
	}

	h.b.mu.Lock()
	_, state := h.b.nodes[laptop.key()]
	_, contact := h.b.contacts.at[w.label]
	dirty := h.b.contacts.dirty[w.label]
	_, live := h.b.dl["live"]
	h.b.mu.Unlock()

	if state || contact || dirty || live {
		t.Errorf("memory: state %v, contact %v, dirty %v, deadline %v", state, contact, dirty, live)
	}

	closed := make(chan error, 1)

	go func() {
		_, err := io.ReadAll(w.stream)
		closed <- err
	}()

	select {
	case err := <-closed:
		if err != nil {
			t.Errorf("reading the closed stream: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the stream stayed open after the delete")
	}

	if status := h.call(w.node, wire.PathHeartbeat, wire.Heartbeat{Version: wire.Current}, nil); status != http.StatusUnauthorized {
		t.Errorf("heartbeat after the delete: status %d", status)
	}
}

// TestMailADeletedLabelSentStillArrivesAndNeverBouncesBack catches a delete that drops mail already on
// its way, and a later failure that queues a bounce for the label.
func TestMailADeletedLabelSentStillArrivesAndNeverBouncesBack(t *testing.T) {
	w := newDeletedWorld(t)
	h := w.h

	w.delete(t)

	r, _, _ := h.openStream(studio)

	got := mailEvent(t, nextKind(t, r, wire.EventMail))
	for got.ID != fromDeleted {
		got = mailEvent(t, nextKind(t, r, wire.EventMail))
	}

	if got.Body != "hello" || !strings.HasSuffix(got.Sender, "@"+w.label) {
		t.Errorf("delivered %+v, want the body under the sender's address", got)
	}

	h.call(studio, wire.PathMailAck, wire.MailAck{Version: wire.Current, ID: fromDeleted, Outcome: wire.MailRefused}, nil)

	d := h.data()
	if !d.Mail[fromDeleted].Bounced {
		t.Fatalf("setup: the refused message is %+v", d.Mail[fromDeleted])
	}

	for _, m := range d.Mail {
		if m.ToLabel == w.label && m.Kind == wire.EventBounce {
			t.Errorf("a bounce was queued for the deleted label: %+v", m)
		}
	}
}

// TestADetachedMessageKeepsOnlyItsSendersAddress is the contract of the detach alone. A rebind to another
// user needs the same detach, so the contract stands apart from the delete.
func TestADetachedMessageKeepsOnlyItsSendersAddress(t *testing.T) {
	sent := MailRecord{ID: "a", FromLabel: "gone", FromSession: "s", FromAddress: "x@gone", ToLabel: "gone"}
	other := MailRecord{ID: "b", FromLabel: "kept", FromSession: "s", FromAddress: "y@kept", ToLabel: "gone"}
	d := &Data{Mail: map[string]MailRecord{"a": sent, "b": other}}

	detachSentMailInto(d, "gone")

	sent.FromLabel, sent.FromSession = "", ""

	if d.Mail["a"] != sent || d.Mail["b"] != other {
		t.Errorf("mail = %+v", d.Mail)
	}
}

// TestADeleteThatCannotWriteLeavesTheLabelWhole proves a delete is one store write. It cannot catch a
// delete split over several writes whose first one fails, which the write count of a good delete does.
func TestADeleteThatCannotWriteLeavesTheLabelWhole(t *testing.T) {
	w := newDeletedWorld(t)
	h := w.h

	before, err := json.Marshal(h.data())
	if err != nil {
		t.Fatal(err)
	}

	if err := os.RemoveAll(filepath.Dir(h.path)); err != nil {
		t.Fatal(err)
	}

	if rec := h.admin(http.MethodPost, AdminPathDelete, map[string]string{"label": w.label}); rec.Code/100 == 2 {
		t.Fatalf("delete with a failing store write: %d %s", rec.Code, rec.Body)
	}

	after, err := json.Marshal(h.data())
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(before, after) {
		t.Errorf("a failed delete changed the store:\nbefore %s\nafter  %s", before, after)
	}

	if got := h.b.Leases(); len(got) != 2 {
		t.Errorf("leases after a failed delete: %+v", got)
	}

	h.b.mu.Lock()
	defer h.b.mu.Unlock()

	if h.b.nodes[laptop.key()] == nil {
		t.Error("a failed delete dropped the node's state")
	}
}

// TestADeletedLabelsMachineComesBackWithNothing catches a delegation or a waiting approval that the
// machine inherits, and a lease it loses without being told.
func TestADeletedLabelsMachineComesBackWithNothing(t *testing.T) {
	h := newHarness(t, nil)
	label := h.mailNode(laptop, senderSession)

	// The owner approved a second key in advance. The pinned label refused it, which tied the approval to
	// this machine, and the forget then cleared the refusal.
	second := nodeID{Machine: laptop.Machine, UID: laptop.UID, Key: "second"}

	if _, err := h.b.ApproveFingerprint(fingerprintOf(second)); err != nil {
		t.Fatal(err)
	}

	if _, e := h.tryRegister(second); e == nil {
		t.Fatal("setup: a pinned label took a second key")
	}

	for _, fp := range []string{"1111-1111-1111-1111", "2222-2222-2222-2222"} {
		if _, err := h.b.AdmitMachine(fp); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := h.b.ApproveFingerprint("3333-3333-3333-3333"); err != nil {
		t.Fatal(err)
	}

	if err := h.b.Forget(label); err != nil {
		t.Fatal(err)
	}

	h.register(laptop)
	h.claim(laptop, "lost", wire.ReachUser, name("svc"), "a")

	ans, err := h.b.Delete(label)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(ans.Awaited, []string{fingerprintOf(second)}) {
		t.Errorf("awaited = %v, want the approval tied to the machine", ans.Awaited)
	}

	if got := len(h.data().AdvanceApprovals) + len(h.data().MachineAdmissions); got != 3 {
		t.Errorf("%d entries wait, want the two admissions and the approval no machine presented", got)
	}

	if _, err := h.b.AdmitUser(createIssuer, "coworker", "c@example.com", h.wall.Now()); err != nil {
		t.Fatal(err)
	}

	if _, err := h.b.GrantDelegation(createIssuer, "coworker", label, h.wall.Now()); !errors.Is(err, ErrUnknownLabel) {
		t.Errorf("a delegation before the machine came back: %v", err)
	}

	h.register(second)

	d := h.data()
	if pin := d.Pins[label]; pin.PinnedHash != "" || pin.Forgotten || pin.Awaiting != "" {
		t.Errorf("pin = %+v, want a new unapproved label", pin)
	}

	if _, bound := d.Bindings[label]; bound || len(d.Delegations) != 0 || !unapprovedLabel(d, label) {
		t.Errorf("bound %v, delegations %v", bound, d.Delegations)
	}

	// The node writes its holder a notice for this answer, and drops the lease.
	var renewed wire.Renewed

	h.call(second, wire.PathRenew, wire.Renew{
		Version: wire.Current, Items: []wire.RenewItem{{ID: "lost", Liveness: wire.LiveAlive}},
	}, &renewed)

	if len(renewed.Results) != 1 || renewed.Results[0].Code != wire.CodeNotFound {
		t.Errorf("renewal = %+v, want not found", renewed.Results)
	}
}

// TestAfterADeleteOnlyItsMachineTakesTheLabel catches a delete that frees the label for another machine,
// and a tombstone that goes with a later expiry.
//
// The rollback it covers is one to a broker that drops tombstones while the delete's minimal row is all that
// is left of the label. It does not cover a rollback after the deleted machine registered again.
func TestAfterADeleteOnlyItsMachineTakesTheLabel(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.Limits.UnapprovedExpiry = 24 * time.Hour
		c.Derive = func(string, int) string { return "shared-label" }
	})

	h.register(laptop)

	if err := h.b.Forget("shared-label"); err != nil {
		t.Fatal(err)
	}

	if _, err := h.b.Delete("shared-label"); err != nil {
		t.Fatal(err)
	}

	refused := func(when string) {
		t.Helper()

		for _, other := range []nodeID{studio, {Machine: laptop.Machine, UID: laptop.UID + 1, Key: "uid"}} {
			_, e := h.tryRegister(other)
			if e == nil || e.Code != wire.CodeLabelConflict {
				t.Errorf("%s: another machine took the label: %+v", when, e)
			}
		}
	}

	refused("after the delete")

	_, e := h.tryRegister(studio)
	if e == nil || !strings.Contains(e.Message, "nitipan broker delete shared-label") {
		t.Errorf("refusal %+v does not say how to free the label", e)
	}

	// A deleted label is not counted or saved, so it costs no writes.
	before := h.writes()

	h.pass(2 * time.Hour)
	h.b.Sweep()

	if h.writes() != before {
		t.Errorf("a sweep after a delete wrote %d times", h.writes()-before)
	}

	h.restart(h.writeStore(func(full map[string]any) { delete(full, "tombstones") }))

	if len(h.data().Tombstones) != 0 {
		t.Fatal("setup: the rollback kept the tombstone")
	}

	refused("after a rollback")

	h.restart(h.writeStore(func(full map[string]any) {
		full["tombstones"] = map[string]any{"shared-label": map[string]any{"machine_id": laptop.Machine, "uid": laptop.UID}}
	}))

	h.register(laptop)

	_, e = h.tryRegister(studio)
	if e == nil || strings.Contains(e.Message, "broker delete") {
		t.Errorf("refusal for a label in use = %+v", e)
	}

	h.pass(48 * time.Hour)
	h.b.Sweep()

	if _, row := h.data().Labels["shared-label"]; row {
		t.Fatal("setup: the label did not expire")
	}

	refused("after the label expired")
}
