package broker

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/space-armada/nitipan/internal/record"
	"github.com/space-armada/nitipan/internal/wire"
)

// advanced runs a command that names a key and no label through the admin socket's handler.
func (h *harness) advanced(path string, n nodeID) AdminAdvanced {
	h.t.Helper()

	rec := h.admin(http.MethodPost, path, map[string]string{"fingerprint": fingerprintOf(n)})
	if rec.Code != http.StatusOK {
		h.t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
	}

	var ans AdminAdvanced
	if err := json.Unmarshal(rec.Body.Bytes(), &ans); err != nil {
		h.t.Fatal(err)
	}

	return ans
}

func (h *harness) waiting() []AdminWaiting {
	h.t.Helper()

	var ans AdminPending
	if err := json.Unmarshal(h.admin(http.MethodGet, AdminPathPending, nil).Body.Bytes(), &ans); err != nil {
		h.t.Fatal(err)
	}

	return ans.Waiting
}

func (h *harness) pinned(n nodeID) bool {
	return h.data().Pins[labelFor(n)].PinnedHash == keyHash(n.Key)
}

// elsewhere returns n's key as another machine presents it.
func elsewhere(n nodeID) nodeID {
	n.Machine = "m-other"

	return n
}

type heldKeyTest struct {
	Name string
	Hold func(h *harness)
}

var heldKeyTests = []heldKeyTest{
	{Name: "a pending key", Hold: func(h *harness) { h.register(laptop) }},
	{Name: "a connected node", Hold: func(h *harness) {
		h.register(laptop)
		h.openStream(laptop)
	}},
}

// TestApprovingAKeyOneLabelHoldsPinsAtOnce catches a label-less approval that waits for a registration
// a connected node will not send for a long time.
func TestApprovingAKeyOneLabelHoldsPinsAtOnce(t *testing.T) {
	for _, test := range heldKeyTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			test.Hold(h)

			ans := h.advanced(AdminPathApproveFingerprint, laptop)

			if !ans.Pinned || ans.Label != labelFor(laptop) || ans.Owner == "" || !h.pinned(laptop) {
				t.Fatalf("answer %+v, pinned %v", ans, h.pinned(laptop))
			}

			if _, bound := h.data().Bindings[labelFor(laptop)]; !bound {
				t.Error("the label was not bound to the owner")
			}

			if len(h.waiting()) != 0 {
				t.Errorf("an approval used up stayed: %+v", h.waiting())
			}
		})
	}
}

func TestApprovingAKeySeveralLabelsHoldRefusesAndListsThem(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)
	h.register(elsewhere(laptop))

	before := h.writes()
	rec := h.admin(http.MethodPost, AdminPathApproveFingerprint, map[string]string{"fingerprint": fingerprintOf(laptop)})

	if rec.Code != http.StatusBadRequest || h.writes() != before {
		t.Fatalf("status %d after %d writes: %s", rec.Code, h.writes()-before, rec.Body)
	}

	for _, label := range []string{labelFor(laptop), labelFor(elsewhere(laptop))} {
		if !strings.Contains(rec.Body.String(), label) {
			t.Errorf("the refusal does not list %s: %s", label, rec.Body)
		}
	}
}

func TestAnApprovalInAdvancePinsTheFirstMachineThatPresentsTheKey(t *testing.T) {
	h := newHarness(t, nil)

	if ans := h.advanced(AdminPathApproveFingerprint, laptop); ans.Pinned || ans.Label != "" {
		t.Fatalf("answer = %+v, want a waiting approval", ans)
	}

	if got := h.waiting(); len(got) != 1 || got[0].Kind != KindApproval || got[0].Machine != nil {
		t.Fatalf("waiting = %+v", got)
	}

	h.register(laptop)

	if !h.pinned(laptop) || len(h.waiting()) != 0 {
		t.Fatalf("pinned %v, waiting %+v", h.pinned(laptop), h.waiting())
	}

	h.register(elsewhere(laptop))

	if h.pinned(elsewhere(laptop)) {
		t.Error("a used approval pinned a second machine")
	}
}

type otherKeyTest struct {
	Name string
	Path string

	// Stream holds a stream open under the label's own key, so the other key is refused outright.
	Stream bool
}

var otherKeyTests = []otherKeyTest{
	{Name: "approval", Path: AdminPathApproveFingerprint},
	{Name: "admission", Path: AdminPathAdmitMachine},
	{Name: "approval against a live stream", Path: AdminPathApproveFingerprint, Stream: true},
}

// TestALabellessEntryNeverAppliesToALabelUnderAnotherKey catches an entry that lets the holder of its
// key take over another machine's label, by picking its machine ID. The key replaces the unapproved
// key on the first registration, so a second one must not read that as the node already holding it.
func TestALabellessEntryNeverAppliesToALabelUnderAnotherKey(t *testing.T) {
	for _, test := range otherKeyTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.register(laptop)

			if test.Stream {
				h.openStream(laptop)
			}

			intruder := studio
			intruder.Machine = laptop.Machine

			h.advanced(test.Path, intruder)

			for range 2 {
				_, e := h.tryRegister(intruder)
				if refused := e != nil; refused != test.Stream {
					t.Fatalf("registration refused = %v: %+v", refused, e)
				}
			}

			if h.data().Pins[labelFor(laptop)].PinnedHash != "" {
				t.Fatal("the entry pinned a label whose node held another key")
			}

			got := h.waiting()
			if len(got) != 1 || !strings.Contains(got[0].Refused[labelFor(laptop)], "registered under another key") {
				t.Errorf("waiting = %+v, want the refusal shown", got)
			}
		})
	}
}

// TestForgettingALabelLetsAnEntryItRefusedApply catches a refusal that outlives its reason. The owner
// approves a reinstalled machine's new key before forgetting the label, which refuses the entry. The
// forget is what the entry waited for.
func TestForgettingALabelLetsAnEntryItRefusedApply(t *testing.T) {
	for _, test := range coverTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.register(laptop)

			if _, err := h.b.Approve(labelFor(laptop), fingerprintOf(laptop)); err != nil {
				t.Fatal(err)
			}

			reinstalled := laptop
			reinstalled.Key = "key-after-the-reinstall"

			h.advanced(test.Path, reinstalled)

			if _, e := h.tryRegister(reinstalled); e == nil {
				t.Fatal("setup: the pinned label took another key")
			}

			if got := h.waiting(); len(got) != 1 || got[0].Refused[labelFor(laptop)] == "" {
				t.Fatalf("setup: waiting = %+v, want a refusal", got)
			}

			if err := h.b.Forget(labelFor(laptop)); err != nil {
				t.Fatal(err)
			}

			for _, w := range h.waiting() {
				if len(w.Refused) != 0 {
					t.Errorf("the forget left the refusal: %+v", w.Refused)
				}
			}

			h.register(reinstalled)

			if test.Path == AdminPathApproveFingerprint && !h.pinned(reinstalled) {
				t.Error("the approval did not apply to the forgotten label")
			}
		})
	}
}

// TestALabellessApprovalPassesTheRefusalsOfAnApprovalByLabel catches a label-less approval that takes a
// forgotten coworker's label apart from the rules an approval by label follows.
func TestALabellessApprovalPassesTheRefusalsOfAnApprovalByLabel(t *testing.T) {
	h := newCrossUserHarness(t)
	coworker, err := h.b.AdmitUser(createIssuer, "coworker", "c@example.com", h.wall.Now())
	if err != nil {
		t.Fatal(err)
	}

	h.register(laptop)
	h.bindNode(t, laptop, coworker.ID)

	ans := h.advanced(AdminPathApproveFingerprint, laptop)

	if ans.Pinned || !strings.Contains(ans.Refused, "bound to the user "+coworker.UserLabel) {
		t.Fatalf("answer = %+v, want the bound user's refusal", ans)
	}

	if got := h.data().Bindings[labelFor(laptop)].UserID; got != coworker.ID {
		t.Errorf("the label moved to user %s", got)
	}
}

type coverTest struct {
	Name string
	Path string
}

var coverTests = []coverTest{
	{Name: "approved in advance", Path: AdminPathApproveFingerprint},
	{Name: "admitted", Path: AdminPathAdmitMachine},
}

// TestAnEntryLetsItsMachinePastAFullCap catches a flood that holds streams open and shuts out a machine
// the owner named, and an entry that lets a second machine in with the same key.
func TestAnEntryLetsItsMachinePastAFullCap(t *testing.T) {
	for _, test := range coverTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newCappedHarness(t, 1)
			h.register(studio)
			h.openStream(studio)
			h.pastGrace()

			h.advanced(test.Path, laptop)
			h.register(laptop)

			if !h.hasLabel(laptop) || !h.hasLabel(studio) {
				t.Fatalf("labels = %v", labelsOf(h.data()))
			}

			// The admitted label is unapproved, so it needs a stream to keep its place against the next one.
			h.openStream(laptop)

			if _, e := h.tryRegister(elsewhere(laptop)); e == nil || e.Code != wire.CodeUnavailable {
				t.Errorf("the same key under another machine ID = %+v, want held to the cap", e)
			}
		})
	}
}

// TestAnAdmittedMachineStaysAdmittedUntilItIsPaired catches an admission kept in the label's row, which
// eviction would lose, and one that outlives the pairing it was for.
func TestAnAdmittedMachineStaysAdmittedUntilItIsPaired(t *testing.T) {
	h := newCappedHarness(t, 1)
	coworker, err := h.b.AdmitUser(createIssuer, "coworker", "c@example.com", h.wall.Now())
	if err != nil {
		t.Fatal(err)
	}

	h.pastGrace()
	h.advanced(AdminPathAdmitMachine, laptop)
	h.register(laptop)
	h.pass(time.Second)
	h.register(studio)

	if h.hasLabel(laptop) {
		t.Fatal("setup: the admitted label was not evicted")
	}

	h.openStream(studio)

	// The node registers again past the full cap, with no second admission.
	h.register(laptop)

	// A lost stream and another registration change nothing.
	_, _, cancel := h.openStream(laptop)
	cancel()
	h.register(laptop)

	if got := h.waiting(); len(got) != 1 || got[0].Machine == nil || got[0].Machine.MachineID != laptop.Machine {
		t.Fatalf("waiting = %+v", got)
	}

	h.bindNode(t, laptop, coworker.ID)

	if !h.pinned(laptop) || len(h.waiting()) != 0 {
		t.Errorf("pinned %v, waiting %+v", h.pinned(laptop), h.waiting())
	}
}

func TestWithdrawRemovesBothKindsAndReportsThem(t *testing.T) {
	h := newHarness(t, nil)
	h.advanced(AdminPathApproveFingerprint, laptop)
	h.advanced(AdminPathAdmitMachine, laptop)
	h.advanced(AdminPathAdmitMachine, studio)

	rec := h.admin(http.MethodPost, AdminPathWithdraw, map[string]string{"fingerprint": fingerprintOf(laptop)})

	var ans AdminWithdrawn
	if err := json.Unmarshal(rec.Body.Bytes(), &ans); err != nil {
		t.Fatal(err)
	}

	if len(ans.Removed) != 2 || ans.Removed[0].Kind != KindAdmission || ans.Removed[1].Kind != KindApproval {
		t.Fatalf("removed = %+v", ans.Removed)
	}

	if got := h.waiting(); len(got) != 1 || got[0].Fingerprint != fingerprintOf(studio) {
		t.Errorf("waiting = %+v", got)
	}

	h.register(laptop)

	if h.pinned(laptop) {
		t.Error("a withdrawn approval pinned")
	}

	again := h.admin(http.MethodPost, AdminPathWithdraw, map[string]string{"fingerprint": fingerprintOf(laptop)})

	var e wire.Error
	if err := json.Unmarshal(again.Body.Bytes(), &e); err != nil || again.Code != http.StatusNotFound || e.Code == "" {
		t.Errorf("withdrawing nothing = %d %s", again.Code, again.Body)
	}
}

// preAdvanceData is the store as a build from before advance approval reads it. It names only the
// fields that build had.
type preAdvanceData struct {
	Version record.Version         `json:"version"`
	Nodes   map[string]NodeRecord  `json:"nodes"`
	Labels  map[string]LabelRecord `json:"labels"`
	Pins    map[string]PinRecord   `json:"pins,omitempty"`
}

// TestAnOlderBrokerTreatsAMachineApprovedInAdvanceAsUnapproved catches a version bump that would stop
// an older broker from starting, and an entry kept somewhere an older broker honors. It cannot run an
// older binary. It reads the store as one would, and rewrites it without the fields one drops.
func TestAnOlderBrokerTreatsAMachineApprovedInAdvanceAsUnapproved(t *testing.T) {
	h := newHarness(t, nil)
	h.advanced(AdminPathApproveFingerprint, laptop)
	h.advanced(AdminPathAdmitMachine, studio)

	if got := h.data().Version; got != (record.Version{Major: 2, Minor: 0}) {
		t.Fatalf("store version %s, which an older broker refuses", got)
	}

	var older preAdvanceData

	raw := h.writeStore(func(map[string]any) {})
	if err := json.Unmarshal(raw, &older); err != nil {
		t.Fatal(err)
	}

	if len(older.Pins) != 0 || len(older.Labels) != 0 {
		t.Errorf("an older broker reads pins %v and labels %v for machines it never saw", older.Pins, older.Labels)
	}

	rewritten := h.writeStore(func(full map[string]any) {
		delete(full, "advance_approvals")
		delete(full, "machine_admissions")
		delete(full, "contact_stamped")
		delete(full, "tombstones")
	})

	h.restart(rewritten)
	h.register(laptop)

	if h.pinned(laptop) {
		t.Error("a machine approved in advance was still approved after the rewrite")
	}
}
