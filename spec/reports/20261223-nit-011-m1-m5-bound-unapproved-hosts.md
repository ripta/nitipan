# NIT-011 M1-M5: bound what an unapproved host can do to the broker
<!-- session-report owner: d6a0b8cc-d0ed-421f-adad-ab28800f28cc -->

Date: 2026-12-23. Trigger: a `/work-queue` run over the queue row `NIT-011 M1-M5`, which fixes
`spec/bugs/20261220-registration-grows-store-without-bound.md`. The proposal is
`spec/proposals/NIT-011-bound-unapproved-hosts.md`. All checks run on the development machine, a macOS checkout of
nitipan on branch `develop`.

## Summary

The run is done, and NIT-011 is `implemented`. Nothing was pushed. M1 has landed: unapproved labels are capped at 500 and expire after 90 days idle, and the owner
can approve or admit a machine before it registers. M2 has landed: registrations from unapproved keys are limited per
source and overall, the broker reads the source from trusted proxies, and a refused node pings instead of registering
again. M3 has landed: claims and stored results have size limits, and a machine nobody approved is held to counts, a
byte budget, and a write rate. M4 has landed: `nitipan broker delete` removes a forgotten label for good. M5 has landed:
pending admissions and unfinished sign-ins are capped and expire. The row review and the final review have landed their
fixes.

After the run, at the user's request, `develop` was rebased onto `main` and a snip commit was added at the tip. The
rebase used the last-fetched `origin/main`, since local `main` was 21 commits behind it and a fetch was blocked by the
sandbox. Fourteen older commits that had already landed dropped out. The tip's tree did not change. Seven commit bodies
of this run were reworded in the same pass, to stop opening on the old behavior.

Three changes narrow a decision the user made. Each is recorded as a correctness fix beside the decision, whose text is
unchanged. They are applied, not open:

- A label that holds a delegation is never expired or evicted. See "M1" and "Row review" below.
- At the sign-in cap, a sign-in that has not finished is evicted first. See "M5" below.
- The 30-day drop of lapsed leases skips a machine refused because cross-user features are off. See "Row review" below.

These guesses need the user's review first:

- No reviewer read the node change in "broker: tell the holder when a break clears an end it never heard". It departs
  from the coordinator's brief. An older node against the newer broker still gets "no record" in that window. See
  "Final review" below.

- A rollback to an older broker can free a deleted label in three ways, not one. In one of them, any machine can take
  the label at once. Keeping the label reserved across a rollback needs a design call. See "Row review" below.
- A label whose delegation was revoked can expire with no tombstone. The run reads ADR-05's carve-out C1 as not
  covering it, since a delegation to a label nobody approved never acts. See "Row review" below.
- After cross-user features come back on, the 30-day drop of lapsed leases waits one lease term. A coworker's machine
  that stays offline for that term still loses them. See "Row review" below.

- `nitipan broker delete` on a label that has only a minimal row or a tombstone clears it, as the user decided. That
  releases a label that once held authority, which ADR-05's carve-out C1 does not allow. The proposal records it as a
  deviation with no carve-out. The user can keep the deviation or amend C1. See "M4" below.
- A delegation to a label the broker does not know is refused. A label the broker never saw was accepted before. See
  "M4" below.
- A machine nobody approved gets about 183 small claim-and-release pairs in 7 days, about 26 a day. The 256 KiB byte
  budget sets that. Approving the machine lifts it. See "M3" below.
- A whole claim is limited to 32 KiB, for approved nodes too. A claim of about 320 submodules or 270 paths is refused.
  See "M3" below.
- A node waits and pings on any `forbidden` refusal. The user's decision "An unpaired node pings instead of registering
  again" frames that as the cross-user-on case. The node cannot tell that refusal from the one for another user's
  label while the features are off. The decision's text is unchanged. See "M2" below.

## Run state

Base commit for the run and for the row: the snip commit that follows "spec: schedule NIT-011 and NIT-012".

| Milestone | Run status |
|-----------|------------|
| NIT-011 M1 | DONE |
| NIT-011 M2 | DONE |
| NIT-011 M3 | DONE |
| NIT-011 M4 | DONE |
| NIT-011 M5 | DONE |

No row is held or blocked. The run is serial, with no row branch and no worktree. The specs live in the code repo, so
every code commit is also a specs commit. The run has no pins.

## Check scope

The project has no suite map and states no check rule, so every suite counts as reached and none as gated. Every
milestone, and every round of review fixes that changes code, runs `make fmt`, `make ci`, `proposals.py check`, and
`proposals.py freeze`. `make ci` is fmt-check, lint, vet-linux, test with the race detector, and build. Nothing can
widen past it.

## Run-level best guesses

Each guess names the document it rests on, and what changes if it is wrong.

On decisions the user made, the text stays as written:

- A release that ends a held lease still stores its result, and that result counts against the label. Only limited
  calls are refused at the count. Rests on "What an unapproved node can store", which never refuses such a release. If
  wrong, such a release would store no result, and a retry of it would run again.
- The limits on stored leases, results, bytes, and rate apply to every node whose key is not pinned, including a
  forgotten or awaited label that registered again. Rests on the M3 check "An approved node is held to no count or
  rate". The definition of an unapproved label is unchanged for the cap and expiry. If wrong, a forgotten label that
  registers again would be held to no limit.
- In "Deleting a forgotten label", "ends its leases" means the lease rows are removed with no end fact. Rests on the M4
  check that no end fact names the label. If wrong, a delete would leave end facts that nothing can ack.
- A minimal row reads as an unknown label to address validation. Rests on the Impacts line on NIT-004.

Amendments to text the review settled, or to milestone checks:

- M3 sets the claim, result, and budget values from its measurement, under two rules. A granted claim with no overlaps
  always fits one result. A label's budget holds several of the largest claims. Rests on M3's check that a value that
  does not fit changes through the Decision Log.
- The limits table gains rows for holder fields, the anchor, roots per entry, a mail ack's reason, an expired mail's
  body, and the sending agent. Rests on "What an unapproved node can store", which limits every stored text field.
- A mail ack is a limited writing call. An event ack is not, since a failed one ends the stream.
- "Version skew" gains a line: the CLI and the node are one binary, and the new CLI handles the new renewal code. The
  node tells the holder in fixed wording.
- M1's check on "the cap and the limits" keeps the cap. The limits half moves to M2, which builds them.
- M1 adds the tombstone field and its reader. M4 adds its writer.

Choices the text leaves open:

- A new label that arrives at a full cap during the grace is refused.
- Pending keys are evicted by last presentation, which is the behavior before this run.
- The global ceiling's burst is one minute's allowance. IPv6 counts by /64. The source table holds 4,096 entries.
- A limit refusal uses the existing `unavailable` code, and a size refusal the existing `too_large` code. Neither uses
  status 404, 401, or 403, since the node reads meaning into those.
- A pending admission whose issuer, sub, or email is over 256 bytes is not recorded. This goes past the M5 checks.
- M3 measures claims on the `nitipan` and `private_specs` checkouts, and on fixture repos built for the worst case.

## M1: Cap and expire unapproved labels

Commit: "broker: cap and expire unapproved labels". It carries the code, the docs, the proposal edits, and this
report.

What landed:

- Unapproved labels have a cap and an expiry. A new label at the cap evicts the idlest label that nothing protects.
  A label with an attached stream, a live lease, or a delegation is never removed. Neither is a pinned, awaited, or
  forgotten label, or a minimal row.
- A registration or pairing with an oversize field is refused with `too_large` and no store write. The refusal at the
  cap is 503 `unavailable`, and says how to approve or admit the node.
- Last contact lives in memory and reaches the store in batches. `nitipan broker bindings` and the 30-day drop of
  lapsed leases read it. The first start after the upgrade stamps every label.
- New commands on routes of their own: `nitipan broker approve <fingerprint>`, `admit-machine <fingerprint>`, and
  `withdraw <fingerprint>`. `pending` lists label-less entries. A command sent to an older broker says to restart it.
- The store gained four optional fields with no version change: advance approvals, machine admissions, the first-start
  stamp, and tombstones. Nothing writes a tombstone until M4.
- Shared pieces for later milestones: `Limits` on `broker.Config`, the unapproved-label and minimal-row predicates,
  the label-removal helper, the last-contact tracker, the CLI admin-answer helper, a store-write counter, and a
  `restart` test helper that keeps injected config.

Checks: `make fmt` and `make ci` exit 0 after the review fixes. `proposals.py check` and `proposals.py freeze` print
`[]`. The scope was the full suite, as planned, and nothing widened. The reach check found a reach, which the full
suite already covers. The first `make ci` failed on five lint findings, which were fixed with no `nolint`.

Package times under the race detector, each from one `make ci` on 2026-12-23:

| Package | Time | Note |
|---------|------|------|
| `internal/broker` | 35 s to 47 s | 27 s alone before the new tests |
| `internal/cli` | 209 s to 211 s | Target is 300 s |
| `internal/node` | 42 s to 46 s | |

Bugs found:

- Fixed, in the milestone commit: a node handler checked the node's key before it took the broker's lock. A claim,
  release, break, fence report, or mail report in flight across `nitipan broker forget` still wrote the store. Every
  node write now rechecks the key under the lock. The test is `TestAHandlerWritesNothingForANodeRemovedAfterItsKeyWasChecked`.
  It failed in all 12 handler cases with the recheck disabled. The fix shares hunks with the milestone's own eviction
  work, so it has no commit of its own.
- Fixed: event IDs were numbered per node, so an eviction would reuse one. They are numbered across the broker now.

Review findings:

| Finding | Verdict | Disposition |
|---------|---------|-------------|
| A refused label-less entry stayed dead after the owner forgot the label | CONFIRMED, traced | Fixed. `forget` clears the refusal. `TestForgettingALabelLetsAnEntryItRefusedApply` failed first |
| The refusal and tie rules sat only in As built | proposal | Fixed. The decision is amended, with a Decision Log entry |
| A comment said losing a tombstone is safe | comment | Fixed |
| The expiry test did not seed sessions or bindings | note | Fixed. The two deletes were not mutated to watch the test fail |
| Expiry and eviction dropped delegations with no proof, against ADR-08 | PLAUSIBLE, traced and confirmed | Fixed. See the guess below |

Best guesses made in M1:

- **A label that holds a delegation is never expired or evicted.** `GrantDelegation` takes any label, and the
  delegation takes effect at the label's first binding with no new proof. ADR-08 says revoking a delegation takes a
  proof. Rests on "What expiry and eviction never touch", which says a removed label had no authority. That decision's
  text is unchanged. Such a label still counts toward the cap. Only an admitted user can create one. If wrong, the
  protection comes out of `protectedLocked`, and expiry drops the delegation with the label.
- A label-less entry ties to the first machine that presents its key, even when it is refused there. The refusal lasts
  until the label is forgotten or removed, or the owner reruns the command. If wrong, a second machine with the same
  key could claim the entry.
- A store already over the cap evicts every eligible label up to the excess on the next new label. If wrong, it would
  evict one per registration.
- `withdraw` with nothing waiting is an error with the broker's error body.
- A wake is detected through a second injected clock, `Config.Awake`.
- The first-start stamp is written only on a store that has users.

ADR candidates: none.

## M2: Rate-limit registrations

Commit: "broker: rate-limit registrations from unapproved keys". It carries the code, the docs, the proposal edits,
and this report. Bug files are in "spec: file two registration bugs found while rate-limiting it" and "spec: file two
state directory bugs found beside the pairing window".

What landed:

- Every registration from an unapproved key takes a token from its source's bucket and from a global one, or from
  neither. A refusal is status 429 with code `unavailable` and a `Retry-After` header, and writes nothing. The limiter
  runs before the sweep. Pinned, awaited, and covered advance keys are exempt, for one machine.
- A source is an IPv4 address or an IPv6 /64. `trusted_proxies` in the broker config lets the broker read
  `X-Forwarded-For`, taking the rightmost entry that is not a trusted proxy. An entry that is not an address ends the
  search.
- A repeat registration and a mail report that change nothing write nothing. A pending key's presentation time is
  saved in batches.
- A node that the broker refuses with `forbidden` pings on its usual backoff. It registers again when the ping
  succeeds or answers `unauthorized`. While a pairing code is unexpired it keeps registering. `nitipan node pair`
  writes the code's expiry to a `pairing-window` file in the state directory, timed from a clock reading taken before
  the call.

Checks: `make fmt` and `make ci` exit 0 after the review fixes, with 0 lint issues. `proposals.py check` and
`proposals.py freeze` print `[]`. The scope was the full suite, and nothing widened. The reach check found a reach,
which the full suite already covers.

Package times under the race detector, from the last `make ci` on 2026-12-23: `internal/broker` 40.1 s,
`internal/node` 38.1 s, `internal/cli` 200.8 s.

Bugs found:

- Fixed, in the milestone commit: a node with no session never restarted on an upgrade, because the executable check
  ran only inside a session. The test is `TestANodeWithNoSessionStillRestartsOnAnUpgrade`. The fix shares
  `reconnectLoop` with the waiting mode.
- Fixed, in the milestone commit: each wake and keepalive of a mail stream rewrote the store with nothing to send. The
  test is `TestAStreamWithNoMailToSendWritesNothing`.
- Fixed, in the milestone commit: a sandboxed session could block `nitipan node rekey` by planting a non-empty
  directory at the pairing-window path. Rekey now writes the new key first, and warns when it cannot remove the path.
  This bug was new in M2's own work.
- Filed: `spec/bugs/20261223-node-version-has-no-length-limit.md`.
- Filed: `spec/bugs/20261223-refused-registration-decodes-whole-body.md`.
- Filed: `spec/bugs/20261223-atomic-write-leaves-temp-file-in-state-root.md`.
- Filed: `spec/bugs/20261223-node-files-skip-the-format-marker.md`.

A failure the work did not cause: one data race in `TestAStalledBrokerCallEndsTheSessionSoTheNodeReconnects`, seen
once in a `make ci` during M2. The test restored `callTimeout` in a deferred call that ran before the rig stopped the
node, and the node's goroutine read it. The restore moved to a `t.Cleanup` registered before the rig. It was not
reproduced on the base commit, so the diagnosis rests on the code order and stays unconfirmed. Later passing runs do
not prove the fix.

Review findings:

| Finding | Verdict | Disposition |
|---------|---------|-------------|
| A waiting-mode test failed on an 800 ms stall, since it waited on the real backoff | CONFIRMED, reproduced | Fixed. The pause is injected as `node.Options.After`. The tests passed with a 10 s stall added |
| No test proved the handler counts IPv6 by /64 | CONFIRMED | Fixed. `TestTheHandlerCountsAnIPv6SourceByItsPrefix` fails without the prefix |
| A waiting node dropped every ping error | CONFIRMED by trace | Fixed. It warns once for each new failure |
| The window comment overstated what a session cannot do | comment | Fixed |
| Three comment blocks ran summary and reason together | comment | Fixed |
| Nothing failed if the limit check moved below the sweep | note | Fixed. `TestARefusalOverTheLimitRunsNoSweep` |
| Rekey blocked by a planted directory | ADR-impact, traced and confirmed | Fixed, as above |
| A crash during the window write leaves a temp file | ADR-impact, traced and confirmed | Filed. No existing pattern to follow |
| The window file skips ADR-04's format marker | PLAUSIBLE, traced | Filed. The older node files skip it too, so the gap predates this work |

Best guesses made in M2:

- **The node waits on any `forbidden` refusal.** The broker answers 403 `forbidden` to an unbound label while
  cross-user features are on, and to another user's label while they are off. Rests on M2's ping check, which was
  amended to say so. The user's decision text is unchanged. If wrong, the broker needs a distinct code for the unbound
  refusal, which changes a message.
- On any ping answer other than success or `unauthorized`, the node keeps pinging. That includes a 404 and no answer.
  If wrong, a node behind a broken ingress would fall back to the registration loop.
- The limiter runs before the sweep and any write, so a refused registration ties no advance entry.
- An unparsable forwarded entry ends the search. If wrong, a client could choose its own source with a crafted header.
- The GKE hop list in `docs/operations/broker.md` comes from https://docs.cloud.google.com/load-balancing/docs/https,
  read on 2026-12-23. It was not tested on a real load balancer.
- "One source registers 150 times in a term" counts the instant the term ends. A full cap of labels behind one
  untrusted address does not all return in one term, so the restart rule holds across sources.
- A new tested rule: the global burst plus 30 s of refill stays below the label cap. The pairing-flood check needs it.

ADR candidates: none.

## Lookahead for M3

A plan for M3 was drafted while M2 was in review. It proposes these, which M3 settles from its measurement:

- The whole-claim limit drops from 256 KiB to 32 KiB. A stored result is capped at 64 KiB and embeds the whole lease.
- A release that ends another node's lease stays limited. Only a release of a lease the node holds is exempt.
- Holder fields are limited to 256 bytes, since they land on another node's lease as taken-by and ended-by text.
- A stored result is trimmed in three steps: overlaps, then other leases reduced to their IDs, then the message.

## M3: Bound what an unapproved node can store

Commit: "broker: bound what an unapproved node can store". It carries the code, the docs, the proposal edits, two
closed bug files, and this report.

What landed:

- Every claim has size limits, for approved nodes too: 32 KiB for the whole marshaled claim, 4 KiB for a path or a
  description, 256 bytes for each holder field, 64 bytes for an anchor. A refusal is 413 `too_large` and names the
  field.
- A stored result is at most 64 KiB. The first reply is whole. The stored copy is trimmed: overlaps, then other leases
  down to their IDs, then message and lease text, then fewer other leases.
- A node whose key is not pinned is held to 64 leases, 1,024 stored results, 256 KiB of stored bytes, and a write
  rate per source and overall. Admission does not lift these. A count or budget refusal is 429 `unavailable` and names
  the limit.
- A release of a held lease, a snapshot, and a heartbeat are never refused. A release that ends another node's lease
  is limited. A release that finds nothing at a count stores nothing and answers `not_found`.
- A renewal item with an unknown liveness, or a revival the rate refuses, gets the new code `not_renewed`. The node
  keeps the lease and tells the holder once. Both CLI readers report it as not verified, never as lost.
- An oversize mirrored lease is stored as an unknown lease. One whose ID is oversize is dropped.
- Removing a label removes its stored results. The node acks an end fact whose sidecar is missing.
- The CLI refuses a `--name` over 256 bytes before it takes anything. A release or break cuts holder text and never
  refuses on it.

The measurement, in bytes of marshaled JSON, claim then stored result:

| Claim | Claim | Result |
|-------|-------|--------|
| nitipan, whole checkout | 542 | about 705 |
| nitipan, all 21 top-level entries | 2,679 | 2,846 |
| nitipan, 21 entries and a 4 KiB description | 6,766 | 6,928 |
| A second, larger checkout, whole | 585 | 746 |
| That checkout, all 40 entries | 6,452 | 6,616 |
| That checkout, 40 entries and a 4 KiB description | 10,539 | 10,706 |
| Fixture, 256 short paths | 30,907 | |
| Fixture, 320 paths | 38,523 | |
| Fixture, 128 submodules | 13,214 | |
| Fixture, 256 roots | 11,507 | |
| Fixture, one 4,095-byte path | 4,637 | |
| Fixture, 8 roots, 20 submodules, 16 paths | 7,163 | |

Checks: `make fmt` and `make ci` exit 0 after the review fixes, with 0 lint issues. `proposals.py check` and
`proposals.py freeze` print `[]`. The scope was the full suite, and nothing widened. The env-gated measurement test
was not run again after the fix round, which changed no claim-size limit.

Package times under the race detector, from one `make ci` on 2026-12-23: `internal/broker` 51 s, `internal/node` 39 s,
`internal/cli` 222 s. The CLI package grew by about 20 s in this milestone, against the 300 s target.

Bugs found:

- Fixed, in the milestone commit: a registration's node version had no length limit. Both test cases returned 200
  before the fix. `spec/bugs/20261223-node-version-has-no-length-limit.md` is closed.
- Fixed, in the milestone commit: a claim could reuse the ID of another node's lease once that lease's first result
  had expired, and replace the live lease. The claim is now refused with 409 `bad_request`. The test is
  `TestAClaimUnderAnotherNodesLeaseIDIsRefused`. The bug is older than this run.
- Closed: `spec/bugs/20261220-node-text-stored-without-size-limit.md`.

Unowned failures: none.

Review findings:

| Finding | Verdict | Disposition |
|---------|---------|-------------|
| An unapproved node got about 32 claim-and-release pairs in 7 days | CONFIRMED by a probe | Fixed as a best guess. The result count is 1,024, and the byte budget binds first. Left for the user's ruling |
| Troubleshooting told users to release leases at any limit | CONFIRMED | Fixed |
| Holder fields are 256 bytes, where the plan said 4 KiB | PLAUSIBLE, traced and confirmed | Kept 256. The CLI checks `--name`, and release and break cut the text |
| A held lease with a long name could never be released | Traced and confirmed | Fixed, as above |
| A comment line of about 170 columns | CONFIRMED | Fixed |
| A guard with no test | note | Test added. It fails without the guard |
| A release that finds nothing retried forever at the result count | note | Fixed. It stores nothing |
| A claim under another node's lease ID | note, older bug | Fixed, as above |
| Five small doc and comment points | note | Fixed |

The ADR check found no conflict. It noted that no ADR covers wire compatibility. NIT-004 "Version skew" holds that
rule.

Best guesses made in M3:

- **The byte budget gives about 183 small pairs in 7 days.** A one-path claim and its release store 1,425 bytes. The
  smallest pair stores 941 bytes, for 278 pairs. A claim of all 21 top-level entries of nitipan gives an estimated 45
  pairs. Rests on the limits table, which the proposal review wrote. If the user wants more, the byte budget rises,
  and the store's bound at a full cap rises with it.
- **The whole claim is 32 KiB, down from 256 KiB.** A stored result is 64 KiB and embeds the lease. The largest claim
  measured on a real checkout was 10.5 KiB. If wrong, the claim, result, and budget rise together.
- The 1,024-entry limit cannot be reached at 32 KiB. It stays.
- Holder fields are 256 bytes, not the plan's 4 KiB. The text lands on another node's lease as taken-by and ended-by.
- The `--name` check also covers machine-only `acquire`, `advertise`, and `request`.
- A mail ack's reason is cut to 256 bytes, not refused. A refusal would end the node's session.
- A snapshot takes a rate token only when it drops a lease. A node sends one on each local change.
- Counts and bytes are judged on the state the change would leave. There is no running tally.
- The new renewal code is `not_renewed`. One code serves the unknown liveness and the refused revival.

Three places where the user's decision "What an unapproved node can store" cannot be followed to the letter. Its text
is unchanged, and each has a Decision Log entry:

1. A result has unbounded parts other than overlaps. It is trimmed in the order above.
2. An oversize mirrored lease ID cannot be kept as an unknown lease. That entry is dropped.
3. A release can end another node's lease. That path is limited, though it ends a lease.

ADR candidates: none.

## Lookahead for M4

A plan for M4 was drafted while M3 was in review. It found these, which M4 records as it builds:

- The user's decision lets a delete clear a minimal row or a tombstone. ADR-05's carve-out keeps an identity reserved
  once it held authority. M4 builds the decision as written and records an ADR deviation line.
- A minimal row cannot hold only the machine ID and uid. The record always writes its other fields, as zero values.
- A label-less approval tied to the machine survives a delete, and would pin the machine on its next registration.
  Delete discards it and prints it.
- Refusing a delegation to a label with no full row also refuses a label the broker never saw, which NIT-006 allows.

## M4: Delete a forgotten label

Commit: "broker: delete a forgotten label". It carries the code, the docs, the edits to four proposals, and this
report.

What landed:

- `nitipan broker delete <label>`, on the admin socket only. One store write detaches the mail the label sent, bounces
  the mail held for it with a reason of its own, and removes its leases, sessions, binding, pairing code, node record,
  pin, delegations, and stored results. It leaves a minimal row and a tombstone, so only the same machine can take the
  label back.
- A label that is not forgotten is refused, and the error names `nitipan broker forget`. A label that has only a
  minimal row or a tombstone is cleared, after the same full removal.
- Address validation, `approve`, `forget`, `pending`, mail send, and delegation treat a minimal row or a tombstone as
  a label the broker does not know.
- Delete discards an approval by fingerprint tied to the label's machine, and prints it.
- The tombstone records the label's derivation version.
- NIT-004, NIT-006, and NIT-007 carry "Superseded in part by NIT-011" markers, each with a Decision Log entry.

Checks: `make fmt` and `make ci` exit 0 after the review fixes, with 0 lint issues. `proposals.py check` and
`proposals.py freeze` print `[]`. The scope was the full suite, and nothing widened. The reach check found a reach,
which the full suite already covers.

The `cg` runner stopped working during the fix round, because its executable changed on disk. The implementer ran the
checks through the shell, outside the sandbox, which blocks the Go build cache and local ports.

Package times under the race detector, from one `make ci` on 2026-12-23: `internal/broker` 53 s, `internal/node` 40 s,
`internal/cli` 227 s. No CLI test function was added. The CLI package is now 73 s under its 300 s target.

Bugs found:

- Fixed, in the milestone commit: the mail status handler did not recheck that the node was still registered. A node
  removed mid-request has an empty label, which would match a detached message. It becomes reachable only with the
  detach.

Unowned failures: none.

Review findings:

| Finding | Verdict | Disposition |
|---------|---------|-------------|
| The ADR deviation line cited C1, then said C1 excludes the case | CONFIRMED, ADR check | Fixed. It now reads "ADR-05 P2, no carve-out", with the user's reason, and says the release is general |
| After a rollback, the same machine registers, and expiry then frees the label with no tombstone | PLAUSIBLE, traced and confirmed with a temporary test | No code change. The broker cannot tell that row apart. Recorded as a second ADR deviation, and the docs say so |
| The rollback table overstated what the minimal row keeps | CONFIRMED | Fixed |
| No test showed that a clear runs the whole removal | CONFIRMED | Fixed. `TestAClearRemovesWhatAnOlderBrokerCouldAdd` fails without it |
| A doc comment on the unknown-label error was false | comment | Fixed |
| The delegation log entry lacked the `addition` tag | proposal | Fixed |
| An inline struct in a test | style | Fixed |
| Errors said the broker "has never seen" a deleted label | note | Fixed. They say "does not know" |
| The CLI flow checks only empty counts | note | Left. The flow has no lease, mail, or delegation at that step. The broker test covers the answer |
| The tombstone stated no derivation version | ADVISORY, ADR-05 P5 | Fixed. One optional field |

The order of detach and bounce is not guarded by a test. No reachable state differs with the order.

Best guesses made in M4:

- **A delete of a label that has only a minimal row or a tombstone clears it.** Rests on the user's decision
  "Deleting a forgotten label", built as written. It deviates from ADR-05 P2 with no carve-out. If the user amends
  C1, the deviation line goes. If the user keeps C1, the clear needs a narrower rule.
- **A delegation to any label the broker does not know is refused.** Rests on the approved plan. No documented flow
  delegates before the node runs. If wrong, the rule narrows to a minimal row or a tombstone.
- The minimal row keeps the derivation and leaves its other fields empty. The record always writes them.
- "Ends its leases" removes the lease rows with no end fact. The node gets `not_found` at its next accepted renewal
  and tells the holder.
- A full row beside a tombstone is a label in use. Delete refuses it until it is forgotten.
- Untied approvals by fingerprint and machine admissions stay.
- Read and bounced mail to the label stays for its usual retention.
- The printed bounce count includes a message the label sent to itself.

Not checked end to end: the node's notice after a delete of a label that registered again and held a live lease. The
reviewer traced it and found it is not silent. An existing node test covers the notice on `not_found`.

ADR candidates: none. Letting the owner release a reserved name would be an amendment to ADR-05, not a new ADR.

## Lookahead for M5

A plan for M5 was drafted while M4 was in review. It found these, which M5 records as it builds:

- "Oldest" at the pending-admission cap means the earliest first sign-in, since a repeat sign-in stores nothing. The
  30 days count from the first sign-in too.
- Each new person writes the store once. More identities than the cap, signing in in turn, write every time. No
  decision limits the sign-in callback.
- The store still grows by one plain-HTTP mark per key, by the user's decision. The end-to-end test asserts the bound
  on everything else.
- The unfinished sign-in map's expiry runs on a real ticker. The plan moves it to the injected clock.

## M5: Bound the sign-in page

Commit: "broker: bound the sign-in page". It carries the code, the docs, the edits to two proposals, two closed bug
files, and this report. The open bug file is in "spec: file the control character bug in broker-host output".

What landed:

- Pending admissions are capped at 1,000 and expire 30 days after the first sign-in. At the cap, the earliest first
  sign-in goes. The sweep writes only when something is due.
- A repeat sign-in by a pending person writes nothing.
- An issuer, sub, or email over 256 bytes is not recorded. The page still shows the values, and `admit` works from
  them.
- The page for a person who is not admitted shows their issuer, sub, and email, as escaped text.
- Unfinished sign-ins are capped at 10,000. A sign-in that has not finished is evicted first, oldest first. One that
  has shown its form goes only when no unfinished one is left.
- Sign-ins expire on the broker's injected clock. The ticker goroutine is gone. A callback refuses a sign-in past its
  expiry.
- A form token is found through an index, where it was a scan of the whole map on a submit that needs no login.
- Both bug files this milestone closes are `fixed`.

Checks: `make fmt` and `make ci` exit 0 after the review fixes, with 0 lint issues. `proposals.py freeze` prints `[]`.
`proposals.py check` prints two findings, both expected until the row finishes: the proposal should be `implemented`,
and the row should move to `history.md`. The scope was the full suite. The `cg` runner was still broken, so the
implementer ran the checks through the shell, outside the sandbox.

Package times under the race detector, from the last `make ci` on 2026-12-23: `internal/broker` 51 s, `internal/node`
38 s, `internal/cli` 213 s. One earlier run in this milestone measured `internal/cli` at 264 s and `internal/broker` at
76 s, with no CLI test changed. The cause was not found. The end-to-end flood test takes 2.65 s, down from 5.7 s.

Bugs found:

- Fixed, in the milestone commit: two callbacks with one state could both exchange the code. The test failed first.
- Fixed, in the milestone commit: a callback never checked the sign-in's age, and the expiry ran on a real ticker
  that never stopped.
- Fixed, in the milestone commit: the token scan above. No test can fail on the old cost. The tests pin the index.
- Filed: `spec/bugs/20261223-broker-commands-print-control-characters.md`. Traced, not run. The fix is a design call.

Unowned failures: none.

Review findings:

| Finding | Verdict | Disposition |
|---------|---------|-------------|
| A flood of starts could evict a sign-in that had already shown its form | CONFIRMED | Fixed as a best guess. Unfinished sign-ins are evicted first. Left for the user's ruling |
| The docs gave the wrong flood rate for the form step | CONFIRMED | Fixed |
| NIT-006 needed a marker for pending admissions that expire or go unrecorded | proposal | Fixed |
| The amended decision contradicted its own `addition` tag | proposal | Fixed |
| The new bug file was dated a day ahead and not indexed | proposal | Fixed by the coordinator |
| Troubleshooting missed the reload of the pending page | CONFIRMED by trace | Fixed |
| Dense comment blocks | comment | Fixed |
| The flood test cost 5.7 s with no stated value | test value | Fixed. Smaller, with its value recorded |
| Two missing tests, and a helper that skipped lists | note | Fixed |

The ADR check found no conflict. It weighed "what a caller without approval can make the broker keep is bounded" as
an ADR and did not raise it. The rule stays inside the broker, and the plain-HTTP marks still grow.

Mutation evidence with a limit: two mutants of the eviction lists made the cap loop spin, and were caught only by a
hanging test. The row review is asked whether a broken list can hang the broker.

`TestTheRegistrationFloodFromTheBugLeavesTheStoreAtItsBound` never failed, since M1 to M4 built the fix. It pins the
bound. It does not reproduce the bug.

Best guesses made in M5:

- **A sign-in that has shown its form is evicted only when no unfinished one is left.** Rests on the user's decision
  that the cap is a memory bound, whose text is unchanged. If wrong, eviction goes back to age alone.
- "Oldest" at the pending-admission cap is the earliest first sign-in, and the 30 days count from it. A person who
  signs in again on day 29 still expires on day 30.
- A sign-in over an expired record that the sweep has not removed yet replaces it.
- A recorded person is checked before the size limit, so an existing record still counts as listed.
- The admission sweep runs before the start grace returns, since it depends on wall time only.
- The store still grows by one plain-HTTP mark per key, by the user's decision. The flood test lets only that grow.

Left open: each new person writes the store once. More identities than the cap, signing in in turn, write on every
sign-in. That needs over 1,000 accounts at the configured provider. No decision limits the sign-in callback.

ADR candidates: none.

## Row review

Commits: "spec: file two bugs found while fixing the unapproved-host review", then "broker: close what the
unapproved-host bounds left open".

A fresh reviewer and an ADR check read the whole row. A fresh implementer applied the fixes.

Checks: `make fmt` and `make ci` exit 0, with 0 lint issues. `proposals.py freeze` prints `[]`. `proposals.py check`
prints the two findings that the row finish clears. The scope was the full suite. Package times: `internal/broker`
54 s, `internal/node` 38 s, `internal/cli` 221 s. The last run after the follow-ups ran `internal/broker` fresh at
46 s, and took the other packages from the test cache.

Review findings:

| Finding | Verdict | Disposition |
|---------|---------|-------------|
| The per-node event queue had no bound, so a host with no approval could grow broker memory | CONFIRMED by a probe | Fixed. It predates the row |
| A coworker's approved machine lost its lapsed leases after 30 days with cross-user features off | CONFIRMED by a failing test | Fixed, as a correctness fix |
| Two user decisions were narrower in the code than in the text | CONFIRMED | Recorded as correctness fixes. The text is unchanged |
| The Decision Log repeated seven entries | CONFIRMED by script | Fixed |
| A rollback frees a deleted label in two ways the deviation entry did not admit | CONFIRMED by a temporary test | The entry, the risk, and the docs now state all three. The code is unchanged. Left for the user |
| A label whose delegation was revoked expires with no tombstone | PLAUSIBLE | Recorded as a reading of ADR-05 C1. Left for the user |
| The first deviation entry cited P5 | proposal | Fixed. It cites P2 alone |
| M4's rollback check was false in two of three states | CONFIRMED | Amended, with a marker and a log entry |
| The sign-in cap loop could spin if a list invariant broke | CONFIRMED by a hanging test | Fixed. Eviction is one step, and the expiry loop cannot repeat a failed removal |
| M1's As built said nothing writes a tombstone | proposal | Corrected |
| Docs: `admit-machine` wording, two meanings of "unapproved", the over-cap upgrade, the second delete | docs | Fixed |
| Three open risks were missing from Risks | proposal | Added |
| One CLI test booted four rigs | test cost | Fixed. The cases share one rig |

What the fixes do:

- A newer lease event replaces the queued one for that lease. Events are dropped when their lapsed lease is removed.
  Only lapsed, taken, and ended events are queued, and the node keeps the highest revision, so the latest alone is
  enough. Claim-refused and stage events are not bounded over time. Each needs a coworker's claim or a pinned sender.
- The 30-day drop skips a label the broker refuses because cross-user features are off. A skip alone failed the test,
  since a sweep runs before the node's contact is recorded. So the drop also waits one lease term after the features
  come on. The wait is kept in memory.

Correctness fixes on the user's decisions, each with a line beside the decision and no change to its text:

- "Unapproved labels are capped and expire": a label that holds a delegation is never expired or evicted. Removing
  the label deletes its delegation with no proof, which ADR-08 forbids. Traced in `removeLabelsInto`.
- "Unfinished sign-ins are capped as a memory bound": unfinished sign-ins are evicted first. A flood of starts from
  outside voided an admitted person's form. A test showed it.
- "Last seen means last contact": the coworker fix above.

The implementer first wrote the first two as pending overrides. The coordinator changed them, since each meets the
tests in "Correctness Fixes" in the proposal standards.

Bugs found:

- Fixed, in the row-fix commit: the event queue. It could not be split out, since it shares three files with the
  coworker fix.
- Filed: `spec/bugs/20261223-list-stalls-against-its-own-node.md`. Confirmed by a goroutine dump. It may explain the
  spread in `internal/cli` times. That is not verified.
- Filed: `spec/bugs/20261223-unbound-label-loses-lapsed-leases-with-cross-user-on.md`. Traced, not run.

Unowned failures: none.

Best guesses made in the row review:

- The drop waits one lease term after the features come on. Recording a contact at that moment was rejected, since
  `bindings` would show a contact that never happened. Rests on the start and wake grace in "Last contact is saved in
  batches".
- An end fact the owner cleared by hand keeps its queued event, since the node may not have heard it.
- A label whose delegation was revoked never held authority, under ADR-05 C1.

Left for the user, not built:

- Keeping a deleted label reserved across a rollback. One sketch writes an empty pin record at delete, which an older
  broker keeps. It is unverified, and it changes what a minimal row is. A smaller option protects a row with a
  tombstone, which helps only while rolled back.
- A bound on a registered node's snapshot in memory. A probe held about 45 MiB of heap for one 8 MiB body of small
  entries. That is about 22 GiB at 500 labels. A bound changes what discovery shows.

Not measured: the shared-rig CLI test with no lock stall. The implementer saw 7.55 s fall to about 7 s, with 5 s of
both in the stall the first filed bug describes.

ADR candidates: none. The ADR check weighed two rules on version skew. NIT-004 already states both as ADR-04 applied.

## Row finish

Commit: "spec: mark the unapproved-host bounds implemented". NIT-011 is `implemented`, the proposal index says so, and
the row sits at the end of `history.md`. `proposals.py check` printed `[]` before the commit.

## Final review

Commit: "broker: tell the holder when a break clears an end it never heard". A fresh reviewer and an ADR check read the
whole run range. The review was also the run's ADR review. The range adds and edits no ADR file.

The reviewer found no security or correctness defect in the code. It traced the row-fix commit hardest: event
replacement against a late ack and an attached stream, the drop guard across a restart, and the sign-in cap.

Checks after the fixes: `make fmt` and `make ci` exit 0, with 0 lint issues. `proposals.py check` and `freeze` both
print `[]`. The first `make ci` of the round failed lint on an unchecked type assertion in a new node test. The
implementer fixed it. Package times: `internal/broker` 54 s, `internal/node` 39 s, `internal/cli` 213 s. No reach check
ran for this round. The scope was already the full suite, so a reach could not widen it.

Review findings:

| Finding | Verdict | Disposition |
|---------|---------|-------------|
| No As built block recorded the coworker lease-drop fix | proposal | Fixed. M1's As built has the bullet |
| Six commit bodies opened by narrating the old behavior | commit style | Fixed by rewording the unpushed commits, and the final-fix commit with them, seven in all. Trees, authors, and dates are unchanged |
| Two sign-in tests pinned a state no input can reach | CONFIRMED by reading | Fixed. Both deleted |
| The 30-day drop's event removal, and the owner's clear, had no test | note | Fixed. Two tests, each seen failing under its mutation |
| A break from a lease's own node dropped an unsent "ended" event | note, then CONFIRMED by trace | Fixed in the node. See below |
| A comment left out that a live state after a lapse writes a notice | note | Fixed |
| Turning the features on while already on restarted the wait | note | Fixed. The wait starts only on a change from off to on |
| The rollback deviation entry had two inaccurate sentences | ADR check | Fixed, as corrections of fact with log entries |
| NIT-004 and NIT-007 kept old `Updated` dates | note | Fixed |

The break finding is narrower than reported. A node sends a break only while its session is up, and a reconnect applies
every end fact before the loop starts. The loss needs a stuck stream while other requests pass. The older code did not
reliably say "broken by" there either, since a renewal could answer first. The implementer did not keep the event in
the broker, as briefed, because a node with no stream could then grow the queue again. The node now reads the cleared
fact from the break reply and tells the holder. An older node against the newer broker still gets "no record" in that
window.

With the two sign-in tests gone, the single eviction step and the expiry loop's read-ahead have no test of their own.
The cap test and the expiry test cover their visible behavior.

Correctness fixes, checked by the reviewer against the five tests in the proposal standards: all three pass. The
sign-in one is the closest call. The user accepted a flood lockout "before the person comes back from the identity
provider". The fix covers the form after the return, which is a different finding.

ADR check: no confirmed conflict. Two readings stay open for the user:

- The node's pairing-window file is written without ADR-04's format marker check. The bug file records it. The proposal
  lists no deviation for it, since the ADR may cover only records, tombstones, and session files.
- A label whose delegation was revoked can expire with no tombstone. ADR-05 C1 reserves an identity that "ever held
  authority". The run reads a delegation that never acted as not held authority.

ADR candidates: none.

## Status

Changed: all five milestones, the row review, the row finish, and the final review are committed. NIT-011 is
`implemented`. Open: nothing in the run. The items under "These guesses need the user's review first" wait on the user.
