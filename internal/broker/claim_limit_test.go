package broker

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/space-armada/nitipan/internal/repoid"
	"github.com/space-armada/nitipan/internal/wire"
)

// post sends one call and returns its status, its Retry-After header, and the broker's refusal, if any.
// A good answer is decoded into out, when out is set.
func (h *harness) post(n nodeID, path string, body, out any) (status int, retry string, refusal wire.Error) {
	h.t.Helper()

	resp := h.do(http.MethodPost, path, n, body)

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}

	switch {
	case resp.StatusCode >= http.StatusBadRequest:
		if err := json.Unmarshal(data, &refusal); err != nil {
			h.t.Fatalf("%s: status %d with a body that is no error: %v", path, resp.StatusCode, err)
		}
	case out != nil && len(data) > 0:
		if err := json.Unmarshal(data, out); err != nil {
			h.t.Fatalf("%s: decoding the answer: %v", path, err)
		}
	}

	return resp.StatusCode, resp.Header.Get("Retry-After"), refusal
}

// claimOf is a claim of one path under one root, which a test then changes.
func claimOf(id, path string) wire.Claim {
	return wire.Claim{
		Version: wire.Current, ID: id, Reach: wire.ReachUser, Entries: name(path), Derivation: 1, Anchor: "anchor-" + id,
		Holder: holder("a"), ActingFor: "someone",
	}
}

func long(n int) string { return strings.Repeat("x", n) }

type oversizeClaimTest struct {
	Name   string
	Change func(*wire.Claim)

	// Says is what the refusal names, which tells the checks apart.
	Says string
}

var oversizeClaimTests = []oversizeClaimTest{
	{Name: "description", Says: "the description", Change: func(c *wire.Claim) { c.Description = long(4<<10 + 1) }},
	{Name: "path", Says: "the path of a repo entry", Change: func(c *wire.Claim) { c.Entries = name(long(4<<10 + 1)) }},
	{Name: "too many entries", Says: "1025 repo entries", Change: func(c *wire.Claim) { c.Entries = slices.Repeat(name("a"), 1025) }},
	{Name: "too many roots", Says: "257 root commits", Change: func(c *wire.Claim) {
		c.Entries = []repoid.Name{repoid.New(rootList(257), "a", false, false)}
	}},
	{Name: "root commit", Says: "the root commit", Change: func(c *wire.Claim) { c.Entries = name("a", long(65)) }},
	{Name: "holder key", Says: "the holder key", Change: func(c *wire.Claim) { c.Holder.Key = long(257) }},
	{Name: "holder agent", Says: "the holder agent", Change: func(c *wire.Claim) { c.Holder.Agent = long(257) }},
	{Name: "holder session ID", Says: "the holder session ID", Change: func(c *wire.Claim) { c.Holder.SessionID = long(257) }},
	{Name: "holder handle", Says: "the holder handle", Change: func(c *wire.Claim) { c.Holder.Handle = long(257) }},
	{Name: "holder name", Says: "nitipan advertise --name", Change: func(c *wire.Claim) { c.Holder.Name = long(257) }},
	{Name: "holder user", Says: "the holder user", Change: func(c *wire.Claim) { c.Holder.User = long(257) }},
	{Name: "anchor", Says: "the anchor", Change: func(c *wire.Claim) { c.Anchor = long(65) }},
	{Name: "user acted for", Says: "the user the claim acts for", Change: func(c *wire.Claim) { c.ActingFor = long(257) }},
	{Name: "whole claim", Says: "the whole claim", Change: func(c *wire.Claim) {
		c.Entries = nil
		for i := range 9 {
			c.Entries = append(c.Entries, name(long(4000)+string(rune('a'+i)))...)
		}
	}},
}

func rootList(n int) []string {
	roots := make([]string, n)
	for i := range roots {
		roots[i] = strings.Repeat("a", 36) + string([]byte{'a' + byte(i/26%26), 'a' + byte(i%26), 'a' + byte(i/676), 'a'})
	}

	return roots
}

type nodeStanding struct {
	Name     string
	Approved bool
}

var nodeStandings = []nodeStanding{{Name: "unapproved"}, {Name: "approved", Approved: true}}

// TestAnOversizeClaimFieldIsRefusedWithoutAWrite catches a size limit that is checked after the store
// write, not at all, or only for nodes nobody approved.
func TestAnOversizeClaimFieldIsRefusedWithoutAWrite(t *testing.T) {
	for _, standing := range nodeStandings {
		for _, test := range oversizeClaimTests {
			t.Run(standing.Name+"/"+test.Name, func(t *testing.T) {
				h := newHarness(t, nil)
				h.register(laptop)

				if standing.Approved {
					h.approve(laptop, labelFor(laptop))
				}

				req := claimOf("L1", "svc")
				test.Change(&req)

				before := h.writes()

				status, _, e := h.post(laptop, wire.PathClaim, req, nil)
				if status != http.StatusRequestEntityTooLarge || e.Code != wire.CodeTooLarge {
					t.Errorf("status %d, code %q, want a size refusal: %.200s", status, e.Code, e.Message)
				}

				if !strings.Contains(e.Message, test.Says) {
					t.Errorf("the refusal names something else than %q: %.200s", test.Says, e.Message)
				}

				if h.writes() != before {
					t.Errorf("the refused claim wrote the store %d times", h.writes()-before)
				}
			})
		}
	}
}

func TestAClaimWithAFourKiBPathIsAccepted(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)

	req := claimOf("L1", long(4<<10))
	req.Description = long(4 << 10)

	var res wire.Result
	if status, _, e := h.post(laptop, wire.PathClaim, req, &res); status != http.StatusOK || res.Code != wire.CodeGranted {
		t.Fatalf("status %d, code %q: %s", status, res.Code, e.Message)
	}
}

type oversizeHolderTest struct {
	Name, Path string

	// Holds says which node holds the lease "L1". The laptop makes the call, so a lease the studio holds is
	// one that records the caller's holder.
	Holds nodeID
	Body  any
}

// hugeHolder has every holder field over the limit.
func hugeHolder(key string) wire.Holder {
	return wire.Holder{Key: key, Agent: long(4096), SessionID: long(4096), Handle: long(4096), Name: long(4096), User: long(4096)}
}

var oversizeHolderTests = []oversizeHolderTest{
	{Name: "a release of a held lease", Path: wire.PathRelease, Holds: laptop, Body: wire.Release{
		Version: wire.Current, RequestID: "R1", ID: "L1", Cause: wire.CauseReleased, Holder: hugeHolder("a"),
	}},
	{Name: "a release of another node's lease", Path: wire.PathRelease, Holds: studio, Body: wire.Release{
		Version: wire.Current, RequestID: "R1", ID: "L1", Cause: wire.CauseReleased, Holder: hugeHolder(long(4096)),
	}},
	{Name: "a break", Path: wire.PathBreak, Holds: laptop, Body: wire.Break{
		Version: wire.Current, RequestID: "B1", ID: "L1", Force: true, By: hugeHolder(long(4096)),
	}},
}

// TestAReleaseOrBreakIsNeverRefusedForAHoldersSize catches a size refusal of a call that gives a lease
// up, which leaves a lease claimed before the limit held for ever, and the oversize text stored.
func TestAReleaseOrBreakIsNeverRefusedForAHoldersSize(t *testing.T) {
	for _, test := range oversizeHolderTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.twoNodes()
			h.claim(test.Holds, "L1", wire.ReachUser, name("svc"), "a")

			status, _, e := h.post(laptop, test.Path, test.Body, nil)
			if status != http.StatusOK {
				t.Fatalf("status %d: %.200s", status, e.Message)
			}

			for _, l := range h.b.Leases() {
				if l.State != wire.StateEnded {
					t.Errorf("the lease is still %s", l.State)
				}
			}

			if bytes.Contains(h.storeBytes(), []byte(long(DefaultLimits.HolderField+1))) {
				t.Error("an oversize holder field reached the store")
			}
		})
	}
}

// storeBytes is the store file as it stands.
func (h *harness) storeBytes() []byte {
	h.t.Helper()

	data, err := json.Marshal(h.data())
	if err != nil {
		h.t.Fatal(err)
	}

	return data
}

type mirrorFieldTest struct {
	Name string

	// Mirror returns a mirrored lease of svc whose field carries the marker past the limit.
	Mirror func(t *testing.T, marker string) wire.MirroredLease
}

var mirrorFieldTests = []mirrorFieldTest{
	{Name: "holder handle", Mirror: func(t *testing.T, marker string) wire.MirroredLease {
		return machineMirror(t, "M1", marker, okEntries("svc"), "/work/svc")
	}},
	{Name: "record path", Mirror: func(t *testing.T, marker string) wire.MirroredLease {
		return machineMirror(t, "M1", "h", okEntries("svc"), "/work/"+marker)
	}},
	{Name: "derived path", Mirror: func(t *testing.T, marker string) wire.MirroredLease {
		return machineMirror(t, "M1", "h", okEntries(marker), "/work/svc")
	}},
	{Name: "derived reason", Mirror: func(t *testing.T, marker string) wire.MirroredLease {
		return machineMirror(t, "M1", "h", &wire.Derived{State: wire.DerivedFailed, Reason: marker}, "/work/svc")
	}},
	{Name: "unknown reason", Mirror: func(_ *testing.T, marker string) wire.MirroredLease {
		return wire.MirroredLease{ID: "M1", Unknown: &wire.UnknownLease{Reason: marker, Footprint: wire.FootprintAll}}
	}},
	{Name: "resource name", Mirror: func(t *testing.T, marker string) wire.MirroredLease {
		return resourceMirror(t, "M1", "h", marker)
	}},
}

// TestAnOversizeMirroredFieldNeverReachesTheStore catches a mirrored field that a grant's overlaps or a
// refusal would copy into a stored result, and a snapshot refused for one, which would end the node's
// session.
func TestAnOversizeMirroredFieldNeverReachesTheStore(t *testing.T) {
	marker := "marker-" + long(4<<10)

	for _, test := range mirrorFieldTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.twoNodes()

			if status := h.snapshot(studio, test.Mirror(t, marker)); status >= http.StatusBadRequest {
				t.Fatalf("the snapshot got status %d", status)
			}

			res := h.claim(laptop, "L1", wire.ReachShared, name("svc"), "a")
			if res.Code != wire.CodeGranted {
				t.Fatalf("claim = %+v", res)
			}

			if bytes.Contains(h.storeBytes(), []byte("marker-")) {
				t.Error("the oversize text reached the store")
			}

			// The lease stays as one the broker cannot read, so a claim anchored on it still finds it.
			h.b.mu.Lock()
			kept := h.b.node(studio.key()).snapshot
			h.b.mu.Unlock()

			if len(kept) != 1 || kept[0].ID != "M1" || kept[0].Unknown == nil || kept[0].Record != nil || kept[0].Derived != nil {
				t.Errorf("the broker kept %.300v, want M1 as an unknown lease", kept)
			}
		})
	}
}

func TestAMirroredLeaseWithAnOversizeIDIsDropped(t *testing.T) {
	h := newHarness(t, nil)
	h.twoNodes()

	if status := h.snapshot(studio, rec(long(65)), rec("M2")); status >= http.StatusBadRequest {
		t.Fatalf("the snapshot got status %d", status)
	}

	h.b.mu.Lock()
	kept := h.b.node(studio.key()).snapshot
	h.b.mu.Unlock()

	if len(kept) != 1 || kept[0].ID != "M2" {
		t.Errorf("the broker kept %.300v, want only M2", kept)
	}
}

// storedOf returns the result the broker keeps for the request.
func (h *harness) storedOf(id string) (res wire.Result, size int) {
	h.t.Helper()

	var o outcome
	if err := json.Unmarshal(h.data().Outcomes[id], &o); err != nil {
		h.t.Fatalf("no stored result for %s: %v", id, err)
	}

	if err := json.Unmarshal(o.Result, &res); err != nil {
		h.t.Fatal(err)
	}

	return res, len(o.Result)
}

type trimTest struct {
	Name string

	// Limit is the stored result's limit, and Others how many leases of the laptop the result lists.
	Limit, Others int
}

var trimTests = []trimTest{
	{Name: "other leases keep their IDs", Limit: 4 << 10, Others: 20},
	{Name: "a list too long for its IDs alone is cut", Limit: 1 << 10, Others: 40},
}

// TestAStoredResultIsTrimmedToItsLimit catches a result kept whole past the limit, a first answer cut
// along with the stored one, and a cut that loses the lease IDs a node drops its sidecars by.
func TestAStoredResultIsTrimmedToItsLimit(t *testing.T) {
	for _, test := range trimTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, func(c *Config) { c.Limits.StoredResult = test.Limit })
			h.register(laptop)
			h.approve(laptop, labelFor(laptop))

			for i := range test.Others + 1 {
				req := claimOf("L"+string(rune('A'+i)), "svc/"+string(rune('A'+i)))
				req.Description = long(1 << 10)

				h.post(laptop, wire.PathClaim, req, nil)
			}

			release := wire.Release{
				Version: wire.Current, RequestID: "R1", Name: &name("svc")[0], Cause: wire.CauseReleased, Holder: holder("a"),
			}

			var first, again wire.Result

			h.post(laptop, wire.PathRelease, release, &first)

			if len(first.Others) != test.Others || first.Others[0].Description == "" {
				t.Fatalf("the first answer lists %d other leases, want all %d whole", len(first.Others), test.Others)
			}

			stored, size := h.storedOf("R1")
			if size > test.Limit {
				t.Errorf("the broker keeps %d bytes, over the limit of %d", size, test.Limit)
			}

			if stored.Code != wire.CodeReleased || stored.Lease == nil || stored.Lease.ID != first.Lease.ID || len(stored.Others) == 0 {
				t.Fatalf("the stored result lost what a retry needs: %+v", stored)
			}

			for i, o := range stored.Others {
				if o.ID != first.Others[i].ID || o.Description != "" {
					t.Errorf("other lease %d is stored as %+v", i, o)
				}
			}

			h.post(laptop, wire.PathRelease, release, &again)

			if again.Lease.ID != first.Lease.ID || len(again.Others) != len(stored.Others) {
				t.Errorf("the retry got %d other leases, want the stored %d", len(again.Others), len(stored.Others))
			}
		})
	}
}

// TestAResultWithManyOverlapsIsTrimmedToItsLimit catches overlaps left to grow a stored result without
// bound, however many machine leases a claim meets.
func TestAResultWithManyOverlapsIsTrimmedToItsLimit(t *testing.T) {
	h := newHarness(t, nil)
	h.twoNodes()

	var mirrors []wire.MirroredLease
	for i := range 40 {
		mirrors = append(mirrors, machineMirror(t, "M"+string(rune('A'+i)), "h", okEntries("svc"), "/work/"+long(4000)))
	}

	h.snapshot(studio, mirrors...)

	first := h.claim(laptop, "L1", wire.ReachShared, name("svc"), "a")

	stored, size := h.storedOf("L1")
	if len(first.Overlaps) != 40 || size > DefaultLimits.StoredResult || len(stored.Overlaps) == 0 || len(stored.Overlaps) >= 40 {
		t.Errorf("the answer carries %d overlaps, and the store %d in %d bytes", len(first.Overlaps), len(stored.Overlaps), size)
	}

	if stored.Lease == nil || stored.Lease.ID != "L1" || len(stored.Lease.Entries) != 1 {
		t.Errorf("the stored result lost the lease: %+v", stored.Lease)
	}
}

type mailTextTest struct {
	Name, Path string
	Body       any
}

var oversizeMailTests = []mailTextTest{
	{Name: "sending agent", Path: wire.PathMailSend, Body: wire.MailSend{
		Version: wire.Current, ID: fakeID(1), To: "someone@somewhere", Body: "hello", FromAgent: long(257),
	}},
	{Name: "body of an expired message", Path: wire.PathMailReport, Body: wire.MailReport{
		Version: wire.Current, Expired: []wire.ExpiredMail{{ID: fakeID(1), Body: long(wire.MaxMailBody + 1)}},
	}},
}

func TestAnOversizeMailTextIsRefusedWithoutAWrite(t *testing.T) {
	for _, test := range oversizeMailTests {
		t.Run(test.Name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.register(laptop)
			h.approve(laptop, labelFor(laptop))
			seedMail(h)

			before := h.writes()

			status, _, e := h.post(laptop, test.Path, test.Body, nil)
			if status != http.StatusRequestEntityTooLarge || e.Code != wire.CodeTooLarge || h.writes() != before {
				t.Errorf("status %d, code %q after %d writes, want a size refusal and none: %.200s", status, e.Code,
					h.writes()-before, e.Message)
			}
		})
	}
}

// TestALongMailAckReasonIsCut catches a reason stored whole, and one refused, which would end the session
// of the node that acks on its stream's handler.
func TestALongMailAckReasonIsCut(t *testing.T) {
	h := newHarness(t, nil)
	h.register(laptop)
	seedMail(h)

	ack := wire.MailAck{Version: wire.Current, ID: fakeID(1), Outcome: wire.MailRefused, Reason: long(4096)}
	if status, _, e := h.post(laptop, wire.PathMailAck, ack, nil); status >= http.StatusBadRequest {
		t.Fatalf("status %d: %s", status, e.Message)
	}

	if got := h.data().Mail[fakeID(1)].BounceReason; got != long(DefaultLimits.MailReason) {
		t.Errorf("the broker kept a reason of %d bytes, want %d", len(got), DefaultLimits.MailReason)
	}
}
