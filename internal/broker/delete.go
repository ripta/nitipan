package broker

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/space-armada/nitipan/internal/wire"
)

// ErrNotForgotten means a delete named a label that is not forgotten.
var ErrNotForgotten = errors.New("only a forgotten label can be deleted")

// AdminDeleted is what a delete removed.
type AdminDeleted struct {
	// Leases are the live or lapsed leases the delete ended. Sorted.
	Leases []string `json:"leases"`

	// Bounced counts the messages for the label that bounced to their senders, and DroppedBounces the
	// bounces that were waiting for the label.
	Bounced        int `json:"bounced"`
	DroppedBounces int `json:"dropped_bounces"`

	// Delegations counts the delegations to the label.
	Delegations int `json:"delegations"`

	// Awaited are the fingerprints of the approvals that were waiting for a key, and were discarded. Sorted.
	Awaited []string `json:"awaited,omitempty"`

	// Cleared is true when the label was already deleted, and only what kept its machine was removed.
	Cleared bool `json:"cleared,omitempty"`
}

// Delete removes a forgotten label. It bounces the mail waiting for the label, detaches the mail the label
// sent, ends its leases with no end fact, and drops everything else that names it, in one commit. It keeps
// a minimal row and a tombstone, so no other machine can take the label.
//
// A label that only a minimal row or a tombstone holds is cleared, and another machine may take it then.
//
// It is reachable only through the admin socket and by a caller in this process, as Approve is.
func (b *Broker) Delete(label string) (AdminDeleted, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	d := b.store.Data()
	row, hasRow := d.Labels[label]
	tomb, hasTomb := d.Tombstones[label]
	known := knownLabel(d, label)

	switch {
	case known && !d.Pins[label].Forgotten:
		return AdminDeleted{}, fmt.Errorf("label %q: %w. Run nitipan broker forget %s first", label, ErrNotForgotten, label)
	case !hasRow && !hasTomb:
		return AdminDeleted{}, fmt.Errorf("label %q: %w", label, ErrUnknownLabel)
	}

	machine := MachineRef{MachineID: row.MachineID, UID: row.UID}
	if !hasRow {
		machine = MachineRef{MachineID: tomb.MachineID, UID: tomb.UID}
	}

	out := AdminDeleted{
		Leases:         []string{},
		Bounced:        len(heldMail(d, label)),
		DroppedBounces: waitingBounces(d, label),
		Cleared:        !known,
	}

	for id, g := range b.g.grants {
		if g.Node == label && endable(g) {
			out.Leases = append(out.Leases, id)
		}
	}

	slices.Sort(out.Leases)

	for _, delegations := range d.Delegations {
		if _, ok := delegations[label]; ok {
			out.Delegations++
		}
	}

	// An approval that waits for this machine would pin it the next time it registers.
	var approvals []string

	for fp, e := range d.AdvanceApprovals {
		if e.Machine != nil && *e.Machine == machine {
			approvals = append(approvals, fp)
		}
	}

	out.Awaited = slices.Clone(approvals)
	if awaiting := d.Pins[label].Awaiting; awaiting != "" {
		out.Awaited = append(out.Awaited, awaiting)
	}

	slices.Sort(out.Awaited)
	out.Awaited = slices.Compact(out.Awaited)

	now := b.cfg.Now()
	next := b.g.clone()

	var (
		senders []string
		gone    removedLabels
	)

	err := b.commit(func(d *Data) error {
		detachSentMailInto(d, label)
		senders = b.bounceHeldMailInto(d, label, wire.ReasonDeleted, now)
		gone = removeLabelsInto(d, next, []string{label})

		maps.DeleteFunc(d.AdvanceApprovals, func(fp string, _ AdvanceRecord) bool { return slices.Contains(approvals, fp) })

		if known {
			// An older broker drops the tombstone, and still honors this row.
			d.Labels[label] = LabelRecord{MachineID: machine.MachineID, UID: machine.UID, Derivation: row.Derivation}
			d.Tombstones[label] = TombstoneRecord{
				MachineID: machine.MachineID, UID: machine.UID, Derivation: row.Derivation, DeletedAt: now,
			}
		} else {
			delete(d.Tombstones, label)
		}

		return next.encode(d)
	})
	if err != nil {
		return AdminDeleted{}, err
	}

	b.g = next
	b.removedLocked(gone)

	for _, l := range senders {
		b.wakeSendersLocked(l)
	}

	return out, nil
}

// detachSentMailInto takes the label off every message it sent, inside a commit. The messages are still
// delivered under the sender's address, and one that fails later queues no bounce.
func detachSentMailInto(d *Data, label string) {
	for id, m := range d.Mail {
		if m.FromLabel == label {
			m.FromLabel, m.FromSession = "", ""
			d.Mail[id] = m
		}
	}
}

func (b *Broker) handleAdminDelete(w http.ResponseWriter, r *http.Request) {
	var req adminForget

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())

		return
	}

	ans, err := b.Delete(req.Label)
	if err != nil {
		b.adminResult(w, err)

		return
	}

	writeJSON(w, http.StatusOK, ans)
}
