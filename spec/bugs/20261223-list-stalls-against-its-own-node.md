# `nitipan list` stalls for 5 seconds against its own node

**Status:** open

## Observed

`nitipan list` sometimes takes 5 seconds longer than it should. The node then warns "the state lock stayed busy for
5s". It is intermittent.

## Cause

Two parties each wait on the other until a timeout breaks the tie:

- `Engine.list` holds the state lock while `Emit` runs, at `internal/lease/list.go:76` and `:175`.
- `Emit` asks the node for the broker's leases, at `internal/cli/list.go:87` and `internal/cli/wider.go:183`.
- The node's event loop is waiting for the same lock in `derivedFor`, at `internal/node/derive.go:55`. It cannot
  answer until the lock is free.

The lock timeout ends the wait after 5 seconds.

## Repro

Confirmed on 2026-12-23 by a goroutine dump taken during the stall, while fixing review findings for NIT-011. One
instrumented run did not stall.

```
make test TEST_PKGS=./internal/cli TEST_ARGS="-run AnOverLongName -count=3 -v"
```

Expected: the test takes about 1 second. Actual: about 7 seconds in most runs, 5 of them in the stall.

`git log` on `internal/lease`, `internal/cli/list.go`, and `internal/node/derive.go` shows no change to this lock order
in the NIT-011 work. The base commit was not run to confirm that.

Not verified: these stalls may explain why `internal/cli` took between 213 and 264 seconds under the race detector in
runs that changed no CLI test.

## Fix

Ask the node for the broker's leases outside the state lock. This is a design call, since delivery marking also
happens around `Emit`, and it must still see one consistent view.
