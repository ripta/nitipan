# NIT-011 M1-M5: bound what an unapproved host can do to the broker
<!-- session-report owner: d6a0b8cc-d0ed-421f-adad-ab28800f28cc -->

Date: 2026-12-23. Trigger: a `/work-queue` run over the queue row `NIT-011 M1-M5`, which fixes
`spec/bugs/20261220-registration-grows-store-without-bound.md`. The proposal is
`spec/proposals/NIT-011-bound-unapproved-hosts.md`. All checks run on the development machine, a macOS checkout of
nitipan on branch `develop`.

## Summary

The run is in progress. M1 has landed: unapproved labels are capped at 500 and expire after 90 days idle, and the owner
can approve or admit a machine before it registers. M2 to M5 remain.

One guess needs the user's review first. A label that holds a delegation is never expired or evicted, because ADR-08
lets only a proof revoke a delegation. See "M1" below.

## Run state

Base commit for the run and for the row: the snip commit that follows "spec: schedule NIT-011 and NIT-012".

| Milestone | Run status |
|-----------|------------|
| NIT-011 M1 | DONE |
| NIT-011 M2 | IN PROGRESS |
| NIT-011 M3 | QUEUED |
| NIT-011 M4 | QUEUED |
| NIT-011 M5 | QUEUED |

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

## Lookahead for M2

A plan for M2 was drafted while M1 was in review. It found these, which M2 records as it builds:

- One source registers 150 times in a term, so 500 labels behind one untrusted address do not all return in one term.
- Both refusals an unapproved node can get are 403 `forbidden`, so the node enters its waiting mode on that code.
- An entry in the forwarded header that does not parse stops the walk and yields the connection's address. Skipping it
  would let a client pick its own source.
- "A flood below the global ceiling does not evict the pairing machine" holds only while the global burst plus 30 s of
  refill stays under the label cap. That becomes a fourth tested rule.
- An unpaired node never reaches the executable check, so it does not restart on an upgrade.

## Status

Changed: M1 is built, reviewed, and committed. Open: M2 to M5, the row review, and the final review.
