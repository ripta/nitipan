# A crash during an atomic write leaves a temp file in the state root

**Status:** open

## Observed

A crash between the temp-file write and the rename of an atomic write in the state directory's root leaves a
`.tmp-<name>-*` file there. Nothing removes it. The file is inert, and each crash can add one.

## Cause

`sweepTemp` in `internal/state/store.go` sweeps only the state directory's subdirectories. Two writers put a temp file
in the root through `atomicfile.Write`:

- the pairing-window write in `internal/node/waiting.go`
- the rootset cache write in `internal/rootset/rootset.go`, when its cache path is in the root

The older node files, `node-key` and `cross-user-enabled`, are written directly with `O_EXCL` and use no temp file.

## Repro

Traced from the code on 2026-12-23, during a review of NIT-011's pairing window. Not run.

1. Kill `nitipan node pair` after it writes its temp file and before the rename.

Expected: a later run removes the leftover. Actual: the temp file stays in the state root.

## Fix

Sweep the root's own temp files too, with the same age rule `sweepTemp` applies to the subdirectories.
