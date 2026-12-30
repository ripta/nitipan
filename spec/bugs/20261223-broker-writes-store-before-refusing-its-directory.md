# The broker writes its store before it refuses the store's directory

**Status:** open

## Observed

A broker whose store directory belongs to another user, or is open to its group or others, refuses to start. By then it
has created the lock file and written the store there. A 1.x store in such a directory is rewritten to 2.0 before the
refusal, with the old store kept as `broker.json.v1`. The case on Kubernetes is a store at the root of a volume, which
belongs to root.

## Cause

`OpenStore` in `internal/broker/store.go`, from line 494, judges the directory's volume and sync folder, but not its
owner or mode. It creates the lock, and `load` writes a new store at line 591, or migrates and rewrites an old one from
line 621.

The owner and mode check is `checkAdminPath` in `internal/broker/pin.go`, from line 845. It runs only when `Serve`
starts the admin socket, after the TCP listener is already up.

## Repro

Traced from the code on 2026-12-23, in the review of NIT-012 M1. Not run.

1. Create an empty store directory, and `chmod 770` it.
2. Point `store` in `broker.json` at a file in it, and run `nitipan broker`.

Expected: the broker refuses the directory and writes nothing in it. Actual, by the trace: `broker.json` and
`broker.json.lock` appear, and then the broker exits saying the directory is accessible to others.

## Fix

Where the directory check runs is a design call:

- `OpenStore` judges the owner and mode before it creates the lock. Nothing is written in a refused directory. Every
  caller of `OpenStore` then gets the rule, including one that serves no admin socket.
- The broker command judges the admin socket path before it opens the store. `OpenStore` stays as it is, and another
  caller of it can still write first. The same move would also report a socket path that is too long before any write.
