# The lint wrapper's cache follows the working directory

**Status:** open

## Observed

`bin/golangci-lint` installs the linter under `./.cache`, relative to the directory it is run from. Run from a
subdirectory, it creates a second `.cache` there and installs the linter again. That directory is not ignored below the
repo root, so it shows as untracked.

`make lint` runs from the repo root, so the Makefile never triggers it.

## Cause

Line 11 of `bin/golangci-lint` sets `CACHE_DIR="./.cache/${GO_VERSION}"`. `bin/kustomize` resolves the same directory
from the script's own path, with `$(cd "$(dirname "$0")/.." && pwd)/.cache`.

## Repro

Read from the script on 2026-12-23, in the review of the Linux lint target. Not run.

1. `cd internal/broker`
2. `../../bin/golangci-lint version`

Expected: the wrapper uses the repo's `.cache`. Actual, by the script: it creates `internal/broker/.cache`.

## Fix

Resolve the cache from the script's own path, as `bin/kustomize` does. No design call.
