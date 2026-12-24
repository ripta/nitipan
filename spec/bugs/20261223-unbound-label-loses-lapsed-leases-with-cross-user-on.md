# An unbound label loses its lapsed leases after 30 days with cross-user features on

**Status:** open, not confirmed

## Observed

A machine whose label is bound to no user is refused once cross-user features are on. It then only pings. A ping
records no contact, so after 30 days the broker drops the machine's lapsed leases. When the owner binds the label, the
holder gets "no record" where a renewal would have revived the lease.

The machine can hold such leases from claims it made while the features were off.

## Cause

The 30-day drop of lapsed leases in `internal/broker/grants.go` reads last contact. A refused node makes none, by the
decision "Last seen means last contact" in NIT-011.

The drop already skips a label that is refused because the features are off. It does not skip a label that is refused
because it is unbound.

## Repro

Traced from the code on 2026-12-23, while fixing review findings for NIT-011. Not run.

1. With cross-user features off, register a node and claim a lease.
2. Turn the features on, and leave the node's label unbound.
3. Let the lease lapse, and let 30 days pass.
4. Bind the label, and renew.

Expected: the lease is revived. Actual, by the trace: the lease is gone.

## Fix

This is a design call:

- Skip the drop for any pinned label the broker refuses for a scope reason. The leases then stay for as long as the
  owner leaves the label unbound.
- Keep the drop, and say in the docs that an unbound machine loses lapsed leases after 30 days.
