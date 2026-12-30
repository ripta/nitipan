# The broker's own advice after `forget` takes over a coworker's machine

**Status:** open

## Observed

After `nitipan broker forget <label>`, the broker's output tells the owner to approve the machine's new key. It says so
for any label. When the label is a coworker's, approving it binds the machine to the owner. The coworker's held mail
bounces, every delegation to the label is dropped, and its leases move to the owner. A second `forget` brings none of
that back.

Three other messages give the same advice without saying whose machine it fits.

## Cause

`forget` unpins the label and keeps the coworker as its last bound user. `approve` on an unpinned label falls through
`approveHashLocked` in `internal/broker/pin.go` to `bindLocked` with the owner. `bindInto` in
`internal/broker/user.go` then sees a different user, and moves the label over.

The messages that send the owner there:

- `internal/cli/broker_admin.go`, in the `forget` command: "Approve the machine's new key with: nitipan broker approve
  <label> <fingerprint>".
- `internal/broker/user.go`, in the two refusals of `SetCrossUserEnabled`: "approve the new key".
- `internal/broker/broker.go`, `ErrKeyPinned`: "then approve its new key".

`docs/operations/users-and-access.md` documents forget-then-approve as a deliberate takeover. So the behavior is
intended. The advice is the defect: it offers a takeover as the routine next step.

## Repro

Traced from the code on 2026-12-23, in the final review of NIT-012 M1 to M3. Not run.

1. Turn cross-user features on, and bind a coworker's machine through sign-in.
2. On the broker host, run `nitipan broker forget <label>` for that machine.
3. On the machine, run `nitipan node rekey` and restart the node.
4. Follow the printed advice: `nitipan broker approve <label> <fingerprint>`.

Expected: the advice sends a coworker's machine to `nitipan node pair` and the sign-in page. Actual, by the trace: the
machine is bound to the owner, and the coworker's mail, delegations, and leases are gone from it.

The docs gave the same advice in five passages. They were corrected on 2026-12-23.

## Fix

The message text has one correct answer: say that approving fits the owner's own machine, and that a coworker pairs
theirs with `nitipan node pair`. The `forget` output can name the label's last bound user.

Whether `approve` should guard the takeover is a design call:

- `approve` refuses a label whose last bound user is not the owner, unless a flag confirms the takeover. The obvious
  path is then the safe one. Scripts that rely on forget-then-approve to take a machine over need the flag.
- `approve` stays as it is, and only the messages change. A takeover stays one command away from an owner who misreads
  whose label it is.
