# Cloud Build runs go vet and go test instead of make ci

**Status:** open

## Observed

The Makefile's `ci` target says it runs "exactly what CI runs". Cloud Build does not run it. Cloud Build runs only
`go vet ./...` and `go test ./...`. So a change that fails `make lint`, `make fmt-check`, or `make build` can pass CI.
The tests also run without the race detector there.

## Cause

`cloudbuild.yaml` runs its commands inline. Its header says: "Commands are inline because the repo has no Makefile yet.
Move them to `make ci` once it does." The Makefile now exists, and `Makefile:124` defines
`ci: fmt-check lint vet-linux test build`. The move never happened.

## Repro

1. Read `cloudbuild.yaml`. Its one step runs `go vet ./...` and `go test ./...`.
2. Read the `ci` target in the Makefile. It runs `fmt-check`, `lint`, `vet-linux`, `test` with `-race`, and `build`.

Expected: Cloud Build runs `make ci`. Actual: it runs a subset of it.

## Fix

Make the Cloud Build step run `make ci`, and drop the stale header line. The step's image must have what the targets
need: the `bin/` tool wrappers must be able to download golangci-lint there, and `-race` needs cgo and a C compiler.
Confirm one run on Cloud Build before closing.

NIT-012 M2 adds an image build to the same file. NIT-012 M4's check that "Cloud Build passes" assumes that Cloud Build
runs `make ci`.

As of 2026-12-23, `cloudbuild.yaml` runs `make ci` in `golang:1.27-trixie`, as root, and the stale header lines are gone. Five
`internal/cli` tests skip there, since root ignores file and directory modes. No build has run it yet. The confirming run
is NIT-012 M4's "Cloud Build passes".
