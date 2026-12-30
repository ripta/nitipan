# The broker stores text from a node with no size limit

**Status:** fixed

## Observed

Any node the broker serves can grow the store by megabytes with one request. With cross-user features off, that includes a
node nobody approved. The only limit is the 8 MiB request body.

## Cause

- `foundMirror` in `internal/broker/discovery.go:143` copies the holder, description, names, and paths of a mirrored
  lease from a node's snapshot. `overlapsFor` puts them in a claim's result, and the broker keeps that result for 7 days
- A claim's own description and names are stored in the lease and again in the result
- A break's or release's holder text is stored as `ended_by` on the lease, in `internal/broker/grants.go:1000`
- A renewal's `liveness` is stored as sent, in `internal/broker/grants.go:753`. It is not checked against the known values

## Repro

A critique pass on NIT-011 drove the broker's handler from a temporary test:

1. One node sends a snapshot with a mirrored lease that overlaps a repo and has a 1 MiB handle.
2. An approved node claims that repo and releases it, three times.

Expected: the store grows by a few hundred bytes each time. Actual: it grew from 1,449 bytes to 3,149,034, then 6,296,579,
then 9,444,124.

Three breaks with 4 MiB of text each grew another store to 12.6 MB.

Short fields do not prevent it. A snapshot with 5,000 small mirrored leases on one repo made each claim add about 4 MB.
Each overlap in a result also repeats the claim itself. With a 4 KB claim description, each claim added about 24.6 MB.

## Fix

Refuse a `liveness` that is not a known value. Limit the length of every text field a node sends that the broker can store.
Limit the total size of a stored result too.

Built under NIT-011:

- A claim with an oversize field is refused and stores nothing
- A release or a break cuts the holder text it stores, and is never refused for its size
- A mail ack's reason is cut. An oversize sending agent or expired message body is refused
- A mirrored lease with an oversize field is kept as one the broker cannot read, under its ID. One with an oversize ID is
  dropped. The snapshot is accepted, since refusing it would end the node's session
- A renewal whose liveness is not a known value is not renewed
- A stored result has a total size limit, and an unapproved label has a byte budget
