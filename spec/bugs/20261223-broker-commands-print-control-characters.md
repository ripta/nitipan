# Broker-host commands print untrusted text with control characters intact

**Status:** open

## Observed

`nitipan broker pending`, `bindings`, and `admissions` print text that came from outside the broker host, with its
control characters intact. A value that carries terminal escape sequences can clear the owner's screen, or rewrite
what the owner sees before they approve or admit.

## Cause

`internal/cli/broker_admin.go` prints these values with `%s`:

- a node's host and user, in `pending` and `bindings`. They come from a registration, which needs no login. The
  broker checks only their length.
- a person's email, issuer, and sub, in `runBrokerAdmissions`. They come from the identity provider.

## Repro

Traced from the code on 2026-12-23, while bounding the sign-in page for NIT-011. Not run.

1. Register a node whose host contains `\u001b[2J`.
2. Run `nitipan broker pending` on the broker host.

Expected: the escape sequence is shown as text. Actual: the terminal receives it.

## Fix

These are design calls:

- Quote or escape a value only when it holds a non-printable character, with a note beside it. Normal output is
  unchanged. An escaped sub cannot be pasted into `admit` as shown.
- Replace those characters. The owner then sees a value that differs from the stored one.
- Refuse them at the source, in registration and in a pending admission. Stored rows still need an output rule, and
  the broker then refuses some nodes and sign-ins.
