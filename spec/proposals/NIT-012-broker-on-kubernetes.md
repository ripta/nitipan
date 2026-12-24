# NIT-012: Run the broker on Kubernetes

**Status:** accepted
**Created:** 2026-12-20
**Updated:** 2026-12-23

## Dependencies

- None.

## Impacts

- NIT-004 — "An --insecure flag allows any listen address" adds an exception to its refusal of a public or wildcard
  address without TLS
- NIT-004 — "The Linux volume check allows known local filesystems" changes its volume rule. Its M1 built a check off
  macOS that always fails
- NIT-004 — "The broker accepts a root-owned config file" changes its config rule. NIT-004 reads `broker.json` like the
  node config, which refuses a file another user owns

## Summary

Ship a container image and a Kustomize base that run the nitipan broker on Kubernetes. The broker needs four small
changes: a store volume check that works on Linux, a config file that root may own, an `--insecure` flag that lets it
listen on `0.0.0.0` without TLS, and a health route.

## Motivation

The broker is documented only as a macOS LaunchAgent. There is no Dockerfile and there are no manifests.

A container would not work today either. The broker checks that its store is on a local volume before it opens it. Off
macOS, that check always fails, so the broker never starts.

The CLI and the node are out of scope. They run beside agent sessions.

## Design Decisions (Settled)

### The repo ships a Dockerfile and a Kustomize base

The base holds a StatefulSet, a volume claim, a Service, and the config. A deployment patches in its own host name,
storage class, and ingress.

**Decided by:** user, 2026-12-20

### TLS ends at a separate component

An ingress controller, or something like it, terminates TLS. The broker serves plain HTTP
behind it. The broker already supports this for leases and for one user's own mail.

**Decided by:** user, 2026-12-20

### The Linux volume check allows known local filesystems

The check reads the filesystem type with `statfs`. It allows ext4, XFS, and Btrfs, and refuses everything else. A block
volume such as EBS or GCE Persistent Disk shows up as one of these. NFS, EFS, and CephFS do not. The container's own
overlay filesystem and tmpfs are refused too, since both lose the store with the pod.

**Decided by:** new-proposal, 2026-12-20
**Correctness fix:** the check admits the whole ext family, which is ext2, ext3, and ext4. The three report one magic
number, `0xef53`, so `statfs` cannot admit ext4 and refuse the other two. Evidence: the `EXT2_SUPER_MAGIC`,
`EXT3_SUPER_MAGIC`, and `EXT4_SUPER_MAGIC` constants in `golang.org/x/sys`. Applied by the work-queue run, 2026-12-23.

### One replica with a persistent volume

The store is one JSON file under an exclusive lock, so only one broker can run. A StatefulSet with one replica stops the
old pod before it starts the new one. Live leases already survive a broker restart.

The claim comes from `volumeClaimTemplates`, so deleting the StatefulSet leaves the store in place. `store` is one
directory below the mount, such as `/data/nitipan/broker.json`. The broker creates that directory itself. It refuses the
root of the volume, which belongs to root. `fsGroup` lets the broker write there.

The base sets `fsGroupChangePolicy: OnRootMismatch`. Without it, Kubernetes can loosen the store directory's mode on a
remount, and the broker refuses a directory open to its group.

**Decided by:** new-proposal, 2026-12-20

### The broker accepts a root-owned config file

The broker refuses a config file that another user owns, and a mounted Secret belongs to root. The broker now accepts
root as an owner too. Root can already read and change anything the broker can, so this gives nothing away. The rule
against group or other write access stays.

The base mounts the config as a single file, so its directory comes from the image and belongs to the broker's user. The
config sets `store` explicitly, because the default path is a macOS one.

**Decided by:** new-proposal, 2026-12-20

### An --insecure flag allows any listen address

The broker refuses a public or wildcard address when it has no certificate. It cannot tell that an ingress terminates
TLS in front of it. `nitipan broker --insecure` skips that refusal and logs a warning at start. Without the flag, the
refusal stays, and its error names the flag.

The base passes `--insecure` and sets `"listen": "0.0.0.0:8443"`. The flag changes only the listen rule. Cross-user
features still refuse to turn on with that listener.

**Decided by:** user, 2026-12-20

### A health route answers 200

`GET /healthz` answers 200 with no authentication and no detail. The pod's probes use it. Some ingresses, such as GKE's
built-in one, send traffic only to a backend that answers an HTTP health check. The broker has no route today that
would pass one.

**Decided by:** new-proposal, 2026-12-20

### Admin commands run through kubectl exec

`kubectl exec` into the pod is access to the broker host. ADR-08's existing rule applies unchanged: no agent session may
have it. The docs say that no agent session may read the kubeconfig that can exec into this pod.

**Decided by:** new-proposal, 2026-12-20

### Cross-user features are unchanged

This proposal adds nothing for them. Turning them on still takes a certificate on the broker and an ingress that
re-encrypts.

A store that is moved keeps its behavior. Moving the whole store is how a user keeps what they had, so the broker
behaves with it as it did before, cross-user setting included.

**Decided by:** user, 2026-12-21

### Cloud Build builds and tests the image

Nothing Linux runs on the development machine. Cloud Build builds the image and starts the broker in it.

The image has a numeric user with a passwd entry. Kubernetes cannot tell that a named user is not root, and the broker
finds its config through the user database.

**Decided by:** new-proposal, 2026-12-20

### Cloud Build pushes the image to Artifact Registry

The `nitipan-main` build pushes the image to Artifact Registry in its own project, tagged with the commit. Pull request
builds do not push. The base names a neutral image, and each deployment sets the registry path and tag with Kustomize
`images:`.

**Decided by:** proposal-reviewer (autonomous), 2026-12-21

### The image repository is never public

The cluster's pull identity gets the reader role on the repository. Nobody else can pull the image.

**Decided by:** user, 2026-12-21

## Design Decisions (Open)

None.

## Risks

- **A public ingress exposes open registration** — likelihood: low, impact: medium. Any host that reaches the broker can
  register a node and start a sign-in. NIT-011 bounds what an unapproved host can store and how often it may write, but
  it does not keep that host out. Amended 2026-12-23; see Decision Log.
  Mitigation: the docs say to keep the ingress on a private network.
- **Someone passes `--insecure` with no TLS in front** — likelihood: low, impact: medium. Node credentials then cross
  the network in the clear.
  Mitigation: the flag is off by default, its name says what it does, and the broker logs a warning at start.
- **Any pod in the cluster reaches the broker over plain HTTP** — likelihood: low, impact: medium. The Service listens
  on every pod address without TLS, so a pod in another namespace reaches open registration and node traffic past any
  ingress allowlist.
  Mitigation: the docs say to admit only the ingress controller to the broker's pods with a NetworkPolicy.
- **The rate limits behind an ingress depend on `trusted_proxies`** — likelihood: medium, impact: low. NIT-011 added the
  broker setting so that its rate limits see each node's address behind an ingress. When the list misses a hop, every
  node behind this ingress shares one allowance. Amended 2026-12-23; see Decision Log.
  Accepted: the docs' advice to keep the ingress on a private network stands on its own. The Kubernetes docs say to set
  `trusted_proxies` to every hop.
- **An upgrade cannot be rolled back without a backup** — likelihood: medium, impact: medium. A newer broker stamps the
  store with its own version as it opens it, and an older broker refuses that store. This is a one-way door on every
  upgrade that changes the store's version.
  Mitigation: the upgrade docs take a backup before each upgrade, and M4 checks a restore on the user's cluster.

## Milestones

### M1: Broker changes

**Status:** DONE

Amended 2026-12-23; see Decision Log.

- The broker opens a store on ext4, XFS, or Btrfs on Linux
- The broker refuses a store on NFS, CephFS, overlay, tmpfs, or an unknown type, and the error names the type
- The macOS check behaves as before
- `make ci` passes
- The broker loads a config file that root owns, and still refuses one that a third user owns
- The node's config rules are unchanged: it still refuses a config file that root owns
- With `--insecure`, the broker starts on `0.0.0.0` without TLS and logs a warning
- Without it, the broker still refuses that address, and the error names the flag
- Cross-user features still refuse to turn on there
- `GET /healthz` answers 200 without a key

**As built:**

- Nothing Linux runs on the development machine. The verdict on each filesystem type is tested on macOS. The `statfs`
  call that feeds it is only cross-compiled, and first runs under M4.
- ext2 and ext3 are admitted beside ext4. See Decision Log.
- The root owner is proven through a substituted owner lookup, since no test can create a root-owned file.
- Root may own the broker's config file only, not its directory.
- The `--insecure` warning is logged whenever the flag is set, with or without a certificate.
- The late refusal of a store at the root of a volume is filed as
  [a bug](../bugs/20261223-broker-writes-store-before-refusing-its-directory.md).
- The Cloud Build check moved to M4. See Decision Log.

### M2: Container image

**Status:** DONE

Amended 2026-12-23; see Decision Log.

- The Dockerfile builds the broker with a non-root numeric user that has a passwd entry
- The build config runs `make ci`, builds the image, starts the broker in it with its store on a mounted volume, and
  pushes only on main
- The build config's start test waits for `/healthz`, sends `SIGTERM` and expects a clean exit, and prints the mounted
  volume's filesystem type
- The build config passes the plugin's `validate-cloudbuild.py`

**As built:**

- No image was built and no build ran. The Dockerfile has never been read by Docker. The build config is validated, and
  its shell scripts are only syntax-checked and run against a stand-in for the Docker client.
- `make ci` would have failed on Linux at its lint step, on a conversion that only macOS needs. That is fixed, and
  `make ci` now lints the Linux build too.
- Before the first build on main, the user creates a private Docker repository in Artifact Registry, with the name and
  location that the build config's substitutions default to, and gives the main trigger's account the writer role on it.
  A push does not create a repository, so that build would pass every test and then fail to push. This is where "The
  image repository is never public" takes effect.
- The image's user and group are 10001. See Decision Log.
- Only the `nitipan-main` trigger pushes, and the push records no digest in the build result. See Decision Log.
- The build config runs only from a trigger. See Decision Log.
- M4's first build is the first test of each of these:
  - a worker is fast enough for `internal/cli` to fit `go test`'s 10-minute package limit, and for the whole build to fit
    its timeout
  - `make ci` passes on Linux, as root. The tests have never run there
  - a Docker volume on a worker is on ext4, XFS, or Btrfs
  - `docker cp` leaves the config owned by root. The start test fails the build otherwise
  - `$_PR_NUMBER` is empty on a `nitipan-main` build
  - the `curl` builder image takes the probe's flags and reaches the broker over its network

### M3: Kustomize base and docs

**Status:** DONE

Amended 2026-12-23; see Decision Log.

- The base renders with `kustomize build`, and names no registry path or project
- The base's `runAsUser` and `fsGroup` match the uid and gid of the image's passwd entry
- The docs say how a deployment sets its image, and how its cluster's pull identity gets the reader role
- `docs/operations/` covers deploying, upgrading, and backing up the broker on Kubernetes. That includes rolling
  back an image that never became ready, which takes deleting the stuck pod
- The upgrade docs take a backup of the store before each upgrade. A newer broker can rewrite the store at a version
  the older one refuses, so a rollback past that point restores the backup
- The docs say how to recover when the broker refuses a store directory that is open to its group
- The NetworkPolicy docs say the policy takes effect only on a cluster that enforces NetworkPolicy
- When the broker has NIT-011's `trusted_proxies` setting, the Kubernetes docs set it to every proxy hop in front of the
  broker, such as both the front end and the load balancer of GKE's HTTP(S) load balancer. A missing hop counts every
  node as one source

**As built:**

- The base is at `deploy/kustomize/base`, and the Kubernetes guide is `docs/operations/kubernetes.md`. `make render`
  builds the base with Kustomize v5.8.3, and `make ci` runs it.
- A Go test holds the base to the Dockerfile's uid and gid, to a neutral image name, and to a config the broker loads.
- No manifest or command in the guide has run against a cluster. The guide says so.
- The first drafts of the guide's overlay examples built with Kustomize. The internal load balancer's ingress and the
  Service annotations were written after that, and have not been built. Nothing checks any example against the
  Kubernetes or GKE schemas.
- M4 is the first test of these assumptions:
  - the config Secret's mode 0440 is readable by the broker, because `fsGroup` gives a Secret's files that group
  - the single-file mount leaves the config directory owned by the broker's user
  - GKE's HTTP(S) load balancer passes the node's stream once the backend service timeout is raised
  - the `gce-internal` class annotation creates the internal load balancer
  - the NEG annotation gives the ClusterIP Service container-native load balancing
  - the proxies connect from the proxy-only subnet, and the health checks from `35.191.0.0/16`
  - Cloud Build's `make ci` step can install Kustomize and render inside the guessed 1800 s timeout
- The `trusted_proxies` check applied, since NIT-011 is implemented.
- The base's location, its test, the Kustomize version, and the Secret's shape are best guesses. See Decision Log.
- The base widens [the listener bug](../bugs/20261220-cross-user-listener-unchecked-at-start.md), since its `--insecure`
  wildcard listener lets a moved store run cross-user features over the plain hop from the ingress.
- The base widens [the key scheme bug](../bugs/20261221-key-scheme-ignores-broker-listener.md), since it makes a TLS
  proxy in front of a plain-HTTP broker the default setup.

### M4: Live checks

**Status:** NOT STARTED
**Live after:** NIT-012 M3 deployed

The checks that need a Cloud Build run or the user's cluster.

- Cloud Build passes, including on a container whose temp directory is an overlay filesystem
- Cloud Build builds the image, and the broker in it runs as a non-root numeric user
- In Cloud Build, the broker starts in the image with its store on a mounted volume, answers `/healthz`, and exits
  cleanly on `SIGTERM`. That volume reports ext4, XFS, or Btrfs
- A build on main pushes the image to Artifact Registry, tagged with the commit, and a pull request build does not
- `nitipan --version` in the image prints the commit
- A moved store behaves in the cluster as it did before
- On the user's cluster, a node registers through the ingress, and `nitipan broker approve` works through `kubectl exec`
- On the user's cluster, a lease survives deleting the pod
- On the user's cluster, a node's stream stays connected through the ingress, or the docs name the timeout to raise
- On the user's cluster, a store restored from a backup into the claim, with the StatefulSet scaled to zero, opens in
  the next pod

## Decision Log

- 2026-12-20: Drafted. The user chose the broker as the only scope, TLS at a separate component, and a Dockerfile with a
  Kustomize base.
- 2026-12-20: (new-proposal) The remaining settled decisions were chosen while drafting, without asking. Each took the
  option that changes the broker least.
- 2026-12-20: (new-proposal) Dropped an init container that copied the config, changed its owner, and filled in the pod's
  IP. The user questioned its complexity. Two small broker changes replace it.
- 2026-12-20: (new-proposal) Dropped the `--listen` flag that carried the pod's IP. The user rejected it. The broker warns
  about a public or wildcard address without TLS instead of refusing it.
- 2026-12-20: The user chose an `--insecure` flag over a warning for everyone. The refusal stays the default.
- 2026-12-20: (new-proposal, addition) A critique pass found no defect in the overall design. `GET /healthz` replaces TCP
  probes, since some ingresses need an HTTP health check. The store path, the claim, the user ID, and the kubeconfig
  rule are now stated.
- 2026-12-20: Review start: 3 milestones, 10 settled decisions, 2 risks, no `**Live after:**` lines or row gates; out
  of scope: the CLI and the node, and any change to cross-user features. The user asked for an autonomous review of the
  open question on where the image is published. Baseline commit: "spec: fix the Kubernetes broker proposal after a
  critique pass".
- 2026-12-21: (autonomous, addition) The image goes to Artifact Registry, pushed by the main trigger, under immutable
  commit tags. The tested digest is the pushed digest, the pull request trigger's account cannot write, and the base
  names a neutral image. Converged in 1 pass. The addition is public read on the repository for a cluster outside the
  project, which lets anyone pull the image.
- 2026-12-21: (autonomous) Reopened "Admin commands run through kubectl exec". Its rule named only the kubeconfig. A GKE
  kubeconfig holds no secret, and a new pod that mounts the claim, or a write to the config Secret, gives the same
  authority as exec. The rule now names every route to running code as the broker's uid, and M2 checks the pull request
  trigger's account against them. Converged in 1 pass.
- 2026-12-21: (autonomous, addition) Reopened "Cross-user features are unchanged", which was false for a store moved
  with the features on. The broker refuses to start in that case, and marks a key by its own listener. This narrows the
  statement that the proposal adds nothing for cross-user features. It brings in a start-time check and a change to how
  key schemes are recorded, and fixes two open bugs. Converged in 1 pass.
- 2026-12-21: (autonomous) Re-check: the broker-host rule stopped at the broker's namespace, but a privileged or
  hostPath pod in any namespace, or `nodes/proxy`, reaches the claim. The rule now treats the whole cluster as the
  broker host and lists routes as examples. M2's check covers the pull request account cluster-wide, and its Artifact
  Registry write role.
- 2026-12-21: (autonomous, addition) Third pass: publishing to the image repository is a route too, since an image
  pushed under a commit's tag first is the one a deployment by tag would run. The rule is lifted to any power over the
  broker's code, config, or storage, wherever granted. Deployments pin the digest from the main build's record. The
  addition is the requirement that agents needing cloud access get a separate project. A closing re-check follows.
- 2026-12-21: (autonomous) Closing re-check converged. It routed two M2 checks on who writes the digest record and
  which builds the lookup reads.
- 2026-12-21: (autonomous) Risk review added three risks: an upgrade cannot be rolled back without a backup (mitigated),
  the operator's own cloud credentials are a broker-host route (mitigated in the docs; no code enforces it), and anyone
  can pull the image (accepted). No risk is rated high likelihood and high impact.
- 2026-12-21: (autonomous) Growth stop: the rule that cross-user features never run behind a plain hop added a start
  refusal and key marking, and the next pass found that the refusal needs a way out that does not exist yet. No more
  cases were added for it. The question goes to the review gate. Dropped a finding about an empty `listen`, since the
  config loader refuses a config with none.
- 2026-12-21: The user pointed out the image location was never an open question: a Cloud Build image goes to
  Artifact Registry. The decision is cut to that, and the tag, digest, and trigger-account rules the review added are
  withdrawn.
- 2026-12-21: Review gate: the user kept "Cross-user features are unchanged" and ruled that a moved store keeps its
  behavior, so the start refusal and key marking are withdrawn. The user ruled the image repository is never public.
  The user rejected the separate-project requirement, and the broker-host rule returns to its drafted text. The checks
  and the risk built on those were withdrawn.
- 2026-12-21: (autonomous) Coherence review routed checks to M1 (the node's config rule), M2 (the start test's volume
  type), and M3 (passwd uid, backups before upgrade, restore, group-mode recovery, `trusted_proxies`). Added two risks.
  Dropped a finding that NIT-004 does not record `--insecure`, since NIT-004 is implemented and frozen and the Impacts
  entry records it.
- 2026-12-21: The user accepted the proposal. No decision earns an ADR.
- 2026-12-21 (NIT-011 review): The `trusted_proxies` docs check named only the ingress controller's range. NIT-011
  takes the rightmost forwarded address that is not a trusted proxy, and GKE's HTTP(S) load balancer appends its own
  address. The check now names every hop. It said: "the Kubernetes docs set it to the ingress controller's address
  range".
- 2026-12-23: Scheduled as NIT-012 M1-M3 in queue.md.
- 2026-12-23 (run best guess): The checks that need a Cloud Build run or the user's cluster moved to a new M4, and the
  queue row became `NIT-012 M1-M4`. The run cannot push and nothing Linux runs on the development machine, so it can
  observe neither. M1's check said "`make ci` and Cloud Build pass, including on a container whose temp directory is an
  overlay filesystem". M2's checks said "Cloud Build builds the image, and the broker in it runs as a non-root numeric
  user", "In Cloud Build, the broker starts in the image with its store on a mounted volume, answers `/healthz`, and
  exits cleanly on `SIGTERM`. That volume reports ext4, XFS, or Btrfs", "A build on main pushes the image to Artifact
  Registry, tagged with the commit, and a pull request build does not", and "`nitipan --version` in the image prints the
  commit". M2 now checks what it builds, including what its build config's start test waits for, sends, and prints. M3 lost "A moved store behaves in the cluster as it did before", "On the
  user's cluster, a node registers through the ingress, and `nitipan broker approve` works through `kubectl exec`", "On
  the user's cluster, a lease survives deleting the pod", "On the user's cluster, a node's stream stays connected
  through the ingress, or the docs name the timeout to raise", and "On the user's cluster, a store restored from a
  backup into the claim, with the StatefulSet scaled to zero, opens in the next pod". The upgrade risk now says M4
  checks the restore, where it said M3. M3's `trusted_proxies` check dropped its own "Amended 2026-12-21" marker for the
  milestone's marker. M4's `**Live after:**` line names M3, since its checks read what a Cloud Build run and the
  user's cluster produce.
- 2026-12-23 (run best guess, correctness fix): "The Linux volume check allows known local filesystems" says it allows
  ext4, XFS, and Btrfs and refuses everything else. ext2 and ext3 share ext4's magic number, so the check admits them.
- 2026-12-23 (run best guess): "A root-owned config file" is read as the file only. A config directory that root owns is
  still refused.
- 2026-12-23 (run best guess): `--insecure` logs its warning whenever it is set, with or without a certificate.
- 2026-12-23 (run best guess): The image's user and group are both 10001. No document names a number.
- 2026-12-23 (run best guess): The Artifact Registry repository is `nitipan` in `us-central1`, the triggers' region. Both
  are substitutions that a trigger can override. The image is tagged with the full commit SHA.
- 2026-12-23 (run best guess): The build pushes in a step of its own, since an `images:` block would push from every
  build. The build result then records no digest.
- 2026-12-23 (run best guess): The push runs only when the branch is `main`, there is no pull request number, and the
  trigger is `nitipan-main`. A pull request build's branch can be `main`, and whether this kind of trigger sets the pull
  request number is unconfirmed. Renaming the main trigger stops the push.
- 2026-12-23 (run best guess): `make ci` runs as root, as the build image comes. Five `internal/cli` tests skip there.
- 2026-12-23 (run best guess): The build timeout is 1800s, with no build history to measure. `make ci` takes 224 s at the
  median on the development machine, and the build also compiles the lint tool and the image. Recompute it after the first successful build.
- 2026-12-23 (run best guess): The build config is written for triggers only. A build submitted by hand has no commit SHA
  to tag the image with, and has no pull request number.
- 2026-12-23 (run best guess): The risk "A public ingress exposes open registration" was stale, since NIT-011 is
  implemented and the bug it named is fixed. It said: "**A public ingress exposes open registration** — likelihood: low,
  impact: medium. An unapproved host can grow the store without bound. See
  `spec/bugs/20261220-registration-grows-store-without-bound.md`. Mitigation: the docs say to keep the ingress on a
  private network until NIT-011 fixes it." The advice to keep the ingress private stays.
- 2026-12-23 (run best guess): The second NIT-011 risk was stale for the same reason. It said: "**The registration
  mitigation leans on NIT-011, which is still in design** — likelihood: medium, impact: low. NIT-011 adds a
  `trusted_proxies` broker setting so that its rate limits see each node's address behind an ingress. Without it, every
  node behind this ingress shares one allowance. NIT-011's design can still shift. Accepted: the docs' advice to keep the
  ingress on a private network stands on its own, whatever NIT-011 decides. The M3 docs name the ingress in
  `trusted_proxies` once the broker has that setting."
- 2026-12-23 (run best guess): The base is at `deploy/kustomize/base`, and its test at `deploy/deploy_test.go`. The test
  reads lines and not YAML, so that the module gains no dependency.
- 2026-12-23 (run best guess): `bin/kustomize` is a new pinned wrapper at v5.8.3, the newest v5 release. `make ci` runs
  it through `make render`.
- 2026-12-23 (run best guess): The config is a generated Secret whose name carries a content hash. An overlay replaces
  the whole `broker.json` with `behavior: replace`. The file mounts alone at mode 0440.
- 2026-12-23 (run best guess): The pod sets `runAsGroup` beside `runAsUser` and `fsGroup`, so that its primary group does
  not depend on the runtime. The claim asks for 1 GiB and names no storage class.
- 2026-12-23 (run best guess): The correctness fix line on "The Linux volume check allows known local filesystems" said
  the check "names it as such". No message prints the family's name, since an admitted type returns no error. The words
  are dropped.

## References

- NIT-011: bounds what an unapproved host can do to the broker
- ADR-01: nodes dial out, so only the broker's address must be reachable
- ADR-08: broker authority needs a proof no session can make
- NIT-004: the broker, its store, and its listen rules
- NIT-006: the listener rule for cross-user features
