# A refused registration still decodes a body of up to 8 MiB

**Status:** open

## Observed

The broker reads and decodes a registration's whole body before the rate limiter can refuse it. The body limit is
8 MiB. A host over its limit can still make the broker read and parse 8 MiB for each refused attempt.

## Cause

The limiter keys on the source address, and it exempts a key by its machine ID. The machine ID is in the body, so the
handler in `internal/broker/broker.go` decodes the body first. `decodeBody` applies the one 8 MiB limit that every
route shares.

## Repro

Traced from the code on 2026-12-23, while building NIT-011's registration rate limit. Not run.

1. Use up a source's registration allowance.
2. Send further registrations with bodies near 8 MiB.

Expected: a refusal does constant work. Actual: each refusal reads and decodes the whole body.

## Fix

These are design calls:

- A smaller body limit on the register route, such as 64 KiB. A real node's limited fields are at most 256 bytes each.
  An oversize field would then be refused as a bad request, where it is refused as too large today.
- Refusing by source address before the body is read. An exempt key would then need its exemption known without the
  body, which the request does not allow today.
