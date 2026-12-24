# NIT-012 M1-M3: run the broker on Kubernetes
<!-- session-report owner: 0cc70222-ad84-41a4-b924-302e648ecd21 -->

Date: 2026-12-23. Trigger: a `/work-queue` run over the queue row `NIT-012 M1-M3`. The proposal is
`spec/proposals/NIT-012-broker-on-kubernetes.md`. All checks run on the development machine, a macOS checkout of
nitipan on branch `develop`. Nothing Linux runs there, and the run never pushes, so no Cloud Build run and no cluster
is observed.

## Summary

The run is in progress. M1 has landed: the broker's store volume check works on Linux, the broker accepts a config
file that root owns, `nitipan broker --insecure` lets it listen on a public or wildcard address without TLS, and
`GET /healthz` answers 200 without a key. M2 is next.

The Linux `statfs` call has never run. It is only cross-compiled on the development machine, and first runs on Cloud
Build under M4. See "M1" below.

## Run state

Base commit for the run and for the row: the snip commit `8< --- snip ---` that follows "spec: close the
unapproved-host run report".

| Milestone | Run status |
|-----------|------------|
| NIT-012 M1: Broker changes | DONE |
| NIT-012 M2: Container image | IN PROGRESS |
| NIT-012 M3: Kustomize base and docs | QUEUED |

No row is held or blocked. The row runs serially in the main checkout. Specs live in the code repo, so each proposal
edit rides its milestone's commit.

## Check scope

The project has no suite map, so every suite counts as reached. Every milestone runs `make ci`: `fmt-check`, `lint`,
`vet-linux`, `test` with `-race`, and `build`. Each also runs `proposals.py check` and `proposals.py freeze`. M2 adds
the coding standards plugin's `validate-cloudbuild.py`. M3 adds the new render target. The `live-*` targets are not
run. The Makefile has no `clean-oversized` target.

## Run-level best guesses

- **Checks only the user can run move to a new M4.** The ambiguity: M1, M2, and M3 each make a Cloud Build run or a
  cluster observation a condition of `DONE`, and the run can produce neither. The choice: M1 amends the proposal to add
  "M4: Live checks", which takes those checks with their wording unchanged. The queue row becomes `NIT-012 M1-M4`. It
  rests on `runs.md` "Dependencies and Holds in a Run" in the coding standards. If the guess is wrong, the checks move
  back, and M1 to M3 are not `DONE` until a build and a cluster pass them.
- **ext2, ext3, and ext4 are one family.** They share one magic number, so `statfs` cannot tell them apart. The check
  admits all three and names the family.
- **Root may own the broker's config file, not its directory.** The proposal says "a root-owned config file".
- **The image's uid and gid are 10001.** Nothing in the proposal names a number.
- **The base lives at `deploy/kustomize/base`, and `kustomize` is a new pinned tool wrapper in `bin/`.**

## M1: Broker changes

Commits, in order:

- "spec: file the store the broker writes before it refuses its directory"
- "broker: open a store on Linux and listen behind an ingress"

### What landed

- **Volume check.** On Linux, the check reads the filesystem type with `statfs` and looks it up in a table. The table
  and its verdict are a pure function that builds on every platform. It allows the ext family, XFS, and Btrfs, and
  refuses NFS, CephFS, overlay, tmpfs, and every unknown type. A refusal names the type, or its number.
- **Config owner.** The broker accepts a config file owned by its own user or by root. The node still refuses a
  root-owned file. Both still refuse group or other write access. The tests substitute the owner lookup.
- **`--insecure`.** The flag skips only the refusal of a public or wildcard address without a certificate. A malformed
  address is still refused. The refusal's text now names the flag. The broker logs one warning at start.
- **`/healthz`.** `GET /healthz` answers 200 with an empty body and no authentication.
- **Proposal.** M4 "Live checks" was added, and the queue row is `NIT-012 M1-M4`.

### Checks

- `make ci`: pass, on the final tree after the review fixes. Scope: the full suite, as planned. Nothing widened.
- `proposals.py check` and `proposals.py freeze`: both print `[]`.
- Reach check by a fresh `design-critic`: it finds a reach, into security, access boundaries, and persisted data. That
  takes the full suite with tests, which the milestone already ran.
- Package times under `-race`: `internal/cli` 210 s, `internal/e2e/githook` 117 s, `internal/e2e/push` 113 s,
  `internal/broker` 49 s.
- Red first: the root-owned-file case failed with "owned by user 0, not 1000", `GET /healthz` returned 404, and the
  warning's TLS row failed on the old wording.

### Best guesses

- **ext2 and ext3 are admitted beside ext4.** Recorded as a `**Correctness fix:**` line. If wrong, nothing can change:
  `statfs` cannot tell them apart.
- **Root may own the config file only.** If wrong, the directory's allowed owners gain root.
- **The warning fires whenever the flag is set.** Its second sentence depends on whether the broker serves TLS itself.
  If wrong, the warning becomes conditional on there being no certificate.
- **`--insecure` reaches the listener through the broker's config, not a new `Serve` parameter.** Only `Serve` reads it.
- **M4 carries `**Live after:** NIT-012 M3 deployed`.** A later run then asks whether the deploy is live before it
  takes M4. If wrong, the line comes out and M4 reads as buildable.

### Bugs found

- The broker writes its store, and migrates an old one, before it refuses the store's directory. Filed as
  `spec/bugs/20261223-broker-writes-store-before-refusing-its-directory.md`. It was traced, not run. A 1.x store
  restored to the root of a volume would be rewritten to 2.0 before the refusal. Checking earlier is a design call.

### Review findings

| Finding | Disposition |
|---------|-------------|
| `docs/reference/cli.md` did not mention `--insecure` | Fixed |
| M4 had no `**Live after:**` line | Fixed |
| The volume-root residual had no bug file | Fixed: filed, and As built links it |
| The Linux temp-directory test computed its expected value with the code under test | Fixed: it reads `/proc/self/mountinfo` |
| The warning claimed credentials cross in the clear when the broker serves TLS | Fixed |
| No test caught `runBroker` dropping the flag | Fixed: a new row fails when the flag is dropped |
| M2's new checks dropped what the start test asserts | Fixed: M2 names `/healthz`, `SIGTERM`, and the volume type |
| A serve test binds `0.0.0.0:0` and may raise the macOS firewall prompt | Left: unverified, and the firewall is off here |
| `docs/operations/broker.md` does not state the Linux filesystem rule | Deferred to M3's docs |

`adr-impact` found no conflict, deviation, or uncovered decision. No ADR candidate.

### Left open

- The new `runBroker` row skips when the real volume check refuses the temp directory. On a Cloud Build container with
  an overlay temp directory, that row verifies nothing.
- The Linux `statfs` path and the `/proc/self/mountinfo` test never ran. `make vet-linux` compiles both.

### Lookahead

A `Plan` agent planned M2 while M1 was in review. It wrote nothing. Its plan goes to the M2 implementer.

## Status

M1 is committed. M2 is in progress. Nothing was pushed.
