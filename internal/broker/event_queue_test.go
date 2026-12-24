package broker

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/space-armada/nitipan/internal/wire"
)

const queueRounds = 20

// queuedLeases decodes the lease events still queued for a node, by lease ID.
func (h *harness) queuedLeases(n nodeID) map[string][]wire.Lease {
	h.t.Helper()

	out := map[string][]wire.Lease{}

	for _, ev := range h.b.Unacked(n.key()) {
		if ev.Kind != wire.EventLease {
			continue
		}

		var l wire.Lease
		if err := json.Unmarshal(ev.Data, &l); err != nil {
			h.t.Fatal(err)
		}

		out[l.ID] = append(out[l.ID], l)
	}

	return out
}

func (h *harness) release(n nodeID, requestID, leaseID, holderKey string) {
	h.t.Helper()

	status := h.call(n, wire.PathRelease, wire.Release{
		Version: wire.Current, RequestID: requestID, ID: leaseID, Holder: holder(holderKey), Cause: wire.CauseReleased,
	}, nil)
	if status != http.StatusOK {
		h.t.Fatalf("release %s: status %d", leaseID, status)
	}
}

// TestLapseAndReviveRoundsKeepOneQueuedEventPerLease catches a queue that grows with every term for a
// node that renews and never opens a stream.
func TestLapseAndReviveRoundsKeepOneQueuedEventPerLease(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)
	h.claim(laptop, "L1", wire.ReachUser, name("one"), "a")
	h.claim(laptop, "L2", wire.ReachUser, name("two"), "b")

	for range queueRounds {
		h.lapse()
		h.renew(laptop, "L1", "L2")
	}

	h.lapse()

	got := h.queuedLeases(laptop)
	for _, id := range []string{"L1", "L2"} {
		events := got[id]
		if len(events) != 1 {
			t.Fatalf("%s: %d events queued, want the latest one alone", id, len(events))
		}

		if want := uint64(2*queueRounds + 2); events[0].State != wire.StateLapsed || events[0].Revision != want {
			t.Errorf("%s: queued %s at revision %d, want lapsed at %d", id, events[0].State, events[0].Revision, want)
		}
	}

	// A node that connects only now is sent the latest state of each lease and nothing older.
	stream, _, cancel := h.openStream(laptop)
	defer cancel()

	sent := map[string]uint64{}

	for range 2 {
		var l wire.Lease
		if err := json.Unmarshal([]byte(nextEvent(t, stream).Data), &l); err != nil {
			t.Fatal(err)
		}

		sent[l.ID] = l.Revision
	}

	if want := uint64(2*queueRounds + 2); sent["L1"] != want || sent["L2"] != want {
		t.Errorf("the stream sent revisions %v, want %d for both leases", sent, want)
	}
}

// TestAnOpenStreamGetsTheEventThatReplacedOne catches a replacement that keeps the old event's place in
// the queue, which a stream has already passed and so never sends.
func TestAnOpenStreamGetsTheEventThatReplacedOne(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)
	h.claim(laptop, "L1", wire.ReachUser, name("one"), "a")

	stream, _, cancel := h.openStream(laptop)
	defer cancel()

	h.lapse()
	first := nextEvent(t, stream)

	h.renew(laptop, "L1")
	h.lapse()
	second := nextEvent(t, stream)

	var l wire.Lease
	if err := json.Unmarshal([]byte(second.Data), &l); err != nil {
		t.Fatal(err)
	}

	if second.ID == first.ID || l.Revision != 4 {
		t.Errorf("the second event is %s at revision %d, want a new one at revision 4", second.ID, l.Revision)
	}
}

// TestLeasesTheNodeGaveUpLeaveNoQueuedEvents catches events that outlive their leases, which a node that
// releases and claims under new IDs would pile up without end.
func TestLeasesTheNodeGaveUpLeaveNoQueuedEvents(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)

	for i := range queueRounds {
		id := "L" + string(rune('a'+i))
		h.claim(laptop, id, wire.ReachUser, name(id), "a")
		h.lapse()
		h.release(laptop, "release-"+id, id, "a")
	}

	if got := h.queuedLeases(laptop); len(got) != 0 {
		t.Errorf("events queued for %d released leases", len(got))
	}
}

// TestAnEndFactTheNodeClearedLeavesNoQueuedEvent covers the two ways a node drops an end fact itself. A
// fact it has not dropped stays queued, since the event is how its holder learns who ended the lease.
func TestAnEndFactTheNodeClearedLeavesNoQueuedEvent(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)

	for _, id := range []string{"broken", "acked", "unheard"} {
		h.claim(laptop, id, wire.ReachUser, name(id), "a")
		h.call(laptop, wire.PathBreak, wire.Break{
			Version: wire.Current, RequestID: "end-" + id, ID: id, Force: true, By: holder("a"),
		}, nil)
	}

	h.call(laptop, wire.PathBreak, wire.Break{Version: wire.Current, RequestID: "clear", ID: "broken", By: holder("a")}, nil)
	h.snapshotAcked(laptop, []string{"acked"})

	got := h.queuedLeases(laptop)
	if len(got) != 1 || len(got["unheard"]) != 1 || got["unheard"][0].State != wire.StateEnded {
		t.Errorf("queued = %+v, want the end of the lease the node has not cleared", got)
	}
}
