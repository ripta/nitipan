# An unapproved host can grow the broker's store without bound

**Status:** fixed

## Observed

`POST /v1/register` needs no approval and accepts any non-empty bearer key and machine ID. Each new machine ID adds
permanent records to the broker's store. So does each new key under one machine ID. Nothing caps or expires them.

The comment on `maxPendingKeys` in `internal/broker/pin.go:26` says the cap exists "so a host that keeps registering
cannot grow the store". The cap covers only the pending keys under one label.

Every accepted registration clones the whole store, writes it, and syncs it to disk under the broker's one lock. A larger
store makes every later write slower, for every node. A failed write, such as one on a full disk, stops the broker.

## Cause

- `recordRegistrationLocked` in `internal/broker/broker.go:576` writes to `Nodes`, `Labels`, `Pins`, and `KeySchemes`
  with no limit on their size.
- `KeySchemes` gains one entry for each distinct key. No code deletes from it. Evicting a pending key leaves its entry.
- No code deletes from `Labels`. `nitipan broker forget` keeps the label's row and its forgotten pin.
- No registration route has a rate limit.

NIT-006 accepted the growth of `KeySchemes`. Its Decision Log says the marks are never pruned, "since a forgotten key's
mark must outlive it", and that a host registering fresh keys "grows them, as it already grows the label table". The
comment on `maxPendingKeys` contradicts that.

`LabelRecord.LastSeen` is set only at registration. A node that stays connected keeps an old time, so expiry cannot use
it as it is. `nitipan broker bindings` prints that old time, and the 30-day cleanup of lapsed leases reads it.

`PendingAdmissions` has no cap either. Growing it takes a successful sign-in at the identity provider, so the exposure
is smaller.

## Repro

Register through the broker's handler, with no approval:

1. Register machine `one` 200 times, with a new key each time.
2. Register 200 new machine IDs, once each.

Expected: the store stops growing at some bound. Actual, from a temporary test on 2026-12-20:

| After | Labels | Nodes | Key schemes | Pending keys | Store bytes |
|-------|--------|-------|-------------|--------------|-------------|
| step 1 | 1 | 1 | 200 | 8 | 16,419 |
| step 2 | 201 | 201 | 201 | 208 | 101,725 |

## Fix

NIT-011 drafts the fix. It keeps every `KeySchemes` mark, so it slows that growth and does not stop it.

Dropping the `KeySchemes` entry of an evicted pending key needs care. The mark records that a key once crossed plain
HTTP. A key that comes back after eviction would lose that mark.

These are design calls:

- How to bound unapproved labels: a cap on their count, an expiry by last-seen time, or both. A cap alone lets a flood
  shut out a real new machine. Eviction must not touch a pinned, awaited, or forgotten label.
- Whether to rate-limit registration, and by what. A limit by source address treats every machine behind one proxy as
  one host.
- Whether `broker forget` should be able to delete a label's row.

Built under NIT-011:

- Unapproved labels are capped at 500 and expire after 90 days idle. The bug's repro leaves the store at that cap
- Registrations from unapproved keys are rate-limited by source and overall
- What an unapproved node stores after it registers is limited in size, count, bytes, and rate
- `nitipan broker delete` removes a forgotten label
- The registration fields have a size limit, and a node's last contact is what expiry reads
- Pending admissions are capped and expire
- Every `KeySchemes` mark is still kept, one for each new key. The rate limit slows that growth and does not stop it, as
  NIT-011 decided

## Workarounds

Put the broker on a private network or behind a firewall, so only your own machines reach it.
