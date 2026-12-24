# Cross-user features stay on when the broker moves to a plain-HTTP listener

**Status:** open

## Observed

Cross-user features need the broker's own listener on loopback, or serving TLS itself. The broker checks that only when
the owner turns the features on. A store that already has them on keeps them on when the broker restarts with no
certificate on a private address.

This is traced through the code. It is not reproduced.

## Cause

`SetCrossUserEnabled` in `internal/broker/user.go:462` holds the only check. `runBroker` in `internal/cli/node.go` checks
the listen address with `CheckListen`, which allows plain HTTP on a private address and does not read the store.

## Repro

1. Run a broker with a certificate and an `oidc` block. Turn cross-user features on.
2. Remove `cert_file` and `key_file`, set `listen` to a private address, and restart.

Expected: the broker refuses, or cross-user features are off. By the trace, it starts with them on.

## Fix

This is a design call:

- Refuse to start, with an error that names both ways out. Nothing crosses the network in the clear, but the owner's own
  leases stop too
- Start with cross-user features inactive until the listener qualifies, and log a warning

As of 2026-12-23, `nitipan broker --insecure` also permits a wildcard or public listener with no certificate, where
this file described only a private one. A store moved onto the Kubernetes base keeps the setting on, behind the plain
hop from the ingress. `docs/operations/kubernetes.md` says how to turn it off.

As of 2026-12-23, note that the first option, refusing to start, conflicts with a user decision. NIT-012 "Cross-user
features are unchanged", decided by the user on 2026-12-21, says: "A store that is moved keeps its behavior. Moving the
whole store is how a user keeps what they had, so the broker behaves with it as it did before, cross-user setting
included." The NIT-012 Decision Log entry for that review gate says the user "ruled that a moved store keeps its
behavior, so the start refusal and key marking are withdrawn". Ask the user before picking that option.
