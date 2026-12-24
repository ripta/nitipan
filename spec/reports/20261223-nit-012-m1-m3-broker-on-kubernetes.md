# NIT-012 M1-M3: run the broker on Kubernetes
<!-- session-report owner: 0cc70222-ad84-41a4-b924-302e648ecd21 -->

Date: 2026-12-23. Trigger: a `/work-queue` run over the queue row `NIT-012 M1-M3`. The proposal is
`spec/proposals/NIT-012-broker-on-kubernetes.md`. All checks run on the development machine, a macOS checkout of
nitipan on branch `develop`. Nothing Linux runs there, and the run never pushes, so no Cloud Build run and no cluster
is observed.

## Summary

The run is in progress. M1 has landed: the broker's store volume check works on Linux, the broker accepts a config
file that root owns, `nitipan broker --insecure` lets it listen on a public or wildcard address without TLS, and
`GET /healthz` answers 200 without a key. M2 has landed: a Dockerfile, and a `cloudbuild.yaml` that runs `make ci`,
builds the image, start-tests it, and pushes it from the main trigger only. M3 is next.

No Linux code and no image has ever run. The `statfs` call is only cross-compiled on the development machine. No
image was built, and Docker never read the Dockerfile. Both first run on Cloud Build under M4. See "M1" and "M2".

Before the first build on `main`, a private Artifact Registry repository must exist, and the main trigger's account
needs the writer role on it. Without it, that build passes every test and fails at the push. See "M2".

## Run state

Base commit for the run and for the row: the snip commit `8< --- snip ---` that follows "spec: close the
unapproved-host run report".

| Milestone | Run status |
|-----------|------------|
| NIT-012 M1: Broker changes | DONE |
| NIT-012 M2: Container image | DONE |
| NIT-012 M3: Kustomize base and docs | IN PROGRESS |

No row is held or blocked. The row runs serially in the main checkout. Specs live in the code repo, so each proposal
edit rides its milestone's commit.

## Check scope

The project has no suite map, so every suite counts as reached. Every milestone runs `make ci`: `fmt-check`, `lint`,
`vet-linux`, `test` with `-race`, and `build`. From M2 on, `ci` also runs `lint-linux`. Each also runs `proposals.py check` and `proposals.py freeze`. M2 adds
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

## M2: Container image

Commits, in order:

- "Makefile: lint the Linux build in ci"
- "build: add the broker image and build it on Cloud Build"

### What landed

- **Dockerfile.** Two stages. The build stage runs `make build` with cgo on in `golang:1.27-trixie`. The runtime stage
  is `debian:trixie-slim` with CA certificates and no git. The broker runs as uid and gid 10001, with a passwd entry
  and a home whose `.config/nitipan` it owns. Two `ARG` lines carry the numbers, for M3's test to read.
- **`.dockerignore`.** An allowlist: `cmd/`, `internal/`, `plugins/`, `go.mod`, `go.sum`, and the `Makefile`.
- **`cloudbuild.yaml`.** Five steps: `make ci`, the image build, an image check, a start test, and a push.
  - The start test puts the store on a Docker volume and copies the config in so that root owns it, as a mounted
    Secret would. It waits for `/healthz`, stops the broker, and requires exit 0. It prints the volume's filesystem
    type.
  - The push runs only when the branch is `main`, `$_PR_NUMBER` is empty, and the trigger is `nitipan-main`.
  - The image goes to `${_AR_LOCATION}-docker.pkg.dev/$PROJECT_ID/${_AR_REPOSITORY}/nitipan`, tagged with the full
    commit SHA. No project name is committed.
- **Published artifact.** One pair: the container image, to the build project's Artifact Registry repository. Its
  visibility is private, because the user ruled that the image repository is never public. The build config sets no
  visibility. The repository's IAM does.

### Checks

- `make ci`: pass on the final tree, with `lint-linux` in it. The test packages were cached. The last fresh full run
  took 221 s, and `internal/node` ran fresh on the final code in 34 s.
- `make lint-linux LINUX_ARCH=arm64`: 0 issues.
- `validate-cloudbuild.py --strict cloudbuild.yaml`: clean.
- `proposals.py check` and `proposals.py freeze`: both print `[]`.
- Reach check by a fresh `design-critic`: it finds a reach, into security and access boundaries. The Dockerfile
  supplies the ownership the broker's config check depends on, and the push step decides which builds publish. That
  takes the full suite, which the milestone already ran.
- What widened: `Makefile`, `bin/golangci-lint`, and `internal/node/files.go` joined the changed files. The scope was
  already the full suite.
- Never run: the image build, the build config, and every step script against real Docker. The step scripts ran
  against a stand-in `docker` function, which showed that a failed probe, a non-zero exit, a config root does not
  own, and a named or zero image user each fail their step. The allowlisted files alone built with
  `make build VERSION=abc123`, and `--version` printed `abc123`.

### Best guesses

- **uid and gid 10001.** If wrong, two `ARG` lines and the base change together.
- **Repository `nitipan` in `us-central1`**, as substitutions a trigger can override.
- **A third push condition, the trigger's name.** `$_PR_NUMBER` is unconfirmed on this trigger type, so a pull request
  from a head branch named `main` might otherwise push. Renaming the trigger stops the push. If wrong, the condition
  comes out.
- **`timeout: 1800s`.** Nothing was measured on Cloud Build. Recompute it after the first successful build.
- **`make ci` runs as root in the CI step**, where five `internal/cli` tests skip. They still run locally.
- **`lint-linux` joins `ci`.** The approved plan did not name it. It keeps a Linux-only lint failure visible on the
  development machine. On Cloud Build it repeats `lint` with cgo off.

### Bugs found

- `make lint` failed on Linux, on a conversion that macOS needs and Linux reports as unnecessary. M2 is what first runs
  lint there. Fixed in "Makefile: lint the Linux build in ci". It failed before the fix and passes after, for amd64
  and arm64.
- `bin/golangci-lint` could not install with `GOOS` set and an empty cache: "cannot install cross-compiled binaries
  when GOBIN is set". Fixed in the same commit, and shown from an empty cache.
- The same install line is in the coding standards plugin's wrapper template. No guardian session for that repo was
  listed, so it goes to the user in the final report.

### Review findings

| Finding | Disposition |
|---------|-------------|
| `make lint` fails on Linux, so the first Cloud Build step fails | Fixed, with a `lint-linux` target in `ci` |
| As built did not say the Artifact Registry repository must be created | Fixed: listed as a chore |
| A Dockerfile comment overstated which config directory the broker checks | Fixed |
| A `cloudbuild.yaml` comment said only `nitipan-main` ever pushes | Fixed: it now claims that only for the committed config |

`adr-impact` found no conflict, deviation, or uncovered decision. It noted that a pull request build runs its own copy
of the build config, so the push guard binds only the committed file. The user withdrew the trigger-account rules on
2026-12-21, so the run adds no mechanism.

### Left open, until M4's first build

- Whether `make ci` passes on Linux as root, and whether `internal/cli` fits `go test`'s 10-minute package limit
  there.
- The Docker volume's filesystem type on a Cloud Build worker.
- That `docker cp` leaves the config owned by root, `$_PR_NUMBER` on the main trigger, and the probe image's flags.
- The bug file `20261220-cloud-build-skips-make-ci` stays open until one Cloud Build run confirms it.

### Lookahead

A `Plan` agent planned M3 while M2 was in review. It wrote nothing. Its plan goes to the M3 implementer.

## Status

M1 and M2 are committed. M3 is in progress. Nothing was pushed.
