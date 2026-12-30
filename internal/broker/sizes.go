package broker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"unicode/utf8"

	"github.com/space-armada/nitipan/internal/record"
	"github.com/space-armada/nitipan/internal/repoid"
	"github.com/space-armada/nitipan/internal/wire"
)

// textField is one text a node sent that the broker may store, and the most bytes it may be.
type textField struct {
	name, value string
	limit       int
}

// refuseOversizeText answers a call that carries a field over its limit, and reports whether it did.
func refuseOversizeText(w http.ResponseWriter, fields []textField) bool {
	for _, f := range fields {
		if len(f.value) > f.limit {
			refuseSize(w, "the %s is %d bytes, and the limit is %d", f.name, len(f.value), f.limit)

			return true
		}
	}

	return false
}

func refuseSize(w http.ResponseWriter, format string, args ...any) {
	writeErr(w, http.StatusRequestEntityTooLarge, wire.CodeTooLarge, fmt.Sprintf(format, args...))
}

// holderFields are the texts of a holder. They land on leases, other nodes' ones included, as the
// taken-by and ended-by texts.
func (b *Broker) holderFields(h wire.Holder) []textField {
	limit := b.cfg.Limits.HolderField

	return []textField{
		{"holder key", h.Key, limit}, {"holder agent", h.Agent, limit}, {"holder session ID", h.SessionID, limit},
		{"holder handle", h.Handle, limit}, {"holder name", h.Name, limit}, {"holder user", h.User, limit},
	}
}

// cutHolder cuts the holder of a release or a break to the holder field limit. Neither is refused for
// its size, since a refused one would leave a lease claimed before the limit held for ever. The key is
// only compared, so it stays whole.
func (b *Broker) cutHolder(h wire.Holder) wire.Holder {
	limit := b.cfg.Limits.HolderField

	h.Agent, h.SessionID, h.Handle = cutText(h.Agent, limit), cutText(h.SessionID, limit), cutText(h.Handle, limit)
	h.Name, h.User = cutText(h.Name, limit), cutText(h.User, limit)

	return h
}

// refuseOversizeClaim answers a claim over a size limit, and reports whether it did. Every node is held
// to these limits, approved ones included.
func (b *Broker) refuseOversizeClaim(w http.ResponseWriter, req wire.Claim) bool {
	l := b.cfg.Limits

	if len(req.Entries) > l.ClaimNames {
		refuseSize(w, "the claim names %d repo entries, and the limit is %d. Claim fewer paths at once", len(req.Entries), l.ClaimNames)

		return true
	}

	// A name is kept for the holder's later claims, so a claim that carries a long one says how to replace it.
	if len(req.Holder.Name) > l.HolderField {
		refuseSize(w, "the holder name is %d bytes, and the limit is %d. Set a shorter one with 'nitipan advertise --name'", len(req.Holder.Name), l.HolderField)

		return true
	}

	fields := append(b.holderFields(req.Holder),
		textField{"description", req.Description, l.ClaimDescription},
		textField{"anchor", req.Anchor, l.LeaseID},
		textField{"user the claim acts for", req.ActingFor, l.HolderField},
	)

	for _, e := range req.Entries {
		if len(e.Roots) > l.EntryRoots {
			refuseSize(w, "a repo entry of the claim lists %d root commits, and the limit is %d", len(e.Roots), l.EntryRoots)

			return true
		}

		fields = append(fields, textField{"path of a repo entry", e.Path, l.ClaimName})

		for _, root := range e.Roots {
			fields = append(fields, textField{"root commit of a repo entry", root, l.RootLength})
		}
	}

	if refuseOversizeText(w, fields) {
		return true
	}

	raw, err := json.Marshal(req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, wire.CodeBadRequest, "encoding the claim: "+err.Error())

		return true
	}

	if len(raw) > l.Claim {
		refuseSize(w, "the whole claim is %d bytes, and the limit is %d. Claim fewer paths at once, or shorten the description",
			len(raw), l.Claim)

		return true
	}

	return false
}

// oversizeMirror is why discovery cannot use a mirrored lease that carries a field over its limit.
const oversizeMirror = "a field of the record is over the broker's size limit"

// boundMirrors applies the size limits to a snapshot's mirrored leases, before anything reads them. A
// snapshot is never refused, since that ends the node's session.
//
// A lease with an oversize field stays as an unknown holder under its ID, which a claim's anchor is
// matched against. One whose ID is itself oversize is dropped. No anchor can name it, since a claim's
// anchor has the same limit.
func (b *Broker) boundMirrors(leases []wire.MirroredLease) []wire.MirroredLease {
	out := make([]wire.MirroredLease, 0, len(leases))

	for _, ml := range leases {
		switch {
		case len(ml.ID) > b.cfg.Limits.LeaseID:
			continue
		case b.oversizedMirror(ml):
			ml = wire.MirroredLease{ID: ml.ID, Unknown: &wire.UnknownLease{Reason: oversizeMirror, Footprint: wire.FootprintAll}}
		}

		out = append(out, ml)
	}

	return out
}

func (b *Broker) oversizedMirror(ml wire.MirroredLease) bool {
	var texts []string

	if u := ml.Unknown; u != nil {
		texts = append(texts, u.Reason, u.Version, u.Footprint)
	}

	if d := ml.Derived; d != nil {
		texts = append(texts, d.State, d.Reason)

		if b.oversizedEntries(d.Entries) {
			return true
		}
	}

	if rec, err := record.Decode(ml.Record); err == nil {
		h := rec.Holder
		texts = append(texts, h.Agent, h.SessionID, h.Handle, h.Name, h.User, rec.Description, rec.Domain.Name)

		for _, k := range rec.Domain.Keys {
			texts = append(texts, k.Path)
		}
	}

	return slices.ContainsFunc(texts, func(s string) bool { return len(s) > b.cfg.Limits.MirroredField })
}

func (b *Broker) oversizedEntries(entries []repoid.Name) bool {
	l := b.cfg.Limits

	return slices.ContainsFunc(entries, func(e repoid.Name) bool {
		return len(e.Path) > l.MirroredField || len(e.Roots) > l.EntryRoots ||
			slices.ContainsFunc(e.Roots, func(root string) bool { return len(root) > l.RootLength })
	})
}

// keptMessage is how much of a result's message stays once a result must be cut that far.
const keptMessage = 1 << 10

// storedResult is what the broker keeps of a result for a retry of its request: the result itself, or a
// cut copy when it is over the limit. The first answer is never cut.
//
// The cuts go from what a retry can best do without. Overlaps go first. Other leases then keep only what
// names them, which is what a node needs to drop the sidecar of a released lease. The message and the
// lease's own text follow, and last of all the other leases past what fits.
func (b *Broker) storedResult(res wire.Result) (json.RawMessage, error) {
	limit := b.cfg.Limits.StoredResult

	var (
		raw json.RawMessage
		err error
	)

	fits := func() bool {
		raw, err = json.Marshal(res)

		return err != nil || len(raw) <= limit
	}

	if fits() {
		return raw, err
	}

	overlaps := res.Overlaps
	res.Overlaps = overlaps[:keptPrefix(len(overlaps), func(n int) bool {
		res.Overlaps = overlaps[:n]

		return fits()
	})]

	if fits() {
		return raw, err
	}

	others := make([]wire.Lease, len(res.Others))
	for i, o := range res.Others {
		others[i] = wire.Lease{ID: o.ID, Reach: o.Reach, State: o.State, Revision: o.Revision}
	}

	res.Others = others
	if fits() {
		return raw, err
	}

	res.Message = cutText(res.Message, keptMessage)
	if fits() {
		return raw, err
	}

	if l := res.Lease; l != nil {
		res.Lease = &wire.Lease{
			ID: l.ID, Reach: l.Reach, State: l.State, Revision: l.Revision, Token: l.Token, Node: l.Node,
			ExpiresMillis: l.ExpiresMillis, TermMillis: l.TermMillis,
		}
	}

	if fits() {
		return raw, err
	}

	res.Others = others[:keptPrefix(len(others), func(n int) bool {
		res.Others = others[:n]

		return fits()
	})]

	fits()

	return raw, err
}

// keptPrefix returns the longest prefix of n elements for which fits holds, and zero when none does.
func keptPrefix(n int, fits func(int) bool) int {
	return n - sort.Search(n, func(dropped int) bool { return fits(n - dropped) })
}

// cutText returns at most n bytes of s, cut between characters.
func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}

	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}

	return s[:n]
}
