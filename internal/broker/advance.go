package broker

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/space-armada/nitipan/internal/wire"
)

var (
	// ErrSeveralLabels means more than one label holds a key, so an approval must name one.
	ErrSeveralLabels = errors.New("several labels hold this key. Approve one with nitipan broker approve <label> <fingerprint>")

	// ErrNothingWaiting means no label-less approval or admission names the fingerprint.
	ErrNothingWaiting = errors.New("no approval or admission is waiting for this fingerprint")
)

// Kinds of a label-less entry, as pending lists them.
const (
	KindApproval  = "approval"
	KindAdmission = "admission"
)

// advanceMatch is what the label-less entries say about one registration.
type advanceMatch struct {
	// approves is true when an approval applies, so the registration pins the key.
	approves bool

	// covered is true when an entry applies, which lets the registration in past the cap.
	covered bool

	// approval and admission are the entries under fingerprint that the registration changes, by tying
	// them to its machine or recording a refusal. Each is nil when it stays as it is.
	fingerprint         string
	approval, admission *AdvanceRecord
}

func (m advanceMatch) changes() bool { return m.approval != nil || m.admission != nil }

// recordInto writes the changed entries. It runs inside a commit.
func (m advanceMatch) recordInto(d *Data) {
	if m.approval != nil {
		d.AdvanceApprovals[m.fingerprint] = *m.approval
	}

	if m.admission != nil {
		d.MachineAdmissions[m.fingerprint] = *m.admission
	}
}

// matchAdvanceLocked judges a registration of the key with hash under label by the entries that name no
// label.
func (b *Broker) matchAdvanceLocked(label string, nk NodeKey, hash string) advanceMatch {
	d := b.store.Data()
	m := advanceMatch{fingerprint: wire.Fingerprint(hash)}
	ref := MachineRef(nk)

	var approved, admitted bool

	approved, m.approval = b.matchEntryLocked(d.AdvanceApprovals, m.fingerprint, label, hash, ref)
	admitted, m.admission = b.matchEntryLocked(d.MachineAdmissions, m.fingerprint, label, hash, ref)

	m.approves = approved
	m.covered = approved || admitted

	return m
}

// matchEntryLocked reports whether the entry for fingerprint applies to the registration, and returns the
// entry when the registration changes it. An entry covers only the first machine that presents its key.
func (b *Broker) matchEntryLocked(entries map[string]AdvanceRecord, fingerprint, label, hash string,
	ref MachineRef) (bool, *AdvanceRecord) {
	e, ok := entries[fingerprint]
	if !ok || (e.Machine != nil && *e.Machine != ref) {
		return false, nil
	}

	changed := e.Machine == nil
	e.Machine = &ref

	applies := false

	switch why := b.advanceRefusalLocked(label, hash); {
	case e.Refused[label] != "":
	case why != "":
		e.Refused = maps.Clone(e.Refused)
		if e.Refused == nil {
			e.Refused = map[string]string{}
		}

		e.Refused[label] = why
		changed = true
	default:
		applies = true
	}

	if !changed {
		return applies, nil
	}

	return applies, &e
}

// advanceRefusalLocked says why an entry that names no label must not apply to label for the key with
// hash, or returns empty when it may. It applies only to a label that is new, forgotten, or whose node
// already holds the key, and it passes the refusals of an approval that names the label.
func (b *Broker) advanceRefusalLocked(label, hash string) string {
	d := b.store.Data()

	if row, ok := d.Labels[label]; ok {
		if rec, ok := d.Nodes[NodeKey{MachineID: row.MachineID, UID: row.UID}.String()]; ok && !sameKey(rec, hash) {
			return fmt.Sprintf("the node of label %s is registered under another key", label)
		}
	}

	if pin := d.Pins[label].PinnedHash; pin != "" && pin != hash {
		return fmt.Sprintf("label %s is already approved with another key", label)
	}

	if user, bound := b.labelBoundUserLocked(label); bound && user.ID != d.OwnerID {
		return fmt.Sprintf("label %s is bound to the user %s", label, user.UserLabel)
	}

	return ""
}

// noteAdvanceLocked writes what a refused registration changed in the entries, when it changed anything.
func (b *Broker) noteAdvanceLocked(m advanceMatch) {
	if !m.changes() {
		return
	}

	_ = b.commit(func(d *Data) error {
		m.recordInto(d)

		return nil
	})
}

// consumeAdvanceInto drops the entries for a key once a label that presents it is paired or approved.
func consumeAdvanceInto(d *Data, hash string) {
	fp := wire.Fingerprint(hash)

	delete(d.AdvanceApprovals, fp)
	delete(d.MachineAdmissions, fp)
}

// keyHolder is one label that holds a key, as its node's key or as a key waiting under it.
type keyHolder struct {
	label string
	hash  string
	ref   MachineRef
}

// holdersLocked returns the labels that hold a key with the fingerprint, sorted by label.
func (b *Broker) holdersLocked(fingerprint string) []keyHolder {
	d := b.store.Data()

	var out []keyHolder

	for _, label := range slices.Sorted(maps.Keys(d.Labels)) {
		row := d.Labels[label]
		ref := MachineRef{MachineID: row.MachineID, UID: row.UID}
		hashes := slices.Collect(maps.Keys(d.Pins[label].Pending))

		if rec, ok := d.Nodes[NodeKey(ref).String()]; ok {
			hashes = append(hashes, rec.KeyHash)
		}

		if i := slices.IndexFunc(hashes, func(h string) bool { return fingerprintMatches(h, fingerprint) }); i >= 0 {
			out = append(out, keyHolder{label: label, hash: hashes[i], ref: ref})
		}
	}

	return out
}

func parseFingerprint(text string) (string, error) {
	fp := strings.ToLower(strings.TrimSpace(text))
	if !fingerprintPattern.MatchString(fp) {
		return "", fmt.Errorf("%q: %w", fp, ErrBadFingerprint)
	}

	return fp, nil
}

// AdminAdvanced answers an approval or an admission that names no label.
type AdminAdvanced struct {
	// Label is the label that already holds the key, and empty when none does.
	Label string `json:"label,omitempty"`

	// Pinned is true when an approval pinned the key at once, and Owner is the user label of the broker
	// owner it bound the label to.
	Pinned bool   `json:"pinned,omitempty"`
	Owner  string `json:"owner,omitempty"`

	// Refused says why the entry does not apply to Label. It stays waiting.
	Refused string `json:"refused,omitempty"`
}

// ApproveFingerprint approves a key without naming a label. A key that one label already holds is pinned
// at once. Otherwise the approval waits for the first machine that presents the key.
//
// It is reachable only through the admin socket and by a caller in this process, as Approve is.
func (b *Broker) ApproveFingerprint(fingerprint string) (AdminAdvanced, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	fp, err := parseFingerprint(fingerprint)
	if err != nil {
		return AdminAdvanced{}, err
	}

	holders := b.holdersLocked(fp)
	if len(holders) > 1 {
		labels := make([]string, len(holders))
		for i, h := range holders {
			labels[i] = h.label
		}

		return AdminAdvanced{}, fmt.Errorf("%s is held by %s: %w", fp, strings.Join(labels, ", "), ErrSeveralLabels)
	}

	entry := AdvanceRecord{At: b.cfg.Now()}

	var ans AdminAdvanced

	if len(holders) == 1 {
		h := holders[0]
		ans.Label = h.label

		if ans.Refused = b.advanceRefusalLocked(h.label, h.hash); ans.Refused == "" {
			approved, err := b.approveHashLocked(h.label, h.hash)
			ans.Pinned, ans.Owner = approved.Pinned, approved.Owner

			return ans, err
		}

		entry.Machine, entry.Refused = &h.ref, map[string]string{h.label: ans.Refused}
	}

	return ans, b.commit(func(d *Data) error {
		d.AdvanceApprovals[fp] = entry

		return nil
	})
}

// AdmitMachine lets the first machine that presents the key in past the cap, without approving it. The
// label stays unapproved and unbound, so a coworker can still pair it to themselves.
func (b *Broker) AdmitMachine(fingerprint string) (AdminAdvanced, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	fp, err := parseFingerprint(fingerprint)
	if err != nil {
		return AdminAdvanced{}, err
	}

	entry := AdvanceRecord{At: b.cfg.Now()}

	var ans AdminAdvanced

	// A machine that already presented the key is the first to. Several that did leave the entry to the
	// next one that registers.
	if holders := b.holdersLocked(fp); len(holders) == 1 {
		h := holders[0]
		ans.Label, entry.Machine = h.label, &h.ref

		if ans.Refused = b.advanceRefusalLocked(h.label, h.hash); ans.Refused != "" {
			entry.Refused = map[string]string{h.label: ans.Refused}
		}
	}

	return ans, b.commit(func(d *Data) error {
		d.MachineAdmissions[fp] = entry

		return nil
	})
}

// AdminWithdrawn answers the withdraw command.
type AdminWithdrawn struct {
	Removed []AdminWaiting `json:"removed"`
}

// Withdraw removes the approval and the admission waiting for the fingerprint, and returns them.
func (b *Broker) Withdraw(fingerprint string) (AdminWithdrawn, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	fp, err := parseFingerprint(fingerprint)
	if err != nil {
		return AdminWithdrawn{}, err
	}

	out := AdminWithdrawn{Removed: slices.DeleteFunc(b.waitingLocked(), func(w AdminWaiting) bool { return w.Fingerprint != fp })}
	if len(out.Removed) == 0 {
		return AdminWithdrawn{}, fmt.Errorf("%s: %w", fp, ErrNothingWaiting)
	}

	err = b.commit(func(d *Data) error {
		delete(d.AdvanceApprovals, fp)
		delete(d.MachineAdmissions, fp)

		return nil
	})
	if err != nil {
		return AdminWithdrawn{}, err
	}

	return out, nil
}

// AdminWaiting is one approval or admission that names no label.
type AdminWaiting struct {
	Fingerprint string    `json:"fingerprint"`
	Kind        string    `json:"kind"`
	At          time.Time `json:"at"`

	// Machine is the one machine the entry covers, once a machine presented the key.
	Machine *MachineRef `json:"machine,omitempty"`

	Refused map[string]string `json:"refused,omitempty"`
}

// Waiting lists the approvals and admissions that name no label, sorted by fingerprint and then kind.
func (b *Broker) Waiting() []AdminWaiting {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.waitingLocked()
}

func (b *Broker) waitingLocked() []AdminWaiting {
	d := b.store.Data()

	var out []AdminWaiting

	add := func(kind string, entries map[string]AdvanceRecord) {
		for fp, e := range entries {
			out = append(out, AdminWaiting{
				Fingerprint: fp, Kind: kind, At: e.At, Machine: e.Machine, Refused: maps.Clone(e.Refused),
			})
		}
	}

	add(KindApproval, d.AdvanceApprovals)
	add(KindAdmission, d.MachineAdmissions)

	slices.SortFunc(out, func(x, y AdminWaiting) int {
		if c := strings.Compare(x.Fingerprint, y.Fingerprint); c != 0 {
			return c
		}

		return strings.Compare(x.Kind, y.Kind)
	})

	return out
}
