# A registration's node version has no length limit

**Status:** fixed

## Observed

`POST /v1/register` limits the machine ID, host, and user to 256 bytes each. The node version in the same request has
no limit of its own. The broker logs it on each successful registration, so one registration can write a log line of
about 8 MiB, the request body limit.

## Cause

The field size limits in `internal/broker/limits.go` name the machine ID, host, user, and pairing hash. The
registration handler in `internal/broker/broker.go` checks those and not `NodeVersion`.

## Repro

Traced from the code on 2026-12-23, while building NIT-011's registration rate limit. Not run.

1. Register with a node version of several megabytes, from a key that passes the rate limit.

Expected: the registration is refused as too large. Actual: it is accepted, and the version is logged whole.

## Fix

Add the node version to the field size limits, with the 256-byte limit of the other registration fields. NIT-011's
"What an unapproved node can store" limits every stored text field, so its M3 is the place to add it.
