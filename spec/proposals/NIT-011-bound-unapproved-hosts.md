# NIT-011: Bound What an Unapproved Host Can Do to the Broker

**Status:** implemented
**Created:** 2026-12-20
**Updated:** 2026-12-23

## Dependencies

- NIT-004
- NIT-006
- NIT-007

## Impacts

- NIT-004 — "Unapproved labels are capped and expire" and "Deleting a forgotten label" remove rows from the seen-label
  table, which NIT-004 only ever adds to. An address whose label was removed then fails with NIT-004's unknown-label error
- NIT-006 — "The sign-in page is bounded too" caps and expires the pending admissions that NIT-006 records, and records
  none with an oversize issuer, sub, or email. "Deleting a forgotten label" drops the record of the label's last bound user, which NIT-006 uses to notice a
  new user. It also drops the delegations that NIT-006 keeps on a forgotten label, and a delegation is then granted only
  to a label the broker knows. "Admission past the cap" keeps its pairing flow working while the cap is full
- NIT-007 — "Unapproved labels are capped and expire" lets the owner approve a fingerprint before the broker has seen
  its label. "Deleting a forgotten label" bounces mail that a forget keeps for the next approved key
- NIT-012 — its ingress gives every node one source address, unless the broker config names the ingress in
  `trusted_proxies`. See "The broker reads a source address from trusted proxies"

## ADR Deviations

- ADR-05 P2 under C1: expiry and eviction remove an unapproved label's row with no tombstone. An unapproved label never
  held authority, so the carve-out releases it. A label may have held a delegation that was later revoked, and then
  expire. A run best guess reads that label as one that never held authority. A delegation to a label nobody approved
  never acts, and C1 says "Nothing stored under such an identity confers a right". The user rules on that reading. See
  "A deleted label leaves a tombstone". Amended 2026-12-23; see Decision Log.
- ADR-05 P2, no carve-out: a second delete removes the minimal row and tombstone of a deleted label. The user decided
  this because it "lets the owner clear one that holds a squatter's machine ID". The release is general. The code
  releases any deleted label, one whose machine held authority included, and another machine may then take it. The docs
  and the collision error offer it as the way to free a label. See "Deleting a forgotten label"
- ADR-05 P2, no carve-out: a rollback to an older broker drops the tombstone on that broker's first write. The store
  version stayed at 2.0, which is why an older broker can write the store at all. The newer
  broker cannot tell such a label from any other, so it has no way to keep it reserved. Three states lose the
  reservation. The minimal row alone holds until the same machine registers on the older broker, which the user's
  decision states as "until the same machine registers again". A row beside a tombstone, where the machine had already
  registered again and the label was not approved or forgotten again, becomes an ordinary unapproved row with no
  registration on the older broker. The newer broker can then expire or evict it. A label that was approved or
  forgotten again has a pin record, which keeps it reserved. A tombstone alone, where that row had already expired or
  been evicted, leaves nothing, and any machine can take the label at once. A label that held authority before the
  delete breaks the first entry's "An unapproved label never held authority". A label that was never approved, then
  forgotten, then deleted, held none, since a forget accepts any label the broker knows. Amended 2026-12-23; see
  Decision Log.

## Summary

Any host that reaches the broker can register, and each new key or machine ID adds permanent records. This proposal
bounds that. Unapproved labels are capped and expire, and the fields a node reports have size limits. Registrations from
unapproved keys are rate-limited. What an unapproved node can store after it registers is limited in field size, count, bytes, and rate. The broker owner can
delete a forgotten label. The sign-in page's pending and unfinished sign-ins are capped too. Marks on keys are still kept forever, so
the rate limit slows their growth and does not stop it.

## Motivation

`POST /v1/register` accepts any non-empty bearer key and machine ID. It needs no approval, whether cross-user features
are on or off. Each new machine ID adds a node record, a label row, and a pin record. Each new key adds a mark that
says which scheme it arrived over. Only 8 pending keys are kept for each label, but nothing bounds the rest.

A registered node can add more while cross-user features are off, since an unapproved label then acts for the broker
owner. It can claim leases, and each claim may carry up to 8 MiB. The broker stores the text in the lease and again in
the request's result, which it keeps for 7 days.

A temporary test registered 200 keys under one machine ID, then 200 new machine IDs. The store grew to 101,725 bytes
with 201 labels.

Every accepted registration clones the whole store, writes it, and syncs it under the broker's one lock. A flood
therefore delays every node. A failed store write, such as one on a full disk, stops the broker.

NIT-006 knew that the marks grow. Its Decision Log keeps them forever, "since a forgotten key's mark must outlive it".
The broker's code comment on the pending-key cap says instead that a host cannot grow the store. That comment is wrong.

The bug is `spec/bugs/20261220-registration-grows-store-without-bound.md`.

## Design Decisions (Settled)

### Unapproved labels are capped and expire

An unapproved label is one with no pinned key, no awaited fingerprint, and no forgotten mark.

- Idle unapproved labels expire
- The number of unapproved labels has a cap. At the cap, a new label evicts the unapproved label that has been idle the
  longest
- A label with an open stream or a live lease is never evicted or expired. A lapsed lease and an end fact do not protect
  a label. They go with it
- When no label qualifies for eviction, the new registration is refused
- A key whose fingerprint the broker owner approved in advance is always let in, past the cap. The owner can approve a
  fingerprint before the broker has seen its label

Expiry alone was rejected, since the store could still grow without limit inside one expiry window. A cap and expiry
without the advance approval were rejected, since a flood that holds streams open could shut out a real machine. Letting
any lease protect a label was rejected. A host could claim one lease for each label, disconnect, and hold the cap for 30
days.

**Decided by:** user, 2026-12-20
**Correctness fix:** a label that holds a delegation is never expired or evicted. It still counts toward the cap.
Removing the label drops its delegations, so authority that an admitted user granted was revoked with no proof, which
ADR-08 forbids. A delegation can be granted to an unapproved label and takes effect when the label is bound. The
removal path was traced. Applied by the work-queue run, 2026-12-23.

### Admission past the cap

The broker owner can admit a fingerprint past the cap without approving it. The label stays unapproved and unbound, so a
coworker can still pair it to themselves. Advance approval alone does not serve a coworker, since it binds the label to
the broker owner.

An admission covers one machine only: the first machine ID and uid that present a matching key. The same key under
another machine ID is held to the cap, so whoever reads an admitted key cannot take unlimited labels with it.

**Decided by:** user, 2026-12-21

### Field size limits

The broker limits the length of the machine ID, host, and user in a registration, and of the pairing hash. Today only
the 8 MiB request limit applies. One registration with a 7 MiB host name grew a test store from 765 bytes to 7.3 MB, so
a cap on labels alone does not bound the store.

**Decided by:** user, 2026-12-20

### What expiry and eviction never touch

Expiry and eviction never remove a label that is pinned, awaited, or forgotten. Only a broker-host command removes
authority, as ADR-08 requires. A label removed by expiry or eviction had none.

**Decided by:** user, 2026-12-20

### Last seen means last contact

A label's last-seen time becomes the last time its node contacted the broker. Today only a registration sets it, so a
node that stays connected for weeks looks unseen. Expiry by that time could remove a node in use.

The change also corrects two readers of that time. `nitipan broker bindings` prints it. The broker drops a lapsed lease
once its label has been unseen for 30 days.

**Decided by:** user, 2026-12-20
**Correctness fix:** the 30-day drop skips a label that the broker refuses because cross-user features are off. After
the features come back on, it also waits one lease term before it drops any lapsed lease. Such a machine can only ping,
and a refused ping is no contact, so a coworker's lapsed leases were dropped while the docs said they stay. A test on
the injected clock showed the drop. Applied by the work-queue run, 2026-12-23.

### Plain-HTTP marks are never pruned

NIT-006's rule stands. The broker keeps the mark of every key, so a key that once crossed plain HTTP always blocks
cross-user features. The rate limit slows how fast a host can add marks.

Pruning was rejected. Someone who read an exposed key could push it out of the pending list with fresh keys, let its
mark be pruned, and register it again over HTTPS. The key would look clean, and the owner would approve it, since its
fingerprint is the real machine's. A report from the node does not prevent that, since whoever holds the key sends the
report. A node upgraded from an older version also cannot know its key's history.

**Decided by:** user, 2026-12-20

### Registration rate limit

Every registration from an unapproved key counts against the same two limits: one for its source address, and a global
ceiling. It does not matter whether the broker has seen the key before.

- An approved key, a key approved in advance, and an admitted key are exempt, for one machine only. That is the machine
  it was approved or admitted under, or the first one that presents it when none was named. The tie is kept by machine
  ID and uid, so it survives the label's eviction. The same key under another machine ID counts as unapproved
- A registration that changes nothing stored causes no store write

A global limit alone was rejected, since one noisy host could use up the whole allowance. No limit was rejected, since
a host could keep forcing evictions and store writes. A separate limit for each registered key was rejected. A host could
register many keys and repeat them all, or present one registered key with new machine IDs. A second ceiling for
registered keys was rejected too, since a host that registers a few keys first could use it up.

**Decided by:** user, 2026-12-21

### What an unapproved node can store

- The broker limits the length of every text field from a node that it can store, for every node. That covers a lease
  claim's fields and the fields of a mirrored lease in a snapshot. A stored result also has a total size limit, since one
  snapshot can hold thousands of short mirrored leases. A replayed result may then list fewer overlaps than the first
  answer did
- An unapproved label may hold a limited number of leases and stored request results, and a byte budget across them. A
  result counts against its label until it expires, or until the label expires or is evicted, which removes its results.
  A very late retry from an evicted label then runs again instead of replaying its answer
- Every call from an unapproved node that writes the store is rate-limited. That covers claims, pairing, and mail
  reports. A release that ends a lease the node holds, a snapshot, and a heartbeat are never refused for a count or a
  rate. A refused release would leave the node renewing a lease its user gave up, and a refused snapshot ends the node's
  session. A release that ends nothing stays limited

Limiting size and count alone was rejected, since a node could still force frequent store writes and slow every other
node.

Amended 2026-12-21; see Decision Log.

**Decided by:** user, 2026-12-21

### Deleting a forgotten label

A broker-host command deletes a forgotten label. It refuses a label that is not forgotten. One store write does all of
this:

- Bounces the label's queued mail
- Detaches the label from mail it sent, and drops bounces waiting for it. Recipients still get mail already on its way,
  and no bounce returns for it
- Ends its leases and drops its delegations
- Replaces its row with a minimal row that holds only the machine ID and uid. An older broker still refuses a colliding
  registration against it, so a rollback keeps that protection until the same machine registers again. The broker
  knows such a row by its shape, a label row with no node record and no pin record, and never counts, expires, or
  evicts one

The command prints what it removed. A machine that registers again after a delete appears as a new unapproved label.

The command runs over the admin socket only, like the other broker-host commands. Refusing while anything names the label
was rejected, since mail queued for a machine that is gone would block the delete. Leaving sent mail alone was rejected.
The delete drops the label's last bound user, so a reissued machine could receive its previous user's bounced text.

A delete of a label that has only a minimal row or a tombstone removes it, though that label is not forgotten. That
lets the owner clear one that holds a squatter's machine ID.

Amended 2026-12-21; see Decision Log.

**Decided by:** user, 2026-12-21

### Delete is its own command

How should the owner delete a forgotten label? A new command, or a flag on `forget`?

`nitipan broker delete <label>` is a new command over the admin socket. It refuses a label that is not forgotten, and
its error says to run `nitipan broker forget <label>` first.

A `--delete` flag on `forget` was rejected. Read as forget-and-delete in one step, it drops the settled refusal and the
mitigation in "Deleting a label cannot be undone". Read as acting only on a forgotten label, its own name contradicts
its refusal. No broker command takes a flag today either.

**Decided by:** proposal-reviewer (autonomous), 2026-12-21

### Last contact is saved in batches

How often is last contact saved? Every save rewrites the store, and nodes heartbeat every 100 seconds by default.

- The broker keeps each label's last contact in memory. A registration, a heartbeat, a snapshot, a stream opening, and
  a successful pairing call each set it. See "A pairing call counts as last contact". `nitipan broker bindings`, expiry, and eviction read the time in memory
- A changed time goes into any store write that happens for another reason. The sweeper also saves every changed time
  in one commit, at most once per save interval
- A registration follows the same rule, so a repeat registration that changes nothing else writes nothing
- Nothing is saved when a stream closes
- Expiry and eviction wait out the broker's existing grace of one lease term. It starts when the broker starts and when
  its host wakes from sleep. Connected nodes register again within it
- The first start after the upgrade stamps every label's last contact with the time of that start. The broker knows it
  is that start because a new optional store field, written with the stamp, is absent. An older broker drops the field,
  so the next upgrade stamps again. That only delays expiry

A save on every stream close was rejected. Opening a stream needs only a node's key, so a node could open and close
streams in a loop and force a whole-store write each time. Saving each label on its own interval was rejected, since
after a restart every label falls due at once. Keeping the time only in memory, or saving only on close, was rejected.
A crash then leaves the registration time, which can be weeks old for a node that stayed connected. A grace that only
follows a start misses a host that wakes from sleep. Without the first-start stamp, a node that stayed connected for
weeks and went offline just before the upgrade would expire at once.

**Decided by:** proposal-reviewer (autonomous), 2026-12-21

### The broker reads a source address from trusted proxies

How does the broker find a node's source address behind an ingress?

The broker config gains a `trusted_proxies` list of address ranges. When a connection comes from one of them, the
broker reads `X-Forwarded-For` and takes the rightmost address that is not itself a trusted proxy. Otherwise it uses
the connection's own address. An empty list, the default, keeps the connection's address. An entry may carry a port.
An entry that is not an address ends the search, and the broker uses the connection's own address. It does the same when
the header is missing or every entry is a trusted proxy.

The address feeds the rate limits only. It never decides authorization, since anything inside a trusted range can set
the header. The docs say the proxy must append to the header, not pass the client's header through.

No change was rejected. Behind NIT-012's ingress, every unapproved machine would share one source allowance for its
reconnects and its claims, and only approving each machine would lift it. Deferring until NIT-012 is accepted was
rejected, since the header behaves the same whatever ingress it picks. The PROXY protocol was rejected. NIT-012 ends TLS at an
ingress controller, which in Kubernetes is an HTTP proxy, and no deployment that uses a TCP load balancer is planned. Moving the decision to NIT-012 was rejected, since the per-source limit that needs the address is
here.

A broker rolled back to an older version ignores the field, since the config loader ignores unknown fields. It then
counts every node behind the proxy as one source.

Amended 2026-12-23; see Decision Log.

**Decided by:** proposal-reviewer (autonomous), 2026-12-21

### The sign-in page is bounded too

Are pending admissions and unfinished sign-ins capped too?

- Pending admissions have a cap and an expiry. At the cap, the one whose first sign-in is oldest goes. The expiry
  counts from the first sign-in too. `nitipan broker admit` takes the issuer, sub, and email directly, so a lost record
  never blocks an admission
- A sign-in whose issuer, sub, or email is over its size limit is not recorded. The page shows the person all three, so
  the owner can still admit them
- A sign-in by someone who is already pending writes nothing. Today it rewrites the whole store each time, as
  `spec/bugs/20261221-pending-admission-rewrites-store.md` records
The bug this proposal fixes already names the uncapped pending admissions, so the cap and the expiry are not an
addition. The size limit is one. Unfinished sign-ins are a decision of their own, below.

Amended 2026-12-23; see Decision Log.

**Decided by:** proposal-reviewer (autonomous), 2026-12-21

### Unfinished sign-ins are capped as a memory bound

Unfinished sign-ins have a cap in memory. At the cap, the oldest goes. This bounds the broker's memory. It does not keep
a flood from locking people out: about 200 starts a second push out a real sign-in before the person comes back from
the identity provider. The risk "A flood locks people out of the sign-in page" is accepted.

This is an addition. An unfinished sign-in needs no login at all, so it is the cheaper flood. Refusing at the cap was
rejected, since a flood would lock out every real sign-in at once. Leaving the map out of this proposal was rejected,
since memory would stay unbounded. Carrying pre-login state in a cookie sealed with a key kept in memory was rejected.
It brings in new cryptographic code and a key to protect, and it redesigns the sign-in flow.

**Decided by:** user, 2026-12-21
**Correctness fix:** at the cap, the oldest sign-in that has not finished goes first, and a finished one only when no
unfinished one is left. A flood of starts from outside, about 34 a second for a 5-minute form, voided the form that an
admitted person was filling in. A test failed with `401 invalid token` on the code that evicted by age alone. The cap is
unchanged, so memory stays bounded. Applied by the work-queue run, 2026-12-23.

### Approving or admitting a machine before its first registration

How does the owner approve or admit a machine before its first registration?

- `nitipan broker approve <fingerprint>`, with the label left out, approves in advance. When a key with that fingerprint
  is already pending under one label, or held by one label's node, it pins at once. When several labels hold it, the
  command refuses and lists them
- `nitipan broker admit-machine <fingerprint>` admits past the cap without approving. `nitipan broker admit` keeps
  admitting people
- A label-less entry applies only to a label that is new, forgotten, or whose node already holds the key. It never pins
  or admits a label whose node is registered under another key, since the holder of a key picks the machine ID it
  registers with. It also passes the refusals of `approve <label> <fingerprint>`. A refused match stays waiting and
  shows the refusal in `pending`. The entry is tied to the first machine that presents its key, also when it is refused
  there. It stays refused for that label until the label is forgotten or removed, or the owner runs the command again.
  Otherwise a second registration would find the node holding the key that the first one installed
- An approval is used up when it pins. An admission is kept by fingerprint, not in the label's row, so evicting the
  label does not lose it. It lasts until the owner withdraws it, or a label that presents the key is paired or approved.
  It covers only the first machine that presents the key, per "Admission past the cap"
- `nitipan broker pending` lists label-less approvals and admissions in a section of their own.
  `nitipan broker withdraw <fingerprint>` removes both kinds for that fingerprint, and prints what it removed

Tying an approval and an admission to the first machine that presents the key came from the user's answers on
"Admission past the cap" and "Registration rate limit". A command that only admits, with approval left for after the
first registration, was rejected. It turns the user's advance approval into two steps. A new verb, `expect`, was
rejected, since it says nothing about admitting. Leaving out listing and withdrawal was rejected, since a mistyped entry
would stand unseen.

A registration that the rate limit refuses ties nothing, since it writes nothing. Only a match that is not exempt from
the limit can be refused by it.

Amended 2026-12-23; see Decision Log.

**Decided by:** proposal-reviewer (autonomous), 2026-12-21

### Limits are constants with stated rules

What are the limits, and who sets them?

Each limit is a constant that serves as the default of a field on the broker's Go config, as the lease term does today.
Tests inject other values. No limit is in the broker's config file, since no deployment was found that needs a
different value. A busy office behind one address approves or admits its machines, and an ingress is covered by
`trusted_proxies`.

| Limit | Value |
|-------|-------|
| Unapproved labels | 500 |
| Expiry of an idle unapproved label | 90 days |
| Last-contact save interval | 1 hour |
| Machine ID, host, user, and node version in a registration | 256 bytes each |
| Pairing hash | 128 bytes |
| Claim description | 4 KiB |
| Each name or path in a claim | 4 KiB, matching Linux `PATH_MAX` |
| Names and paths in a claim | 1,024 |
| Root commits in one claim entry, and the bytes of each | 256 and 64 |
| Whole claim | 32 KiB |
| Each holder field of a claim, the user a claim acts for, and a sending agent | 256 bytes |
| Each holder field of a release or break, cut and not refused | 256 bytes |
| A claim's anchor, and a mirrored lease's ID | 64 bytes |
| Reason of a mail ack, cut and not refused | 256 bytes |
| Body of an expired message in a mail report | 64 KiB, as a sent message |
| Leases per unapproved label | 64 |
| Stored results per unapproved label | 1,024 |
| Bytes across one unapproved label's leases and results | 256 KiB |
| Each text field of a mirrored lease | 4 KiB |
| Whole stored result | 64 KiB |
| Registrations from one source | 50 at once, then 1 every 3 seconds |
| Registrations from all sources | 240 a minute |
| Other writing calls from one source | 100 at once, then 10 a second |
| Other writing calls from all sources | 3,000 a minute |
| Pending admissions | 1,000, each expiring after 30 days |
| Issuer, sub, and email of a pending admission | 256 bytes each |
| Unfinished sign-ins | 10,000 |

A field's size is the bytes of its decoded text. The sizes of the whole claim and the stored result are their marshaled
JSON, where Go's encoder expands some characters.

Tests check these rules, so a later change to one value cannot break them:

- All sources together can register twice the label cap within one lease term, so every unapproved label reconnects
  inside the grace after a restart. This holds across many sources. One source registers about 150 times in a term, so a
  full cap of labels behind one untrusted address does not all return within one
- One source can register 150 times within one lease term, counting the instant the term ends, so an office behind one
  address reconnects after a restart
- The global burst, plus what the global limit refills in 30 seconds, is below the label cap. A node retries at most 30
  seconds apart, so a flood cannot evict a waiting machine between two of its registrations
- Snapshots from a full cap of connected unapproved nodes use at most a fifth of the global rate for other calls,
  counting one snapshot that writes from each node in a lease term
- A granted claim of the largest size with no overlaps is stored whole
- One label's byte budget holds three of the largest claims
- The count of stored results does not stop claim and release pairs of small claims before the byte budget does

The byte budget bounds what unapproved labels add by limited calls to about 125 MiB at a full cap. Two things can pass
it. A release of a held lease stores its result past the budget, and a label holds at most 64 leases to release. Another
node's text on a lease, such as who broke it, counts against the label that holds it. A result is capped at 64 KiB
however much mirrored text it overlaps.

Fields in the config file were rejected as settings nobody asked for. The values first proposed in this review were
rejected. A global rate of 120 a minute let only 600 of 1,000 labels register again within a lease term after a restart.

Amended 2026-12-23; see Decision Log.

**Decided by:** proposal-reviewer (autonomous), 2026-12-21

### A deleted label leaves a tombstone

Does removing a label's row reuse an identifier?

A label is 44 bits of a SHA-256 hash, and the broker detects a collision only while the label's row exists. A search
for a colliding machine ID takes minutes on one graphics card. After a delete, the finder could register the label,
pair it, and receive mail sent to the deleted machine's stored address. ADR-05 forbids reusing an identifier.

- `nitipan broker delete` keeps a tombstone of the label, its machine ID, and its uid. A later registration that derives
  the label with any other machine ID or uid is refused, as a collision is today
- The same machine may register again under the label. The tombstone stays when it does, and after that label expires
- Expiry and eviction leave no tombstone. An unapproved label held no authority, and a tombstone for each would bring
  back the growth this proposal bounds. The ADR Deviations section records this

Deletes are owner actions, so tombstones grow only as fast as the owner deletes. Labels from a flood expire on their own
and need no delete. A tombstone is a new optional store field, like the approvals in
"The store stays at version 2.0". Unlike them, losing it is not safe, so a delete also keeps a minimal row that an
older broker honors. See "Deleting a forgotten label".

ADR-05 gains a general carve-out: an identity whose record never held authority may be released when that record is
removed. The ADR Deviations entry cites it. A tombstone for every removed label was rejected, since a host
rotating machine IDs would grow the store by megabytes a day. No tombstone at all was rejected. Its reason, that the
same search already works before a machine's first registration, is false: a collision before then fails closed with
a visible conflict, and nothing has stored the address yet.

**Decided by:** user, 2026-12-21

### An unpaired node pings instead of registering again

How does an unpaired node wait while cross-user features are on?

With cross-user features on, every node call but register and pair refuses an unbound label. Today the node then
registers again after at most 30 seconds, so an unpaired machine registers about twice a minute. Each registration
counts against "Registration rate limit". About 11 unpaired machines behind one address use up that source's sustained
rate, and about 120 anywhere use up the global ceiling.

After a refusal of its snapshot or stream, the node keeps its usual backoff but sends the existing ping instead of
registering. The exception is the pairing window: while a code from `nitipan node pair` is unexpired, the node keeps
registering as it does today. `nitipan node pair` records the code's expiry in the node's state directory, and the node
reads it before each retry. A ping refreshes nothing on the broker, so without the exception a waiting machine's last
contact would stop at its first registration. A flood would then evict it first, and with it the pairing code. The ping needs a registered key and writes nothing. A refusal there means the key is still registered and
the label still acts in no scope. When the ping succeeds, the node runs a full session, registration included. When
the ping answers that the key is unknown, the label was evicted or forgotten, and the node registers again too.

Only the node changes. A machine is noticed as bound within 30 seconds, as today, however it was bound. An older node
keeps today's loop until it is upgraded.

A longer backoff after a refusal was rejected. The node cannot tell an unbound refusal from the others without a new
code, and an approval on the broker host would then wait minutes. Letting an unbound label keep its stream open, with a
new event for being bound, was rejected. It changes a message, and a flood could hold 500 streams open and lock out
every new machine while cross-user features are on. A higher per-source rate was rejected, since it gives a noisy host
more and leaves the global ceiling. Not counting registrations of unbound labels was rejected. Every flood label is
unbound in that mode, so it would turn the limit off, and it changes the user's "Registration rate limit".

**Decided by:** user, 2026-12-21

### A pairing call counts as last contact

Does a pairing call count as last contact?

A successful pairing call sets the label's last contact. It already writes the store, so it adds no write. Without it, a
waiting machine's time can be days old when a coworker runs `nitipan node pair`. A flood could then evict the machine
and its code in the up to 30 seconds before the node's next retry starts the pairing window. Leaving the gap was
rejected.

**Decided by:** user, 2026-12-21

### Version skew

Amended 2026-12-23; see Decision Log.

The broker and each node are separate deploy units. This proposal adds one message: a result code, `not_renewed`, for a
single renewal item that a limit refused, or whose liveness is not a known value. A refused whole call is an error status, never a success answer. A refused item in
a renew call carries the new code, so the other items in the call still renew.

- **Older node, newer broker:** a refused registration is an ordinary error. The node warns and retries with backoff, as
  it does today. A refused claim is an ordinary refusal, which the node passes to the CLI. A refused release is passed
  to the CLI. An older node ignores a renewal result code it does not know, since its handler has no default case. It
  keeps the lease and tries again. It also keeps registering in a loop while it is unpaired, as it does today. An older
  unapproved node never acks an end fact whose sidecar is missing, so the fact counts until the node upgrades
- **Older CLI, newer node or broker, on a renewal:** the CLI is the same binary as the node. One that predates the code
  reads it in `renew` and in a push's lease check as a lease the broker has no record of. The sidecar stays, so the lease
  survives. Upgrading the binary clears it
- **Newer node, older broker:** the new code never arrives. The ping after a refusal uses a route an older broker
  already serves

The broker-host commands talk to the running broker over the admin socket. After an upgrade, a new CLI can talk to an
older broker that has not restarted yet. The broker restarts only when its owner restarts it.

- **Newer CLI, older broker:** each new command has a route of its own, so an older broker answers "not found". The CLI
  reads that as an older broker, and says to restart it. `approve` with no label uses its own route for the same reason,
  since the old route would answer that the broker has never seen the label
- **Older CLI, newer broker:** the existing commands work as before. `pending` does not show label-less approvals and
  admissions until the CLI is upgraded

**Decided by:** proposal-reviewer (autonomous), 2026-12-21

### The store stays at version 2.0

Approvals and admissions in advance are new optional fields in the store. The store version does not go up. A broker rolled
back to an older version starts, and drops those fields on its next write. The owner repeats them later.

This is an exception to the store's rule that a new field raises the minor version, as NIT-006's notice record was.
Losing these fields is safe, since a machine only becomes unapproved or unadmitted again. Raising the version was
rejected. The older broker would refuse the store, and a rollback would lose every lease and approval made since the
upgrade.

**Decided by:** user, 2026-12-20

## Design Decisions (Open)

None.

## Risks

- **Marks on keys still grow** — likelihood: low, impact: medium.
  Each new key adds a mark of about 80 bytes that nothing removes. A flood that lasts for months still grows the store.
  Accepted by the user: a hard limit would need pruning, and pruning lets an exposed key look clean.
- **A distributed flood delays a new machine's first registration** — likelihood: low, impact: medium.
  A flood from many addresses can use up the global ceiling. Mitigation: approved machines are exempt, and the owner can
  approve or admit a new machine's fingerprint in advance.
- **An ingress makes every machine one source** — likelihood: medium once NIT-012 ships, impact: medium.
  A broker behind an ingress that is not in `trusted_proxies` sees one source. One noisy host then delays every
  unapproved machine. Mitigation: "The broker reads a source address from trusted proxies", and the owner can approve or
  admit a fingerprint in advance.
- **A flood delays an unapproved machine's reconnect** — likelihood: low, impact: medium.
  An unapproved machine shares its limits with new keys. During a flood it may reconnect late and lose its lease. Accepted
  by the user: approving or admitting the machine exempts it.
- **Mirrored text and rotated labels still grow the store** — likelihood: low, impact: high.
  In a probe, one snapshot with 1 MiB of text made each later claim that overlapped it add about 3 MB. A snapshot with 5,000
  short leases made each one add about 4 MB. Results also outlive a label that a host rotates away. The counts and sizes
  in "Limits are constants with stated rules" alone would allow 500 labels × 1,024 results of up to 64 KiB. Mitigation:
  every stored text field has a length limit, a result has a total size limit, an unapproved label has a byte budget,
  and its results go with it.
- **A limit refuses honest work** — likelihood: low, impact: medium.
  A claim size or lease count set too low refuses a real claim. The claim limits apply to every node, and they are
  constants, so only a new build raises them. An unapproved node can also make only so many claims in the 7 days a result
  is kept. The byte budget allows about 180 claim and release pairs of one path from an agent session, and about 280 of
  the smallest claim. The result count allows 512. Mitigation: M3 measures the largest claims nitipan writes on real repos
  before it sets the values, and the refusal names the limit. Approving the machine lifts the counts, the budget, and the
  rate.
- **A host fills the cap with labels it keeps connected** — likelihood: low, impact: medium.
  With cross-user features off, an unbound label may hold a stream open, and a label with an open stream is never
  evicted. One source fills 500 labels in about 23 minutes. Every machine that was not approved or admitted in advance
  is then refused until the flood stops. Mitigation: the owner approves or admits a new machine in advance, which the
  user chose for this case.
- **A deployment uses a TCP load balancer** — likelihood: low, impact: medium.
  `trusted_proxies` reads a header that only an HTTP proxy adds. NIT-012 says TLS ends at "an ingress controller, or
  something like it", so a deployment may put a TCP load balancer there. Every node then arrives from one address.
  Accepted by proposal-reviewer (autonomous): NIT-012 names an ingress controller, which in Kubernetes is an HTTP proxy.
  The owner can approve or admit machines in advance, and PROXY protocol support can follow once a deployment needs it.
- **Deleting a label cannot be undone** — likelihood: low, impact: medium.
  The delete drops delegations, queued mail, and the last bound user. Mitigation: it works only on a label that was
  already forgotten, and it prints what it removed.
- **An expired label strands stored addresses** — likelihood: medium, impact: low.
  An address that names an expired label fails with the unknown-label error. Accepted: an unapproved label can neither
  send nor receive mail, and the same machine derives the same label when it registers again.
- **Another host takes an expired label** — likelihood: medium, impact: low.
  A label carries 44 bits, and only its stored row or a tombstone detects a collision. The search takes minutes on one
  graphics card. Once an unapproved label expires or is evicted, a host can take it, and lease addresses that named it
  resolve to that host. The real machine then gets a visible conflict. Accepted by the user: the label held no authority,
  ADR-05's carve-out releases it, the new label is unapproved too, and the owner recovers with a forget and a delete. A
  deleted label is covered by its tombstone, until a second delete clears it or a rollback drops it. See "ADR
  Deviations". Amended 2026-12-23; see Decision Log.
- **A rollback drops tombstones** — likelihood: low, impact: low.
  A broker rolled back to an older version drops the tombstone field on its next write. Mitigation: a delete also keeps
  a minimal row, which an older broker honors as a collision until the same machine registers again. The row does not
  help a deleted label whose machine already registered again. That label can later expire or be evicted with nothing
  left, or has already done so and is free at once. The owner can read the `tombstones` field of the store file before a
  rollback to see which labels are exposed. Amended 2026-12-23; see Decision Log.
- **A store near its byte bounds makes every write slow** — likelihood: low, impact: medium.
  Each write rewrites the whole store under one lock. One commit took 217 ms with 125 MiB of results in a probe, and
  the write rates then keep the lock held most of the time. A flood must first fill the budgets. The owner can block the
  source at the network. Stored results expire after 7 days.
- **Many accounts at the identity provider write on every sign-in** — likelihood: low, impact: low.
  Each new person writes the store once. More than 1,000 accounts signing in in turn evict each other and write every
  time, since no decision limits the sign-in callback. The owner can limit at the provider who may sign in.
- **Snapshots held in memory can exhaust the broker** — likelihood: low, impact: high.
  The broker keeps each node's last snapshot in memory, and a snapshot's body may be 8 MiB. No count or byte limit
  applies to it. One snapshot of the smallest entries held about 45 MiB of memory in a probe, so 500 unapproved labels
  could hold about 22 GiB. With ordinary records it is about 4 GiB. A restart frees it. The owner can block the source
  at the network.
- **A flood locks people out of the sign-in page** — likelihood: low, impact: medium.
  About 200 sign-in starts a second push a real sign-in out of the capped map before the person returns. It needs OIDC
  to be configured. Accepted by the user: the cap bounds memory, and a lockout lasts only while the flood does.

## Milestones

### M1: Cap and expire unapproved labels

**Status:** DONE

- Registering more new machine IDs than the cap leaves the number of unapproved labels at the cap
- A registration or pairing whose field is over its size limit is refused, with no store write
- An idle unapproved label expires, and its node, label, pin, pairing code, and lapsed lease records are gone
- An eviction also drops the label's in-memory state, and a refused registration leaves none
- A pinned, awaited, or forgotten label survives both expiry and a flood
- A label with an open stream or a live lease survives both expiry and a flood. One with only a lapsed lease does not
- A node connected for longer than the expiry period keeps its label, also across a broker restart and the first start
  after the upgrade
- `nitipan broker bindings` shows the time of last contact for a connected node
- A node that opens and closes its stream in a loop causes no store write
- Last-contact times reach the store in at most one commit per save interval, besides writes made for other reasons
- Nothing expires or is evicted during the grace after the broker starts or its host wakes from sleep
- A node that stayed connected for weeks and went offline just before the upgrade keeps its label for a full expiry
  period after the first start
- While the cap is full of labels that cannot be evicted, a node approved in advance registers, and a coworker pairs a
  node that was only admitted
- The refusal at the cap says how to approve or admit the node
- `nitipan broker approve <fingerprint>` pins at once a key that one label already holds, whether pending or held by a
  connected node. It refuses and lists the labels when several hold the key
- A label-less approval or admission never applies to a label whose node is registered under another key. A refused
  match stays waiting and `pending` shows why
- An admission survives the eviction of the label it let in. The same key under another machine ID is held to the cap,
  whether it was admitted or approved
- `nitipan broker withdraw <fingerprint>` removes both kinds of label-less entry and prints what it removed
- A new command sent to a broker that does not know it says the broker must be restarted. A "not found" that carries
  the broker's error body, such as an unknown label, is reported as that error
- The comment on the pending-key cap says what that cap bounds
- An admitted node that loses its stream before it is paired registers again past the cap, with no second admission
- A store that holds more unapproved labels than the cap at upgrade loses only labels that nothing protects. The count may
  stay above the cap until enough labels go idle
- An older broker starts on a store with approvals and admissions in advance, and treats those machines as unapproved
- `docs/operations/broker.md` records the exception to the store version rule. It names each new optional field, the
  advance approvals and admissions, the first-start stamp, and the tombstones, with what a rollback does to each

Amended 2026-12-23; see Decision Log.

**As built:**

- Found and fixed: a node handler checked the node's key before it took the broker's lock. A claim, release, break,
  fence report, or mail report in flight across a `forget` still wrote the store, and other calls rebuilt the node's
  in-memory state. Every node write now checks the key again under the lock
- Event IDs are numbered across the whole broker. Numbering per node would reuse an ID after an eviction, and a node
  that stayed up would ack the new event without handling it
- An expired or evicted label's stored request results stay until they expire on their own. M3 removes them with the
  label
- The check on a key under another machine ID now covers only the cap. The limits half moved to M2. See the Decision Log
  entry of 2026-12-23
- A label that holds a delegation is never expired or evicted, like a label with a live lease. A user can delegate to
  a label nobody approved, and the delegation takes effect once the label is bound. ADR-08 lets only a proof remove
  it. See the Decision Log entry of 2026-12-23
- A forget clears the label from every refused entry
- Found and fixed: the 30-day drop removed the lapsed leases of a coworker's machine that the broker refused while
  cross-user features were off. The drop now skips that label. It also waits one lease term after the features go from
  off to on. See the Decision Log entry of 2026-12-23
- This milestone added the tombstone field and its reader. M4 writes it. The broker refuses a colliding registration
  against a tombstone or a minimal row, and neither counts toward the cap
- The older-broker check reads and rewrites the store as an older build would. No test runs an older binary
- Measured under the race detector: the broker tests take 35 to 47 s across full runs, against 27 s for that package alone before the
  new tests. The CLI tests take 209 s

### M2: Rate-limit registrations

**Status:** DONE

- A host over its limit is refused, and the refusal causes no store write
- Repeating a registered, unapproved key is held to the same limits as a new key. So is rotating many registered keys, and
  presenting one registered key with new machine IDs
- An approved key, a key approved in advance, and an admitted key register while every limit is used up
- The global ceiling holds against many source addresses
- The table of sources is bounded, and IPv6 addresses count by prefix
- After a restart, every unapproved label up to the cap, spread across sources, registers again within one lease term
- A registration that changes nothing stored, such as a repeat by an unapproved node, causes no store write. The order
  in which pending keys are evicted, by first or by last presentation, is stated and tested. A last-presentation time is
  kept in memory or saved in batches, like last contact
- A node the broker refuses with `forbidden` pings after the refusal and registers again only once the ping succeeds or
  answers that its key is unknown. That is an unpaired node while cross-user features are on, and also a node bound to
  another user while they are off. A refused ping does not count as last contact
- While a pairing code is unexpired, an unpaired node keeps registering. From the pairing call on, a flood below the
  global ceiling does not evict it before the coworker finishes pairing
- The node times its pairing window from a reading taken before the pairing call, so an offset between the node's clock
  and the broker's cannot lengthen it. A backward step of the node's clock can, and no window stays open more than the
  code's lifetime ahead of that clock
- A refusal of a whole call uses an existing error code
- Behind a trusted proxy, two hosts count as two sources. A forwarded header on a connection from outside the trusted
  ranges is ignored
- Several forwarded header lines are read in order, an entry with a port is parsed, and an entry that does not parse
  counts as the proxy's own address
- `docs/operations/broker.md` describes `trusted_proxies`, and says the proxy must append to the forwarded header. It
  names every hop the list must hold for a supported ingress, such as both the front end and the load balancer of GKE's
  HTTP(S) load balancer
- The same key under another machine ID is held to the limits, whether it was admitted or approved

Amended 2026-12-23; see Decision Log.

**As built:**

- A refusal over a limit is status 429 with the existing code `unavailable` and a `Retry-After` header. The node treats
  401, 403, and 404 specially, and some ingresses retry a 503
- The broker logs refusals as a count with the latest source, from the sweeper
- Each label holds at most 8 pending keys. The one presented longest ago is evicted. A repeat's presentation time is
  held in memory and saved with the next store write or batched save, so a crash loses at most one save interval of it
- A mail report that changes nothing writes nothing, since a node sends one on each reconnect
- Found and fixed: each wake and keepalive of a mail stream rewrote the whole store when there was nothing to send
- Found and fixed: the executable check ran only inside a session, so a node the broker refused or could not be reached
  by never restarted on an upgrade
- The pairing lifetime and the node's longest backoff are shared by both ends, so the broker's limit rules can be tested
- The restart and flood checks are tested with a seeded store. The flood test scales the label cap and the global limit
  down tenfold. A rule test on the default values holds their relation
- A waiting node logs a ping that fails for any reason but the refused scope, once for each new failure
- A rekey goes on when the pairing window cannot be removed, and warns
- The reconnect pause is injected, so the waiting-mode tests step it and wait on no backoff
- The pairing window file sits where a session can write. The node reads it only when it is a small regular file, so a
  pipe or a device planted there cannot block or grow the node
- Measured under the race detector, in one `make ci`: the broker tests take 40 s, the node tests 40 s, and the CLI tests
  205 s

### M3: Bound what an unapproved node can store

**Status:** DONE

- A claim with a field over its size limit is refused with no store write, from an approved node too
- A claim with a 4 KiB path is accepted
- The largest claims nitipan writes on real repos are measured before the values are set, and fit the limits with room.
  A value that does not fit changes through the Decision Log before M3 lands
- Tests check the rules in "Limits are constants with stated rules"
- An unapproved node that keeps claiming stops at its lease and result counts
- A mirrored lease with a field over its limit, or a result over its total size, never reaches the store
- An unapproved label stops at its byte budget, and the refusal names the budget
- An expired or evicted label's stored results are gone, and a late retry from it runs again
- A release that ends a held lease, a snapshot, and a heartbeat go through while every count and rate is used up
- An unapproved node that repeats claims, releases, breaks, fence reports, pairing, or mail reports is held to its rate
- A renewal within its term is never refused by a limit, so a live lease is not lost to one. A renew call that also revives
  a lapsed lease over the limit still renews the live ones
- A renewal whose liveness is not a known value is refused
- A revival refused by a limit is not answered as not found or ended, since a node drops its lease on either answer
- Taken and ended leases count toward the lease count until their node acks them
- An approved node is held to no count or rate
- A newer node that gets the new result code for a refused renewal item keeps the lease and tells its holder why

**As built:**

- A size refusal is status 413 with the code `too_large`. A release and a break are never refused for a holder's size.
  They cut the holder text they store. `acquire`, `advertise`, and `request` refuse a `--name` over 256 bytes before
  they take anything
- A release that finds nothing is answered `not_found` past a count or the budget, and its result is not stored. The
  rate still applies to it
- Found and fixed: a claim under another node's lease ID replaced that lease once the first result had expired. It is now
  refused with status 409 and code `bad_request`
- A count or byte refusal is 429 `unavailable` that names the
  limit and `approve`, with no `Retry-After`. A rate refusal is 429 `unavailable` with `Retry-After`
- A node is held to the counts, the budget, and the rate unless its label is pinned to its key. Admission does not count
- A count or budget is judged on the state the change would leave, from that node's rows alone. A call that raises none
  of them passes, so a node already over one can still give leases up
- The new renewal code is `not_renewed`. The node keeps the lease and writes one notice for each revision of it. `renew`
  and a push's lease check report that they could not verify
- A node acks an end fact that has no sidecar, so the fact cannot count against its label for ever
- A limited node's release of a held lease, and its snapshot that drops a lease, take from the rate and are never
  refused by it. A release that ends another node's lease, or ends nothing, is limited
- A stored result over its limit loses overlaps first, then keeps only the IDs of other leases, then has its message
  and its lease's text cut, and last lists fewer other leases
- A mirrored lease with an oversize field is kept as a lease the broker cannot read. One with an oversize ID is dropped
- A mail ack's reason is cut and not refused
- Found and fixed: the queue of lease events had no bound for a node that never opens a stream. A newer state of a
  lease now replaces the queued one. A lapsed lease that is removed, and an end fact that its node removes, take their
  events with them
- Found and fixed: a node's break that cleared its own end fact dropped the queued event while the node may not have
  heard it. The node now tells the holder from the reply to the break
- Removing a label also removes its nodes' stored results
- The claim sizes are measured in the broker's tests. Two environment variables add checkouts and fixture repos
- Found and fixed: a registration's node version had no length limit, and the broker logged it whole
- Measured under the race detector, in one `make ci`: the broker tests take 51 s, the node tests 39 s, and the CLI tests
  222 s

### M4: Delete a forgotten label

**Status:** DONE

- Deleting a label that is not forgotten is refused, and the error says to forget it first. A label with only a minimal
  row or a tombstone is the exception, and deleting it removes them
- After a delete and a rollback to an older broker, a different machine that derives the label is still refused while
  the delete's minimal row is all the broker holds for it, until the same machine registers on the older broker. The
  reservation is lost in the other rollback states that "ADR Deviations" lists. Amended 2026-12-23; see Decision Log.
- A delete bounces queued mail to its senders, ends the label's leases, and drops its delegations in one store write
- Mail the label sent is still delivered after a delete. When it later fails, no bounce is queued for the label
- A delete also removes the label's sessions, binding, pairing code, node record, pin, and lease rows, closes any open
  stream, and drops its queued events
- Mail the label sent to itself leaves no bounce behind
- The command prints each lease it ended, how much mail and how many delegations it removed, and any awaited approval it
  discarded
- The same machine registers again as an unapproved, unbound label with no delegation
- No node route and no handoff kind reaches the delete
- After a delete, a different machine ID or uid that derives the label is refused. The tombstone survives the same
  machine registering again and that label later expiring
- After a delete, no lease, end fact, or lapsed lease names the label
- NIT-004 and NIT-007 carry "Superseded in part by NIT-011; see Decision Log" markers and their log entries

**As built:**

- The command is `nitipan broker delete <label>`, on an admin route of its own, so an older broker answers that it does
  not know it
- A label that is not forgotten is refused with status 400. A label the broker does not hold is 404
- The minimal row and the tombstone are written for a delete of a forgotten label. A delete of a label that only one of
  them holds removes both, and says another machine may take it
- A minimal row or a tombstone reads as an unknown label to address validation, `pending`, `approve`, and `forget`
- Leases end with no end fact. Mail already read or bounced stays for its usual retention
- A held message bounces with "the recipient's machine was deleted from the broker"
- A grant of a delegation to an unknown label is refused, and the sign-in page answers 404 with the reason
- The refusal of a colliding registration against a deleted label names `nitipan broker delete <label>`
- A tombstone records the label derivation version
- The unknown-label errors say the broker does not know the label, which is true of a deleted one too
- Found and fixed: a mail status request from a node removed during the request could answer for a message that names no
  sender
- NIT-006 carries the marker too
- Measured under the race detector: the broker tests take 53 s, the node tests 40 s, and the CLI tests 227 s

### M5: Bound the sign-in page

**Status:** DONE

- Signing in as more new people than the cap leaves the pending admissions at the cap, without the oldest
- A pending admission expires
- The sign-in page's answer to a person who is not admitted shows their issuer and sub, which `nitipan broker admit`
  needs
- `nitipan broker admit` admits a person whose pending record expired or was evicted
- A sign-in by someone already pending causes no store write
- Starting more sign-ins than the cap leaves the unfinished sign-ins at the cap, and a new sign-in still starts

**As built:**

- Found and fixed: a repeat sign-in by a pending person rewrote the store. See
  `spec/bugs/20261221-pending-admission-rewrites-store.md`
- The page shows a person who is not admitted their issuer, sub, and email as text, and builds no command from them
- Each new person still writes the store once. More people than the cap, signing in in turn, write every time. No
  decision limits the sign-in callback
- A person who is not admitted gives up their unfinished sign-in at the callback. Every other one counts, a finished one
  whose form is not submitted included
- At the cap, an unfinished sign-in goes before a finished one. See the Decision Log entry of 2026-12-23
- Unfinished sign-ins expire on the broker's clock, at each start and sweep. The timer that ran for them never ended,
  and a callback never checked the expiry
- Found and fixed: two callbacks with one state could both exchange the code
- Found and fixed: each form submit, which needs no login, compared its token with every sign-in held. The token is now
  looked up. No test fails on the old cost
- `admit` after a lost record already worked, and now has its test
- `nitipan broker admissions` still prints the identity provider's text to the terminal as sent, control characters
  included. See `spec/bugs/20261223-broker-commands-print-control-characters.md`
- NIT-006 took a "Superseded in part by NIT-011" marker on "Identity mechanism"
- The bug's repro is a test. It leaves every record but the plain-HTTP marks at the label cap
- Measured under the race detector: across three `make ci` runs, the broker tests take 51 to 76 s, the node tests 38 to
  39 s, and the CLI tests 213 to 264 s

## Decision Log

- 2026-12-20: Drafted from the bug report. The user chose the cap with expiry and approval in advance, the node-side
  exposure report, the per-source and global rate limits, and the delete that settles what names the label.
- 2026-12-20: The user approved three constraints with the outline. Expiry and eviction never touch a pinned, awaited, or
  forgotten label. Last seen means last contact. A missing exposure report reads as unknown.
- 2026-12-20: A design critique found that some reasons behind the user's choices were false, so the user was asked again.
  - Marks on keys are never pruned. The earlier choice had the node report its key's exposure and the broker prune. A key
    read on a plain hop could still be made to look clean. The exposure report, its milestone, and its skew rules went
    with it.
  - Only approved keys are exempt from the rate limit. The earlier choice exempted every registered key.
  - Only a live lease protects an unapproved label. The earlier choice said any lease or mail. An unapproved label can
    neither send nor receive mail, so the mail rule is gone.
- 2026-12-20 (addition): The user added field size limits and admission past the cap without approval.
- 2026-12-20 (addition): The user extended the delete to mail the label sent.
- 2026-12-20 (new-proposal): The skew behavior follows from keeping the wire format unchanged.
- 2026-12-20: A second critique pass showed that a host could get around a limit for each registered key, and that an
  admitted key was not exempt. The user chose one rule for all unapproved keys. Approved and admitted keys are exempt.
- 2026-12-20 (addition): The user added bounds on what an unapproved node can store after it registers, in size, count,
  and rate. This widens the proposal beyond registration. It settles the open question about other unapproved writes.
- 2026-12-20: The user chose to keep the store at version 2.0, as an exception to the store's version rule.
- 2026-12-20 (new-proposal, override pending): A third critique pass found two ways past the settled limits. Mirrored text
  and results left by rotated labels still grow the store. An admitted key is exempt under any machine ID. Each
  recommendation is recorded under the user's decision, which stays as written. Other findings became milestone checks.
- 2026-12-20 (new-proposal, override pending): A closing check found two defects in those edits. A length limit does not
  bound the number of mirrored leases in a result. Two milestone checks exempted releases and snapshots from a limit the
  user applied to every call. The override now covers both, and the two checks are gone. A third, on the text a break or
  release records, is gone too, since it rested on the override. No critique pass has checked this last change. If the
  user accepts the override, M3 gains checks for it, and its check that a result outlives its label is dropped.
- 2026-12-20: Review start: 4 milestones, 11 settled decisions, 10 risks, no `Live after` lines or row gates, no
  out-of-scope statements; the user asked for an autonomous review of every open question. Baseline is the commit "spec:
  correct the pending override on what an unapproved node can store". The premise holds: registration writes node,
  label, pending-key, and scheme records with no cap, as the bug's repro shows.
- 2026-12-21 (autonomous): An ADR check found that removing a label's row lets another host take the label, which ADR-05
  forbids. It became the open question "Does removing a label's row reuse an identifier?"
- 2026-12-21 (autonomous): Delete is a new command, `nitipan broker delete <label>`. A flag on `forget` would either drop
  the refusal of a label that is not forgotten or contradict its own name.
- 2026-12-21 (autonomous): Last contact is kept in memory and saved in batches, at most once per save interval. Expiry
  waits out the existing start and wake grace, and the first start after the upgrade stamps every label. No save on
  stream close, since a node could force writes with it.
- 2026-12-21 (autonomous, addition): The broker reads a node's source address from `X-Forwarded-For` only on
  connections from a configured `trusted_proxies` range. The address feeds rate limits only. This adds a config field
  and a trust rule.
- 2026-12-21 (autonomous, addition): The sign-in page is bounded. Pending admissions get a cap and an expiry, and a
  repeat sign-in writes nothing. These are in the cited bug. Unfinished sign-ins get a cap in memory, which is an
  addition. Each cap evicts the oldest entry, so a flood costs a retry and not a lockout. This adds M5.
- 2026-12-21 (autonomous): Owner commands for a machine not yet registered: `approve <fingerprint>` and
  `admit-machine <fingerprint>`, listed by `pending` and removed by `withdraw <fingerprint>`. A label-less entry never
  applies to a label held under another key. The critic preferred tying each to one machine, which narrows the user's
  decisions, so it went into pending overrides on "Admission past the cap" and "Registration rate limit".
- 2026-12-21 (autonomous): Limits are constants that default the broker's Go config, with tested rules tying the
  registration rates to the label cap and the lease term. A byte budget per unapproved label went into the pending
  override on "What an unapproved node can store", since it adds a kind of limit to the user's decision.
- 2026-12-21 (autonomous): A deleted label leaves a tombstone, so another machine cannot take it. Expired and evicted
  labels leave none, recorded under ADR Deviations. A minimal row that also survives a rollback went into a pending
  override on "Deleting a forgotten label". A carve-out in ADR-05 waits for the user.
- 2026-12-21 (autonomous): The sign-in cap's claim that a flood costs only a retry was false. About 200 starts a second
  lock people out. The text now says so, and the cap stays as a memory bound. Whether to do more for unfinished
  sign-ins, an addition, goes to the user as a growth question.
- 2026-12-21 (autonomous): Risks re-rated. A collision search takes minutes, not a cost that makes it unlikely. New
  risks: a rollback drops tombstones, and a flood locks people out of sign-in.
- 2026-12-21 (autonomous): The whole-proposal pass found that an unpaired node registers twice a minute while
  cross-user features are on, which the limits do not budget for. It became the open question "How does an unpaired
  node wait while cross-user features are on?"
- 2026-12-21 (autonomous): The whole-proposal pass found these, now fixed. The Summary promised a byte bound the
  decisions lack, and an M3 check asked for a stated size. Both now say what the decisions deliver, and the byte budget
  stays in the pending override. "Version skew" covered only the node, so it was amended to cover the CLI against an
  older broker, with a route of its own for each new command, and to require that a refusal is an error status. Two
  risks were added: a host can fill the cap with connected labels, and NIT-012 may drop its HTTP ingress. The size-limit
  risk now says approval does not lift a size limit. Six findings became checks on M1, M2, M3, M4, and M5.
- 2026-12-21 (autonomous): An unpaired node pings after a refusal and registers again only once the ping succeeds or
  the key is unknown. It is a node-only change. Converged in one pass, on an option the critic added.
- 2026-12-21 (autonomous): A re-check found three defects in the fixes. The "always an error status" rule contradicted
  M3's refusal of one renewal item, so "Version skew" now adds one result code and covers older nodes. NIT-012 does not
  settle on an HTTP ingress, so the ingress risk and the reason against the PROXY protocol were restated. The pending
  override on "Deleting a forgotten label" overstated what survives a rollback. It now says the row protects only until
  the same machine registers again. Four findings became checks on M1, M2, M3, and M5.
- 2026-12-21 (autonomous): The last proposal-loop pass found two more defects, now fixed. The reason against the PROXY
  protocol said NIT-012's base ships an Ingress, which is false. It now rests on NIT-012 naming an ingress controller.
  Pinging froze an unpaired machine's last contact, so a flood would evict it first and lose its pairing code. The node
  now keeps registering while a pairing code is unexpired. Three findings became checks on M2 and M3.
- 2026-12-21 (autonomous): The closing re-check confirmed the restated reason against the PROXY protocol. It found that
  the pairing window leaves a gap of up to 30 seconds after `nitipan node pair`, before the node's next retry, in which
  a flood can still evict the waiting machine. A closing re-check's design findings go to the user, so it waits for the
  review gate. Two findings became checks on M2.
- 2026-12-21: Review gate, first call. The user chose tombstones for deleted labels with a general carve-out in ADR-05
  for identities that never held authority. The user kept the unpaired node's ping and pairing window, kept the
  unfinished sign-in cap as a memory bound and accepted the lockout risk, and made a successful pairing call count as
  last contact.
- 2026-12-21: Review gate, second call. The user scoped the exemptions in "Registration rate limit" and "Admission past
  the cap" to one machine, replacing their decisions of 2026-12-20 that exempted a key under any machine ID. The user
  also took the limit on every stored text field and result size, and the removal of a label's results with the label.
- 2026-12-21: The user left the remaining correctness fixes to the review, without being asked each one. Taken as
  recommended: a release that ends a held lease, a snapshot, and a heartbeat are never refused by a limit. Each
  unapproved label gets a byte budget. A delete keeps a minimal row, and `delete` may clear a minimal row or tombstone.
  Earlier, results counted against their label for 7 days, every writing call was limited, and a delete removed the
  row.
- 2026-12-21: ADR-05 amended as the user chose. Its Decision and Rationale became principles P1 to P5, and C1 releases an
  identity whose record never held authority. No decision in this proposal earns a new ADR: the limits and commands
  shape one component, and the identifier rule is ADR-05's.
- 2026-12-21: The user accepted the proposal.
- 2026-12-23: Scheduled as NIT-011 M1-M5 in queue.md.
- 2026-12-23 (run best guess): M1's check said that the same key under another machine ID "is held to the cap and the
  limits, whether it was admitted or approved". The rate limits it names are built in M2, so M1 could not pass it. M1
  now checks the cap, and M2 gained the check for the limits.
- 2026-12-23 (run best guess): "Approving or admitting a machine before its first registration" said of a label-less
  entry that "A refused match stays waiting and shows the refusal in `pending`". It now also says that the entry ties to
  the first machine even when refused, and how long a refusal lasts. A refusal that never ended left an entry dead after
  the owner forgot the label, which the same decision says it applies to.
- 2026-12-23 (run best guess): A label that holds a delegation is never expired or evicted. "What expiry and eviction
  never touch" says that a removed label had no authority. A delegation can be granted to an unapproved label and takes
  effect at binding, and ADR-08 lets only a proof revoke it. The user's decision text is unchanged.
- 2026-12-23 (run best guess): "The broker reads a source address from trusted proxies" now says what an entry that is
  not an address, a missing header, and a header of only trusted proxies count as. The text gave only the plain case.
  Skipping a bad entry would read one the client may have written.
- 2026-12-23 (run best guess): "Limits are constants with stated rules" said "One source can register 150 times in one
  lease term". It holds only when the instant the term ends counts, which it now says. The first rule said nothing about
  sources, and a full cap behind one untrusted address cannot return in one term, so it and M2's restart check now say
  "across sources". A rule was added: the global burst plus 30 seconds of refill is below the label cap. The
  pairing flood check depends on it.
- 2026-12-23 (run best guess): M2's check said "The node ends its pairing window no later than the broker's code expiry,
  so a clock difference can only shorten it". The node's window is timed by its wall clock, so a backward step of that
  clock lengthens it. The check now says what holds.
- 2026-12-23 (run best guess): "Approving or admitting a machine before its first registration" says an entry is tied to
  the first machine that presents its key, also when refused. A registration refused by the rate limit writes nothing,
  so it ties nothing. Only a match that is not exempt reaches the limit.
- 2026-12-23 (run best guess): M2's check said "While cross-user features are on, an unpaired node pings after a refusal
  and registers again only once the ping succeeds or answers that its key is unknown". The broker refuses with the same
  `forbidden` code an unbound label while the features are on and another user's label while they are off. The node
  cannot tell them apart and waits on both. The text of "An unpaired node pings instead of registering again" is the
  user's and is unchanged.
- 2026-12-23: Claim sizes measured before the limits were set. Sizes are bytes of marshaled JSON, from the derivation
  nitipan runs, with case folding and normalization on. The measurement is in `internal/broker/claim_measure_test.go`.

  | Claim | Entries | Claim | Stored result |
  |-------|---------|-------|---------------|
  | nitipan, whole checkout | 1 | 542 | 706 |
  | nitipan, every top-level entry | 21 | 2,679 | 2,841 |
  | nitipan, every top-level entry, 4 KiB description | 21 | 6,766 | 6,932 |
  | A second, larger checkout, whole | 1 | 585 | 749 |
  | The same, every top-level entry | 40 | 6,452 | 6,617 |
  | The same, every top-level entry, 4 KiB description | 40 | 10,539 | 10,705 |
  | Fixture: 16 root commits | 1 | 1,187 | 1,352 |
  | Fixture: 256 root commits | 1 | 11,507 | 11,668 |
  | Fixture: 256 short paths | 256 | 30,907 | 31,075 |
  | Fixture: 320 short paths | 320 | 38,523 | 38,688 |
  | Fixture: 384 short paths | 384 | 46,139 | 46,309 |
  | Fixture: 128 submodules | 129 | 13,214 | 13,378 |
  | Fixture: nested 4 superprojects deep | 5 | 1,024 | 1,186 |
  | Fixture: 8 roots, 20 submodules, 16 paths | 16 | 7,163 | 7,328 |
  | Fixture: SHA-256, 16 roots | 1 | 1,571 | 1,732 |
  | Fixture: one path of 4,095 bytes | 1 | 4,637 | 4,803 |

  A short path costs about 120 bytes, a submodule about 100, and a SHA-1 root about 43 in each entry that lists it.
- 2026-12-23 (run best guess): The whole-claim limit drops from 256 KiB to 32 KiB. The largest measured claim on a real
  checkout is about 10 KiB. A claim of 256 KiB would not fit one stored result of 64 KiB, or the byte budget of 256 KiB
  more than once. The limit binds approved nodes too. The shapes that cross it are about 270 short paths in one claim,
  or about 320 submodules. The refusal says to claim fewer paths at once, which does not help a claim of one checkout
  that holds that many submodules. The limit of 1,024 entries stays, though the whole claim is reached first. The stored result and the budget keep their
  values. Two rules were added for them.
- 2026-12-23 (run best guess): The limits table gained the root commits of an entry, the holder fields, the user acted
  for, the sending agent, the anchor, a mirrored lease's ID, a mail ack's reason, an expired message's body, and the node
  version. Each is node text the store or the log keeps. "Field size limits" is the user's decision and is unchanged. A
  mail ack's reason is cut, since a node acks on its stream's handler, where a refusal ends the session. The run plan gave
  a holder field 4 KiB or the field's existing cap. It is 256 bytes, since the text lands on another node's lease as who
  took or ended it.
- 2026-12-23 (run best guess): "Limits are constants with stated rules" said the byte budget bounds what unapproved labels
  hold to about 125 MiB. It now names what can pass it. The snapshot rule now says that it counts one writing snapshot from
  each node in a lease term. A node sends a snapshot on each local change, so only one that drops a lease draws on the
  rate. It is never refused.
- 2026-12-23 (run best guess): "What an unapproved node can store" says a release that ends a held lease is never refused.
  A release can also end another node's lease that the caller's user may end. That one is limited, as is a release that
  ends nothing. The text is the user's and is unchanged.
- 2026-12-23 (run best guess): That decision also says a stored result has a total size limit, and that a replay may then
  list fewer overlaps. Overlaps alone do not bound a result, since it can list other leases and name their holders. A
  result over the limit loses overlaps first, then keeps only the IDs of other leases, then has its message and its own
  lease's text cut, and last lists fewer other leases. The text is the user's and is unchanged.
- 2026-12-23 (run best guess): A mirrored lease with an oversize field is kept as a lease the broker cannot read, under
  its ID, and the snapshot is accepted. One whose ID is itself over 64 bytes is dropped. No claim can anchor on it,
  since a claim's anchor has the same limit.
- 2026-12-23 (run best guess): "Version skew" gained the older CLI. It reads `not_renewed` as a lease the broker has no
  record of. It also gained the older unapproved node's end fact whose sidecar is missing, which counts until the node
  upgrades.
- 2026-12-23 (run best guess): The count of stored results per unapproved label rose from 64 to 1,024, and left the lease
  count at 64. A count of 64 stopped a node at about 32 claim and release pairs in 7 days, while those used under a fifth
  of the byte budget. The byte budget now binds first for small claims. A rule was added for it. The risk "Mirrored text
  and rotated labels" now states what the new count and the sizes alone would allow.
- 2026-12-23 (run best guess): A release or a break is not refused for the size of a holder field. It cuts the text. A
  refused one would leave a lease claimed before the limit held for ever.
- 2026-12-23 (run best guess): A release that ends nothing is answered without a stored result past a count or the budget.
  A node whose release was refused would ask again on every pass. "What an unapproved node can store" says such a release
  stays limited, and the rate still limits it. The text is the user's and is unchanged.
- 2026-12-23 (run best guess): "Deleting a forgotten label" clears a label that has only a minimal row or a tombstone,
  as the user decided. ADR-05 C1 keeps an identity reserved once it held authority, and a deleted label may have held
  it, through an approval or a delegation. No carve-out covers the clear. "ADR Deviations" gained an entry for it. The clear runs the whole removal, so the next machine inherits
  nothing. A label that was deleted and then registered again is a label in use, and is refused until it is forgotten.
  The text is the user's and is unchanged.
- 2026-12-23 (run best guess): That decision says the minimal row "holds only the machine ID and uid". A label record
  always writes its other fields too. The row keeps the label derivation beside the machine ID and uid, and leaves the
  rest empty. The text is the user's and is unchanged.
- 2026-12-23 (run best guess): "Ends its leases" removes the lease rows and records no end fact. A fact would name the
  deleted label. Another node's end fact may still mention it in free text. A node that still holds such a lease gets
  "not found" at its next renewal, and tells the holder. The text is the user's and is unchanged.
- 2026-12-23 (run best guess): A delete also discards an approval that was made by fingerprint and is tied to the
  label's machine, and prints it. Otherwise the machine would register again approved. Approvals that no machine has
  presented, and machine admissions, stay.
- 2026-12-23 (run best guess, addition): A delegation is refused for a label the broker does not know, which includes a deleted
  one. A delegation outlives a registration, so it would pass to whatever registers under the label next. This also
  refuses a label the broker has never seen, which was accepted before. No documented flow delegates before the node
  runs. The Impacts entry for NIT-006 now says so.
- 2026-12-23 (run best guess): NIT-004, NIT-006, and NIT-007 took "Superseded in part by NIT-011" markers. NIT-006 took one because its
  text on what a forgotten label keeps no longer holds for a deleted one.
- 2026-12-23 (run best guess): A rollback after a delete can end the reservation. The older broker drops the tombstone,
  and the same machine registering there turns the minimal row into an ordinary unapproved row. The newer broker cannot
  tell it apart, so no code changed. "ADR Deviations" records the path. The risk "Another host takes an expired label"
  said "A deleted label is covered by its tombstone", with no exception. It now names both.
- 2026-12-23 (run best guess): A tombstone records the label derivation version, per ADR-05 P5. It is one optional
  field, so the store keeps its version.
- 2026-12-23 (run best guess): "The sign-in page is bounded too" said "At the cap, the oldest goes". A repeat sign-in
  writes nothing, so oldest means the earliest first sign-in, and the expiry counts from it. A person who keeps signing
  in is dropped after 30 days and listed anew at their next sign-in.
- 2026-12-23 (run best guess, addition): A pending admission whose issuer, sub, or email is over 256 bytes is not
  recorded. The identity provider chooses that text, so a cap on records alone did not bound their bytes. The limits
  table gained the row.
- 2026-12-23 (run best guess): "Unfinished sign-ins are capped as a memory bound" says "At the cap, the oldest goes".
  The broker keeps a sign-in in memory from its start until its form is submitted, and one cap counts them all. At the
  cap, the oldest unfinished sign-in goes. A finished one goes only when no unfinished one is left. A finished one
  belongs to an admitted person who has a form open, so a flood of starts from outside cannot take that form away.
  Evicting by age alone let about 34 starts a second do it to a person who took five minutes over the form. The sign-in
  of a person who is not admitted is removed at the callback. The text is the user's and is unchanged.
- 2026-12-23 (run best guess, correctness fix): "Unapproved labels are capped and expire" and "Unfinished sign-ins are
  capped as a memory bound" each gained a "Correctness fix" line, for the two places where the code is narrower than
  the text. A label that holds a delegation is never expired or evicted. At the sign-in cap, an unfinished sign-in goes
  before a finished one. Neither decision's text changed.
- 2026-12-23 (run best guess, correctness fix): "Last seen means last contact" gained a "Correctness fix" line. A
  coworker's machine that the broker refuses while cross-user features are off lost its lapsed leases after 30 days.
  The drop now skips that label. A skip alone was not enough, since a sweep or the node's own registration runs the
  drop before the contact is recorded. So the drop also waits one lease term after the features come back on. The wait
  is kept in memory, since a restart starts the grace. Recording a contact when the features come on was not chosen,
  since `bindings` would then show a contact that never happened. The text is the user's and is unchanged.
- 2026-12-23 (run best guess): A newer lease event replaces the queued one for the same lease. A node keeps the highest
  revision it is given, and only a taken or ended lease writes a notice, which is a lease's last state. An end fact that
  the broker owner clears by hand keeps its queued event, since the node may not have heard it. M3's "As built" records
  the change.
- 2026-12-23 (run best guess): Correction of fact. M1's "As built" said "Nothing writes a tombstone yet". M4 writes it.
- 2026-12-23 (run best guess): "ADR Deviations" now cites ADR-05 P2 alone for expiry and eviction, since P5 governs
  migrations. It said before "ADR-05 P2 and P5 under C1". The entry also reads a label whose delegation was revoked as
  one that never held authority. The user rules on that reading.
- 2026-12-23 (run best guess): The rollback entry under "ADR Deviations" and the risk "A rollback drops tombstones"
  named one way to lose a reservation, the same machine registering on the older broker. A probe showed two more. A row
  beside a tombstone needs no registration there, and a tombstone alone leaves nothing. Both texts now name them.
- 2026-12-23 (run best guess): Seven entries of this log appeared twice. The second copy of each was removed.
- 2026-12-23 (run best guess): "Risks" gained what the run leaves open: slow writes near the byte bounds, a write on
  each sign-in past 1,000 accounts, and the memory that snapshots hold.
- 2026-12-23 (run best guess): Amended M4's check on a delete and a rollback. It said "After a delete and a rollback to
  an older broker, a different machine that derives the label is still refused". That holds in one of the three rollback
  states that "ADR Deviations" lists, the one where the minimal row is all that is left. A probe showed the other two
  lose the reservation.
- 2026-12-23 (run best guess): Correction of fact in the third "ADR Deviations" entry. The reason now says that the
  store version stayed at 2.0. The replaced lines said: - ADR-05 P2, no carve-out: a rollback to an older broker drops
  the tombstone on that broker's first write. The newer
- 2026-12-23 (run best guess): Correction of fact in the third "ADR Deviations" entry. A row beside a tombstone stays
  reserved when the label was approved or forgotten again. Not every label in these states held authority, since a
  forget accepts a label that was never approved. The replaced lines said: registered again, becomes an ordinary
  unapproved row with no registration on the older broker. The newer broker can then expire or evict it. A tombstone
  alone, where that row had already expired or been evicted, leaves nothing, and any machine can take the label at
  once. Each such label held authority before the delete, so this breaks the first entry's "An unapproved label never
  held authority" for it. Amended 2026-12-23; see Decision Log.
- 2026-12-23 (run best guess): Correction of fact. The entry of this date on lease events said "only a taken or ended
  lease writes a notice". A live state after a lapse writes one too. The replacement of a queued event relies on no
  caller queuing a live lease.

## References

- `spec/bugs/20261220-registration-grows-store-without-bound.md`
- ADR-01: the broker never connects to a machine, so a limit only refuses or closes what a node opened
- ADR-05: an identifier is never reassigned, except under C1. "ADR Deviations" lists where a label can be reassigned
  without it: a second delete, and a rollback after a delete. "A deleted label leaves a tombstone" covers the collision
  that a removed row no longer detects
- `spec/bugs/20261221-pending-admission-rewrites-store.md`
- ADR-08: removing authority needs a proof no session can make, so delete is a broker-host command
