package broker

import (
	"maps"
	"slices"
	"time"

	"github.com/space-armada/nitipan/internal/wire"
)

// minimalRow reports whether the label's row holds a machine and nothing else: it has no node record
// and no pin record. Such a row only keeps another machine from taking the label. It is never counted,
// expired, or evicted.
func minimalRow(d *Data, label string) bool {
	row, ok := d.Labels[label]
	if !ok {
		return false
	}

	if _, pinned := d.Pins[label]; pinned {
		return false
	}

	_, registered := d.Nodes[NodeKey{MachineID: row.MachineID, UID: row.UID}.String()]

	return !registered
}

// knownLabel reports whether the label has a row that is more than a minimal row. A minimal row or a
// tombstone only keeps another machine from taking a label, so every command and address reads such a
// label as unknown.
func knownLabel(d *Data, label string) bool {
	_, ok := d.Labels[label]

	return ok && !minimalRow(d, label)
}

// unapprovedLabel reports whether the label has no pinned key, no awaited fingerprint, and no forgotten
// mark. Only such a label is capped and expires, since it never held authority.
func unapprovedLabel(d *Data, label string) bool {
	if !knownLabel(d, label) {
		return false
	}

	pin := d.Pins[label]

	return pin.PinnedHash == "" && pin.Awaiting == "" && !pin.Forgotten
}

// protectedLocked returns the labels that are never evicted or expired now: those with an attached
// stream, a live lease, or a delegation. A lease in lapsing is about to lapse, and protects nothing.
//
// A delegation can be granted to a label nobody approved, and takes effect once the label is bound. It
// is authority its user gave with a proof, so only a command with such a proof removes it.
func (b *Broker) protectedLocked(lapsing []string) map[string]bool {
	out := map[string]bool{}

	for _, g := range b.g.grants {
		if g.State == wire.StateLive && !slices.Contains(lapsing, g.ID) {
			out[g.Node] = true
		}
	}

	for _, delegations := range b.store.Data().Delegations {
		for label := range delegations {
			out[label] = true
		}
	}

	for label, row := range b.store.Data().Labels {
		if ns, ok := b.nodes[NodeKey{MachineID: row.MachineID, UID: row.UID}]; ok && ns.stream != nil {
			out[label] = true
		}
	}

	return out
}

// expiredLocked returns the unapproved labels that have been idle longer than the expiry period.
func (b *Broker) expiredLocked(lapsing []string, wall time.Time) []string {
	d := b.store.Data()
	protected := b.protectedLocked(lapsing)

	var out []string

	for label := range d.Labels {
		if !unapprovedLabel(d, label) || protected[label] {
			continue
		}

		if last := b.lastContactLocked(label); !last.IsZero() && wall.Sub(last) > b.cfg.Limits.UnapprovedExpiry {
			out = append(out, label)
		}
	}

	return out
}

// evictionLocked picks the labels to evict so that one more unapproved label fits under the cap, those
// idle longest first. It returns false when the cap is full and nothing may go, as during the grace,
// when a connected node may not have come back yet.
//
// A store from before the cap, or one with admitted labels, can hold more than the cap. Every label
// that may go does then, up to the excess, and the protected ones keep the count above it.
func (b *Broker) evictionLocked() (victims []string, ok bool) {
	d := b.store.Data()

	var unapproved []string

	for label := range d.Labels {
		if unapprovedLabel(d, label) {
			unapproved = append(unapproved, label)
		}
	}

	excess := len(unapproved) + 1 - b.cfg.Limits.UnapprovedLabels
	if excess <= 0 {
		return nil, true
	}

	if b.cfg.Clock.Now() < b.graceUntil {
		return nil, false
	}

	protected := b.protectedLocked(nil)
	eligible := slices.DeleteFunc(unapproved, func(label string) bool { return protected[label] })

	if len(eligible) == 0 {
		return nil, false
	}

	slices.SortFunc(eligible, func(x, y string) int {
		if c := b.lastContactLocked(x).Compare(b.lastContactLocked(y)); c != 0 {
			return c
		}

		return slices.Compare([]byte(x), []byte(y))
	})

	return eligible[:min(excess, len(eligible))], true
}

// removedLabels is what a removal took out of the store, for the cleanup outside it.
type removedLabels struct {
	labels []string
	nodes  []NodeKey
	leases []string
}

// removeLabelsInto removes every record of the labels inside a commit: the node, the row, the pin, the
// pairing code, the binding, the sessions, the delegations to them, their leases, lapsed ones and end
// facts included, and the stored results of their nodes' requests. It moves the leases and results in s,
// which the caller encodes into d, and runs removedLocked once the commit lands.
//
// Another machine may derive a removed label later, so nothing may stay that it would inherit.
func removeLabelsInto(d *Data, s *gstate, labels []string) removedLabels {
	out := removedLabels{labels: labels}

	if len(labels) == 0 {
		return out
	}

	gone := make(map[string]bool, len(labels))

	for _, label := range labels {
		gone[label] = true

		if row, ok := d.Labels[label]; ok {
			nk := NodeKey{MachineID: row.MachineID, UID: row.UID}
			out.nodes = append(out.nodes, nk)

			delete(d.Nodes, nk.String())
		}

		delete(d.Labels, label)
		delete(d.Pins, label)
		delete(d.PairingCodes, label)
		delete(d.Bindings, label)
		delete(d.Sessions, label)
	}

	for user, delegations := range d.Delegations {
		maps.DeleteFunc(delegations, func(label string, _ time.Time) bool { return gone[label] })

		if len(delegations) == 0 {
			delete(d.Delegations, user)
		}
	}

	for _, entries := range []map[string]AdvanceRecord{d.AdvanceApprovals, d.MachineAdmissions} {
		for _, e := range entries {
			maps.DeleteFunc(e.Refused, func(label, _ string) bool { return gone[label] })
		}
	}

	for id, g := range s.grants {
		if gone[g.Node] {
			out.leases = append(out.leases, id)

			delete(s.grants, id)
		}
	}

	requesters := map[string]bool{}
	for _, nk := range out.nodes {
		requesters[nk.String()] = true
	}

	maps.DeleteFunc(s.outcomes, func(_ string, o *outcome) bool { return requesters[o.Node] })

	return out
}

// removedLocked drops what the broker holds in memory for removed labels, once the commit landed.
func (b *Broker) removedLocked(r removedLabels) {
	for _, label := range r.labels {
		b.contacts.drop(label)
	}

	for _, nk := range r.nodes {
		if ns, ok := b.nodes[nk]; ok && ns.stream != nil {
			ns.stream.cancel()
		}

		delete(b.nodes, nk)
	}

	for _, id := range r.leases {
		delete(b.dl, id)
	}
}

// newLabelLocked reports whether registering under the label adds an unapproved label to the store.
func (b *Broker) newLabelLocked(label string) bool {
	return !knownLabel(b.store.Data(), label)
}
