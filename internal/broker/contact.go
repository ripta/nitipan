package broker

import "time"

// contactTracker holds each label's last contact with the broker. A contact is a registration, a
// heartbeat, a snapshot, a stream opening, or a successful pairing call.
//
// The times live in memory, since a save rewrites the whole store and nodes heartbeat all the time.
// commit folds the changed ones into any write, and the sweeper saves them at most once per save
// interval. Nothing is saved when a stream closes, so a node that opens streams in a loop forces no
// writes. Broker.mu guards it.
type contactTracker struct {
	at    map[string]time.Time
	dirty map[string]bool
}

func newContactTracker() contactTracker {
	return contactTracker{at: map[string]time.Time{}, dirty: map[string]bool{}}
}

func (c *contactTracker) touch(label string, at time.Time) {
	c.at[label] = at
	c.dirty[label] = true
}

// presentations holds when each pending key was last presented, for the times the store does not hold
// yet. A repeat registration only moves that time, so it is saved in batches with last contact.
// Broker.mu guards it.
type presentations struct {
	at map[string]map[string]time.Time
}

func (p *presentations) touch(label, hash string, at time.Time) {
	if p.at == nil {
		p.at = map[string]map[string]time.Time{}
	}

	if p.at[label] == nil {
		p.at[label] = map[string]time.Time{}
	}

	p.at[label][hash] = at
}

// fold writes the unsaved times into the pending keys of d. It never adds a key, so one that an
// approval or a removal dropped stays gone.
func (p *presentations) fold(d *Data) {
	for label, hashes := range p.at {
		for hash, at := range hashes {
			if stored, ok := d.Pins[label].Pending[hash]; ok && at.After(stored) {
				d.Pins[label].Pending[hash] = at
			}
		}
	}
}

// saved forgets the folded times, once the store holds them.
func (p *presentations) saved() {
	clear(p.at)
}

// presentedLocked is the later of the pending key's time in memory and its stored one.
func (b *Broker) presentedLocked(label, hash string, stored time.Time) time.Time {
	if mem := b.presented.at[label][hash]; mem.After(stored) {
		return mem
	}

	return stored
}

// fold writes the unsaved times into the label rows of d, and returns the labels it covered. It never
// creates a row, since a row with no node and no pin reads as a minimal row, which nothing removes.
func (c *contactTracker) fold(d *Data) []string {
	var folded []string

	for label := range c.dirty {
		row, ok := d.Labels[label]
		if !ok || minimalRow(d, label) {
			continue
		}

		if c.at[label].After(row.LastSeen) {
			row.LastSeen = c.at[label]
			d.Labels[label] = row
		}

		folded = append(folded, label)
	}

	return folded
}

// saved marks the folded times as written, once the store holds them.
func (c *contactTracker) saved(labels []string) {
	for _, label := range labels {
		delete(c.dirty, label)
	}
}

func (c *contactTracker) drop(label string) {
	delete(c.at, label)
	delete(c.dirty, label)
}

// lastContactLocked is the later of the label's time in memory and its stored one. Memory is empty
// after a restart, until the node is heard from.
func (b *Broker) lastContactLocked(label string) time.Time {
	at := b.store.Data().Labels[label].LastSeen

	if mem := b.contacts.at[label]; mem.After(at) {
		return mem
	}

	return at
}

// touchLocked records a contact from the node registered under key.
func (b *Broker) touchLocked(key NodeKey) {
	if label := b.labelOfLocked(key); label != "" {
		b.contacts.touch(label, b.cfg.Now())
	}
}

// saveContactsLocked writes the changed times when a save interval passed since it last did.
func (b *Broker) saveContactsLocked(now time.Duration) {
	if len(b.contacts.dirty) == 0 || now-b.lastSave < b.cfg.Limits.ContactSaveInterval {
		return
	}

	b.lastSave = now

	_ = b.commit(func(*Data) error { return nil })
}

// stampContacts gives every label a last contact of now. A minimal row holds only its machine, and
// stays that way.
func stampContacts(d *Data, now time.Time) {
	for label, row := range d.Labels {
		if minimalRow(d, label) {
			continue
		}

		row.LastSeen = now
		d.Labels[label] = row
	}

	d.ContactStamped = now
}
