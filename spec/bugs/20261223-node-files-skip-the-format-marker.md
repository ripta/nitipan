# The node's own files skip the state directory's format marker

**Status:** open

## Observed

ADR-04 says "The state directory carries a `format` marker naming the minimum writer version. A binary below it
refuses every write and still reads". The node's own files in the state directory are written without that check. An
older binary would still write them into a directory whose marker names a newer minimum.

## Cause

`writable()` in `internal/state/format.go` enforces the marker for writes that go through `state.Locked`.
`FormatErrAt` enforces it for the lockless Codex end mark in `internal/session/codexhook.go`. The node files in
`internal/node/files.go` use neither: `node.lock`, `node-key`, and `cross-user-enabled`. The pairing-window file in
`internal/node/waiting.go` follows them.

## Repro

Traced from the code on 2026-12-23, by the ADR check on NIT-011's pairing window. Not run. It is not confirmed that
the ADR means these files. They are not lease records, tombstones, or session files, which are what the ADR's
envelope governs.

## Fix

This is a design call:

- Check the marker before each node-file write, so the code does what the ADR's "every write" says.
- Amend ADR-04 to say the marker governs records, tombstones, and session files, and not the node's own files.
