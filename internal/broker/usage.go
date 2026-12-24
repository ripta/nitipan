package broker

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/space-armada/nitipan/internal/wire"
)

// errOverRate is what a commit's function returns when the rate refuses the change it built.
var errOverRate = errors.New("over the write rate")

// limitedLocked reports whether the node is held to the limits on what it stores and how often it
// writes: its label is not pinned to its key. Admitting a machine past the label cap does not lift them.
func (b *Broker) limitedLocked(node NodeKey) bool {
	return !b.pinnedLocked(b.labelOfLocked(node))
}

// howToLift names the command that lifts the count, byte, and rate limits from a node.
func (b *Broker) howToLift(node NodeKey) string {
	rec := b.store.Data().Nodes[node.String()]

	return fmt.Sprintf("Approve the machine with 'nitipan broker approve %s %s' on the broker host", rec.Label,
		wire.Fingerprint(rec.KeyHash))
}

// sourceOf is the address the rate limits count the request against.
func (b *Broker) sourceOf(r *http.Request) netip.Addr {
	return sourceKey(sourceAddress(r.RemoteAddr, r.Header.Values(headerForwardedFor), b.cfg.TrustedProxies))
}

// writeWaitLocked takes one write of a limited node from the rate limits. It returns zero when the
// write may go on, and otherwise how long until one would.
func (b *Broker) writeWaitLocked(r *http.Request, node NodeKey) time.Duration {
	if !b.limitedLocked(node) {
		return 0
	}

	source := b.sourceOf(r)

	wait := b.takeWriteLocked(source)
	if wait > 0 {
		b.limits.refusedWrites.add(source)
	}

	return wait
}

// spendWriteLocked counts a write that no rate refuses, such as the release of a held lease.
func (b *Broker) spendWriteLocked(r *http.Request, node NodeKey) {
	if b.limitedLocked(node) {
		b.takeWriteLocked(b.sourceOf(r))
	}
}

// refuseWriteLocked answers a call that writes the store over the node's rate, and reports whether it
// did.
func (b *Broker) refuseWriteLocked(w http.ResponseWriter, r *http.Request, node NodeKey) bool {
	wait := b.writeWaitLocked(r, node)
	if wait <= 0 {
		return false
	}

	b.answerOverRate(w, node, wait)

	return true
}

func (b *Broker) answerOverRate(w http.ResponseWriter, node NodeKey, wait time.Duration) {
	seconds := int((wait + time.Second - 1) / time.Second)

	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeErr(w, http.StatusTooManyRequests, wire.CodeUnavailable, fmt.Sprintf("the broker limits how often a machine nobody "+
		"approved may change what it stores, and this one is over the limit. It may try again in %d s. %s", seconds,
		b.howToLift(node)))
}

// storedUse is what the broker stores for one node: its leases, its request results, and the bytes of
// both as the store file holds them.
type storedUse struct {
	leases, results, bytes int
}

func useOf(s *gstate, node NodeKey) (storedUse, error) {
	var use storedUse

	add := func(row any) error {
		raw, err := json.Marshal(row)
		if err != nil {
			return fmt.Errorf("measuring a stored row: %w", err)
		}

		use.bytes += len(raw)

		return nil
	}

	for _, g := range s.grants {
		if g.nodeKey() != node {
			continue
		}

		use.leases++

		if err := add(g); err != nil {
			return storedUse{}, err
		}
	}

	requester := node.String()

	for _, o := range s.outcomes {
		if o.Node != requester {
			continue
		}

		use.results++

		if err := add(o); err != nil {
			return storedUse{}, err
		}
	}

	return use, nil
}

// overStoreLimit is a change a count or the byte budget refuses. Its text is the refusal.
type overStoreLimit string

func (e overStoreLimit) Error() string { return string(e) }

// checkStoreLocked refuses a change that takes the node past a count or its byte budget. A change that
// raises none of them is let through, so a node already over one can still give leases up.
func (b *Broker) checkStoreLocked(node NodeKey, next *gstate) error {
	before, err := useOf(b.g, node)
	if err != nil {
		return err
	}

	after, err := useOf(next, node)
	if err != nil {
		return err
	}

	l := b.cfg.Limits

	var text string

	switch {
	case after.leases > l.UnapprovedLeases && after.leases > before.leases:
		text = fmt.Sprintf("the broker holds at most %d leases for a machine nobody approved, and this one holds that many. A lease "+
			"counts until it is released, or until its node has heard that it was taken or ended", l.UnapprovedLeases)
	case after.results > l.UnapprovedResults && after.results > before.results:
		text = fmt.Sprintf("the broker keeps at most %d request results for a machine nobody approved, and it keeps that many for "+
			"this one. A result expires %d days after its request", l.UnapprovedResults, int(OutcomeTTL/(24*time.Hour)))
	case after.bytes > l.UnapprovedBytes && after.bytes > before.bytes:
		text = fmt.Sprintf("the broker keeps at most %d bytes of leases and request results for a machine nobody approved, and this "+
			"call would take this one to %d", l.UnapprovedBytes, after.bytes)
	default:
		return nil
	}

	return overStoreLimit(text + ". " + b.howToLift(node))
}
