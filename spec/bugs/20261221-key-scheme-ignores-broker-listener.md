# A key that crosses a plain hop behind a TLS proxy stays marked as HTTPS

**Status:** open
**Validation:** traced through the code, not reproduced

## Observed

NIT-006 says a key that once crossed a plain hop may have been read there. Such a key must block turning cross-user
features on until it is replaced. The broker records the mark only from the node's report of its own hop. Put a TLS
proxy in front of a broker that listens in plain HTTP on a private address. A node then reports HTTPS, and its key is
marked `https`, though it crossed the plain hop from the proxy to the broker.

Later, the owner gives the broker a certificate and turns cross-user features on. The enable command passes for that
key, which may have been read on the old plain hop.

## Cause

`recordRegistrationLocked` at `internal/broker/broker.go:602` calls `noteScheme(d, hash, req.HTTPS)`. `noteScheme` at
`internal/broker/broker.go:640` reads only the node's `HTTPS` field. It never consults the broker's own listener.

## Repro

1. Run a broker in plain HTTP on a private address, behind a TLS proxy.
2. Register a node through the proxy. Its key is marked `https`.
3. Give the broker a certificate, restart it, and turn cross-user features on.

Expected: the enable command refuses the key until it is replaced. By the trace, it passes.

## Fix

This is a design call. One option is to mark a key `http` at registration when the broker's own listener is neither
loopback nor serving TLS, whatever the node reports.

As of 2026-12-23, the Kubernetes base makes this setup the default one. The broker listens in plain HTTP on `0.0.0.0`
with `--insecure`, and a TLS ingress sits in front of it. The enable command refuses to run on that listener, so the
failure needs a later move to a certificate. `docs/operations/kubernetes.md` says to replace those keys by hand.
