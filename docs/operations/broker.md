# Running the broker

The broker coordinates leases and mail across machines. One broker serves every node. This guide covers how to run it
under launchd, its config file, its store, and how to back it up, restore it, and upgrade it. To run it on Kubernetes,
see [Running the broker on Kubernetes](kubernetes.md). The config, the store, and the limits here apply there too.

For the first-time walkthrough, see [Going multi-machine](../getting-started/broker-and-nodes.md). For what the broker's
users, bindings, and grants mean, see [Broker authentication](../reference/broker-auth.md). The broker-host commands
are in [Users and access](users-and-access.md).

## How the broker runs

`nitipan broker` runs the broker in the foreground. It reads `~/.config/nitipan/broker.json`, opens its store, and
serves until it gets `SIGINT` or `SIGTERM`. It is meant to run under launchd or in the Kubernetes pod, not by hand.

The broker runs on one host that every machine can reach. Run it on a host of your own, never a hosted relay.

### Network direction

Nodes dial out to the broker. The broker never opens a connection to a machine. Everything the broker sends a machine
travels over a stream that the machine's node opened. Only the broker's address has to be reachable. No machine needs
an inbound port or a firewall rule. A machine that moves between networks reconnects from wherever it is.
[ADR-01](../../spec/adrs/ADR-01-machines-connect-out-to-broker.md) records this decision.

### The LaunchAgent

`nitipan setup broker` prints a LaunchAgent and the commands that load it. It writes nothing.

| Item       | Value                                              |
| ---------- | -------------------------------------------------- |
| Label      | `dev.nitipan.broker`                               |
| Plist path | `~/Library/LaunchAgents/dev.nitipan.broker.plist`  |
| Log        | `~/Library/Logs/nitipan/broker.log`                |
| Program    | the `nitipan` on PATH, with the argument `broker`  |

The plist sets `RunAtLoad` and `KeepAlive`, so launchd starts the broker at login and restarts it whenever it exits.
Standard output and standard error both go to the log.

The plist names the `nitipan` that PATH finds, not the path a symlink resolves to. A versioned install path would not
survive an upgrade. Run `setup broker` from a shell where `nitipan` is on PATH.

Save the plist where the output says, then load it:

```sh
mkdir -p ~/Library/Logs/nitipan
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/dev.nitipan.broker.plist
```

To stop it:

```sh
launchctl bootout gui/$(id -u)/dev.nitipan.broker
```

The printed text fills in your numeric uid and your absolute home directory in place of `$(id -u)` and `~`.

### Which OS user runs the broker

Run the broker as an OS user, or on a host, where no agent session runs. This is a hard rule, not a hardening tip.

The broker-host commands in [Users and access](users-and-access.md) reach the broker through a unix socket, the admin
socket. The broker accepts a connection on it only from its own OS user. Approving a machine and admitting a user are
acts that hand out authority. They count as proof of the person's choice only because no agent session can run them.
An agent session running as the broker's OS user on the broker host could approve its own machine.
[ADR-08](../../spec/adrs/ADR-08-broker-authority-needs-a-proof-no-session-can-make.md) records this decision.

On Kubernetes, `kubectl exec` into the broker's pod is access to the broker host. No agent session may read the
kubeconfig that can exec into that pod.

## Unapproved, for a label and for a node

The limits below use "unapproved" for two things:

- An unapproved label is one with no pinned key, no awaited fingerprint, and no forgotten mark. The label cap and the
  label expiry count these.
- An unapproved node is a node whose label is not pinned to its key. An unapproved machine means the same. The limits on
  what a node may keep and how often it may write apply to these.

A forgotten or awaited label is not an unapproved label. A node that registers under one is still unapproved until the
label is pinned to its key.

## The config file

The broker reads `~/.config/nitipan/broker.json`. The home directory comes from the user database, not from `HOME`,
because a LaunchAgent gets no shell environment.

### Ownership and permissions

The directory `~/.config/nitipan` must be owned by the OS user the broker runs as. The file must be owned by that user
or by root. A secret mounted into a container belongs to root. Neither may be writable by its group or by others. The
broker refuses to start otherwise:

```
nitipan: /Users/nitipan-broker/.config/nitipan/broker.json is writable by its group or others (mode 0664): config path is not safe to read
```

Fix it with `chmod 600 ~/.config/nitipan/broker.json` and `chmod 700 ~/.config/nitipan`. The file can hold the OIDC
client secret, so keep it at mode 0600 even though the check only refuses group and other write access.

When the file does not exist, the error names the path and says to run `nitipan setup broker`.

### Fields

| Field       | Required | Meaning                                                                                       |
| ----------- | -------- | --------------------------------------------------------------------------------------------- |
| `version`   | yes      | The config format version. It must be `1.x`, such as `"1.0"`. A bare `"1"` is refused.        |
| `listen`    | yes      | The TCP address to listen on, as `host:port`, such as `127.0.0.1:8443` or `0.0.0.0:8443`.     |
| `cert_file` | no       | The PEM certificate for TLS.                                                                  |
| `key_file`  | no       | The PEM private key for TLS.                                                                  |
| `store`     | no       | The absolute path of the store file. The default is described under "The store" below.        |
| `oidc`      | no       | The identity provider for coworkers' sign-ins. Without it, only the broker owner can use it.  |
| `trusted_proxies` | no | The addresses and CIDR ranges of the proxies in front of the broker. See "Proxies in front of the broker". |

Fields the broker does not know are ignored.

`cert_file` and `key_file` go together. With both set, the broker serves HTTPS. With neither set, it serves plain HTTP.
With only one set, the broker refuses to start with `cert_file and key_file go together`. It never falls back to plain
HTTP.

No path in the file is expanded. Write `/Users/nitipan-broker/...`, not `~/...`.

### Listen address rules

Without TLS, the broker listens only on a loopback or private address. It refuses a public address and a wildcard bind
such as `0.0.0.0:8443`, since a wildcard listens on every interface. A host name other than `localhost` counts as
public, because answering would need a DNS lookup that could change. `--insecure`, described below, lifts this rule. The
refusal reads:

```
listen address "0.0.0.0:8443" is public or a wildcard, and no certificate is configured. Set cert_file and key_file, listen on a loopback or private address, or run nitipan broker --insecure when something in front of the broker terminates TLS
```

With `cert_file` and `key_file` set, any listen address is allowed.

TLS may end at an ingress in front of the broker. The broker then listens on plain HTTP on a loopback or private
address. Each node verifies the ingress's certificate. Cross-user features have a stricter rule. They need the broker's
own listener on loopback, or serving TLS itself. See [Users and access](users-and-access.md).

`nitipan broker --insecure` lets the broker listen on any address without a certificate. Use it only when something in
front of the broker terminates TLS, and nothing else can reach the broker's port. Otherwise node credentials cross the
network in the clear. The broker logs a warning at start. The flag does not change which listeners cross-user features
accept.

### Proxies in front of the broker

Behind an ingress or a load balancer, every connection reaches the broker from the proxy's address. The broker then
counts all machines as one source for its [registration limits](#registration-limits). One noisy host delays every
unapproved machine. Name the proxies in `trusted_proxies`, so the broker reads each machine's address from the
`X-Forwarded-For` header:

```json
{"version": "1.0", "listen": "10.0.0.5:8443", "trusted_proxies": ["10.4.0.0/14", "192.0.2.10"]}
```

Each entry is a CIDR range or one address. The broker refuses to start on an entry that is neither, and names every
such entry.

When a connection comes from a listed address, the broker reads every `X-Forwarded-For` line in order. It takes the
rightmost address that is not listed. An entry may carry a port. An entry that is not an address ends the search, and
the broker counts the connection's own address. It does the same when the header is missing or every address in it is
listed. A connection from any other address counts as itself, and its header is ignored.

The list must hold every hop between the machine and the broker, or the broker counts the first hop it does not know.
The proxy must append the address of its own client to the header. A proxy that passes the client's header through
unchanged lets a client name any source it likes. The address feeds the limits only. It never decides what a machine
may do, since anything inside a listed range can set the header.

For an ingress controller that terminates TLS, list the addresses its pods connect from. List every proxy in front of
the controller too. Check that the controller appends to the header, or replaces it with its client's address.

GKE's HTTP(S) load balancer has two hops, and both go in the list. Google documents that it appends
`<client address>,<load balancer address>` to the header. It does not verify what comes before them. See
[Google's page on the load balancer](https://docs.cloud.google.com/load-balancing/docs/https).

- The front end, which makes the connection to the broker. For the global and classic external load balancers with
  container-native or instance group backends, Google lists `130.211.0.0/22` and `35.191.0.0/16`. A regional load
  balancer connects from its proxy-only subnet. Check the ranges on Google's page for your load balancer type.
- The load balancer's own address, which is the last entry in the header. It is the address of the forwarding rule.
  Without it the broker counts every machine as that one address.

A wrong list shows up in the log. The `registrations refused by the rate limit` line names the source of the latest
refusal. A proxy's address there means the list misses a hop. A broker older than this field ignores it, so a rollback
counts every machine behind the proxy as one source.

### The oidc block

| Field           | Required | Meaning                                                                                   |
| --------------- | -------- | ----------------------------------------------------------------------------------------- |
| `issuer`        | yes      | The provider's issuer URL. It must be `https`, except on loopback.                        |
| `client_id`     | yes      | The OAuth client ID registered with the provider. The broker does not check it at start.  |
| `client_secret` | no       | The client secret. Leave it out for a public client.                                      |
| `redirect_url`  | yes      | Where the provider sends the browser back. It must be `https`, except on loopback.        |
| `ca_file`       | no       | A PEM file of certificate authorities for a self-hosted provider. Empty uses the system roots. |

The broker serves its sign-in page at `/signin` and the provider's callback at `/callback`, on its main listener. Set
`redirect_url` to the broker's public URL with the path `/callback`. Register the same URL with the provider. Behind an
ingress, such as on Kubernetes, the public URL is the ingress's, `https://broker.example.com`, with no `:8443`.

The broker checks the `issuer` and `redirect_url` schemes and reads `ca_file` when it starts. A plain-HTTP issuer, a
missing or plain-HTTP `redirect_url` off loopback, or an unreadable `ca_file` stops the broker. The broker fetches the
provider's discovery document on the first sign-in, not at start. A provider that is down at start delays only
sign-ins. The sign-in page answers 503 until the provider can be reached. Leases, mail, and existing bindings keep
working.

The client secret lives only in this file on the broker host. No node and no agent sandbox reaches it.

### A complete example

This file loads, passes the listen check, and passes the OIDC checks. It serves TLS on every interface, keeps the store
at its default location, and lets coworkers sign in:

```json
{
  "version": "1.0",
  "listen": "0.0.0.0:8443",
  "cert_file": "/Users/nitipan-broker/.config/nitipan/tls/broker.example.com.pem",
  "key_file": "/Users/nitipan-broker/.config/nitipan/tls/broker.example.com-key.pem",
  "store": "/Users/nitipan-broker/Library/Application Support/nitipan/broker.json",
  "oidc": {
    "issuer": "https://idp.example.com",
    "client_id": "nitipan-broker",
    "client_secret": "replace-with-the-client-secret",
    "redirect_url": "https://broker.example.com:8443/callback"
  }
}
```

The smallest file that runs a broker for one user on a private network is:

```json
{"version": "1.0", "listen": "192.168.1.10:8443"}
```

A node that reaches the broker over plain HTTP gets leases but no mail. Mail needs HTTPS, from the broker itself or from
an ingress in front of it. See [Running nodes](nodes.md).

## The store

The store is one JSON file that holds all broker state. That covers live and lapsed leases, request outcomes, the
fencing token counter, the seen labels, each label's pinned key, queued mail, and the users, bindings, delegations, and
grants.

The default path is `~/Library/Application Support/nitipan/broker.json`. It shares a base name with the config file in
`~/.config/nitipan`, but the two are different files. The default is a macOS path, so a broker on Linux must set
`store`.

Each change is written through a temp file, `fsync`, `rename`, and a directory sync before the broker answers. A failed
write is fatal. The broker exits, and launchd or Kubernetes restarts it from the file on disk. At start, the broker
removes its own leftover temp file.

Files beside the store:

| File                    | Purpose                                                                                     |
| ----------------------- | ------------------------------------------------------------------------------------------- |
| `broker.json.lock`      | The flock that keeps a second broker off this store.                                        |
| `admin.sock`            | The admin socket that the broker-host commands use.                                        |
| `broker.json.v1`        | The kept 1.x store, after the upgrade to 2.0, until `nitipan broker confirm-upgrade`.       |
| `.tmp-broker.json`      | A write in progress. The broker removes a stale one at start.                               |

### Where the store may live

The store path must be absolute. The broker creates its directory with mode 0700 when it is missing.

The store must be on a local volume. The broker refuses a network share, since `fsync` there may not reach the disk:

```
/Volumes/share/nitipan is on a network volume: store path is not on a local volume
```

It also refuses a folder that a sync service owns. A sync service can hold a file back or replace it, so a write is not
durable. The broker refuses any path under `~/Library/Mobile Documents` or `~/Library/CloudStorage`. Those cover iCloud
Drive, Dropbox, Google Drive, OneDrive, and Box on current macOS. It also refuses the legacy folders directly under the
home directory: `~/Dropbox`, `~/Google Drive`, `~/OneDrive*`, `~/iCloud Drive`, `~/Box`, and `~/Box Sync`.

The check matches by path only. A sync tool pointed at an arbitrary folder is not detected. Neither is iCloud's
Desktop and Documents sync. Do not put the store in `~/Desktop` or `~/Documents` when that sync is on.

On Linux, the broker reads the filesystem type of the store's directory. It allows ext2, ext3, ext4, XFS, and Btrfs.
It refuses every other type, such as NFS, CephFS, overlay, and tmpfs:

```
/data/nitipan is on overlay, and the store needs ext4, XFS, or Btrfs: store path is not on a local volume
```

### One broker per store

The broker takes an exclusive flock on `broker.json.lock`. A second broker on the same store fails at once:

```
/Users/nitipan-broker/Library/Application Support/nitipan/broker.json: another broker holds this store
```

This usually means a broker started by hand while the LaunchAgent's broker runs. Stop one of them.

### The admin socket

The admin socket is `admin.sock` in the store's directory. The broker creates it at start with mode 0600.

- The store's directory must be owned by the broker's OS user, with no access for group or others. Otherwise the broker
  stops with an error that says to fix it with `chmod 700`.
- A file at the socket path that is not a socket stops the broker. The broker removes a stale socket itself.
- A unix socket path holds at most 103 bytes on macOS and 107 on Linux. A store in a deeply nested directory is refused
  with an error that says to use a shorter directory.
- The broker checks the peer's uid on every connection. A connection from any other OS user is closed and logged.

The broker-host commands find the socket by reading the same `broker.json` config, so they must run as the broker's OS
user. When they cannot reach it, the error says to run on the broker host, as that OS user, with the broker running.
On Kubernetes, run them in the pod with [`kubectl exec`](kubernetes.md#admin-commands).

No node route reaches the admin socket, and the broker opens no network port for it. On Kubernetes, `kubectl exec` runs
the commands inside the pod, through the API server. Whoever may exec into the pod can use the socket.

## Upgrading the store to 2.0

A broker that supports users rewrites a 1.x store as version 2.0 the first time it opens it. The upgrade binds every
pinned label to the broker owner and keeps every lease, label, key, and queued message.

Before it changes the store, the broker writes the previous file beside it as `broker.json.v1`. An older broker can
start from that file after a rollback. A rollback loses every binding, admission, delegation, and mail grant made since
the upgrade, and turns cross-user features off.

Every `nitipan broker forget` and `nitipan broker revoke-user` after the upgrade also removes the forgotten keys from
`broker.json.v1`. A rollback therefore never brings back a key you forgot.

Once you are sure you will not roll back, run on the broker host:

```sh
nitipan broker confirm-upgrade
```

It deletes `broker.json.v1` and prints `confirmed the upgrade. A rollback is now impossible.`

An older broker refuses to start on a store with a higher major version. It names both versions. A broker also refuses a
store with the same major and a higher minor, since it cannot rewrite one. Its error says to run the newer broker, or to
restore the store file from before the upgrade.

### Fields that do not raise the version

The store stays at 2.0 while the broker adds optional fields. An older 2.0 broker starts on such a store. It ignores the
fields it does not know, and drops them on its next write. A rollback therefore changes this:

| Field                | What it holds                                      | What a rollback does                                     |
| -------------------- | -------------------------------------------------- | -------------------------------------------------------- |
| `advance_approvals`  | Approvals made by fingerprint that still wait.     | They are lost. The machine is unapproved. Approve again. |
| `machine_admissions` | Machines admitted past the cap and not yet paired. | They are lost. Admit the machine again.                  |
| `contact_stamped`    | When the broker first recorded last contact.       | The next newer broker gives every label a full period.   |
| `tombstones`         | Machines whose deleted labels stay theirs.         | They are lost. Some labels stay held for a while.         |

A deleted label is then held only by what its row still says:

- The machine has not registered again. A small row holds the label until that machine registers on the older broker.
  The label is then an ordinary unapproved one.
- The machine registered again before the rollback. The label is already an ordinary unapproved one. It needs no
  registration on the older broker.
- The machine registered again, and the label then expired or was evicted. Nothing is left, and any machine can take
  the label at once.

Back on the newer broker, an ordinary unapproved label can expire or be evicted, and another machine can then take it.

An older broker also neither caps nor expires unapproved labels.

## Unapproved labels

Any host that reaches the broker can make an [unapproved label](#unapproved-for-a-label-and-for-a-node), so the broker
bounds them:

- It holds at most 500 unapproved labels. A new label past that evicts the one that was out of contact the longest. A
  store that already holds more than 500 at the upgrade loses every excess label that nothing protects, all at once, on
  the first new label.
- It removes an unapproved label after 90 days with no contact.
- It never evicts or expires a label with a live lease, an open event stream, or a delegation. A lapsed lease does not
  protect one. A delegation is authority a user granted by signing in, so only that user or a broker-host command
  removes it.
- It evicts and expires nothing for one lease term after it starts or the host wakes, so that connected nodes can come
  back first.

When nothing can be evicted, a registration that needs a new label is refused. The node's log shows the refusal, which
names `nitipan broker approve <fingerprint>` and `nitipan broker admit-machine <fingerprint>`. See
[Users and access](users-and-access.md). Labels the store already holds are never refused for the cap.

Removing a label removes its node, its pending keys, its pairing code, its lapsed leases, and the stored results of
its requests. The same node makes the label again when it next registers. A request it retries then runs again.

`nitipan broker delete <label>` removes a forgotten label. The broker then keeps a small row and a tombstone with its
machine ID and uid, so only that machine can make the label again. Neither counts against the limit, and neither
expires. See [Users and access](users-and-access.md).

A registration's machine ID, host name, user name, and node version are each at most 256 bytes. A pairing hash is at
most 128 bytes. A longer value is refused and nothing is stored.

The broker saves each node's last contact at most once an hour, or sooner when it writes the store for another reason.
It saves when a waiting key was last presented the same way. A registration that changes nothing else writes nothing.

## Registration limits

Every registration from a key nobody approved counts against two limits. It does not matter whether the broker has seen
the key before.

| Limit                              | Value                              |
| ---------------------------------- | ---------------------------------- |
| Registrations from one source      | 50 at once, then 1 every 3 seconds |
| Registrations from all sources     | 240 a minute, up to 240 at once    |

A source is an IPv4 address or an IPv6 `/64`. The broker remembers up to 4096 sources. Past that, further sources share
one allowance until others refill. The limits live in memory, so a restart resets them.

These machines are held to neither limit:

- A machine whose key is approved
- A machine whose fingerprint you approved in advance
- A machine you admitted with `nitipan broker admit-machine`

Each exemption covers one machine ID and uid. That is the machine you named, or the first one that presents the key.
The same key under another machine ID is limited like any other.

A registration over a limit is refused with status 429, a `Retry-After` header, and a message that names
`nitipan broker approve <fingerprint>` and `nitipan broker admit-machine <fingerprint>`. It stores nothing. The node
retries with its usual backoff. The broker logs the number of refusals about twice a minute, not one line for each.

## Storage and write limits

The broker stores text that nodes send, and it rewrites its whole store file on each change. So it bounds the size of
that text for every node. It also bounds what a node nobody approved may keep, and how often it may write.

### Field sizes

These apply to every node, approved ones included. A call over one is refused with status 413 and code `too_large`, and
nothing is stored. A release and a break are the exception for holder fields, as below.

| Field                                                              | Limit    |
| ------------------------------------------------------------------ | -------- |
| A claim's description                                              | 4 KiB    |
| A path or name in a claim                                          | 4 KiB    |
| Repo entries in one claim. The whole-claim limit is reached first  | 1,024    |
| Root commits in one repo entry, and the length of each             | 256, 64  |
| The whole claim, as JSON                                           | 32 KiB   |
| Each holder field, the user a claim acts for, and a sending agent  | 256 bytes |
| A claim's anchor ID                                                | 64 bytes |
| The body of an expired message in a node's mail report             | 64 KiB   |

A claim of a whole checkout is usually under 1 KiB, and one naming every top-level entry of a checkout with 40 of them
is about 6 KiB. A repo with hundreds of submodules, or a claim of a few hundred paths at once, can pass 32 KiB. Claim
fewer paths at once, or a path inside one submodule.

The CLI refuses a `--name` over 256 bytes before it takes anything. A lease held from before this limit can still carry
a longer name. Its wider-reach claim is refused until you set a shorter one with `nitipan advertise --name`.

Four values are cut and never refused:

- The holder fields of a release or a break are cut to 256 bytes. A refused one would leave a lease held for ever.
- The reason a node gives when it refuses a message is cut to 256 bytes.
- A mirrored machine lease with a field over 4 KiB is kept as a lease the broker cannot read, under its ID. It takes
  part in no overlap, and `whoholds` says why. One whose ID is over 64 bytes is dropped. The snapshot that carries it
  is accepted.
- The result the broker keeps for a retry is at most 64 KiB. The first answer is always whole. A retry of a longer one
  gets fewer overlaps, then other leases reduced to their IDs, then a shorter message, then the lease's own text cut,
  and last fewer other leases.

### What an unapproved node may keep

These limits apply to every [unapproved node](#unapproved-for-a-label-and-for-a-node). That includes each such machine
the broker already knew before the upgrade to these limits. `nitipan broker approve` lifts them. Admitting a machine
past the label cap does not.

| Limit per label                          | Value   |
| ---------------------------------------- | ------- |
| Leases                                   | 64      |
| Stored request results                   | 1,024   |
| Bytes of leases and results together     | 256 KiB |

A lease that was taken or ended counts until its node acks it. A result counts for the 7 days the broker keeps it. A
call past a limit is refused with status 429 and code `unavailable`. The message names the limit and
`nitipan broker approve`. It stores nothing.

A release of a lease the node holds is never refused, so it can take a node past the count of results or the byte budget.
A release that finds nothing is answered at either limit, and its result is not stored.

Claims and releases add up, and the byte budget binds first. A claim and release pair of one path from an agent session
stores about 1,400 bytes, so a node can make about 180 such pairs in 7 days. The smallest pair stores about 940 bytes,
which allows about 280. The count of results would allow 512. Larger claims allow fewer pairs.

### How often an unapproved node may write

| Limit on calls that change the store | Value                        |
| ------------------------------------ | ---------------------------- |
| From one source                      | 100 at once, then 10 a second |
| From all sources                     | 3,000 a minute               |

A source is the same as for [registration limits](#registration-limits). A claim, a break, a release of another node's
lease or of nothing, a revival of a lapsed lease, a fence report that raises the counter, a pairing code, and a mail
ack or report about mail the broker holds each count. A call over a limit is refused with status 429, code `unavailable`, and a
`Retry-After` header.

These are never refused for the rate: a release of a lease the node holds, a snapshot, a heartbeat, and a renewal of a
lease within its term. Such a release still draws on the limit, and so does a snapshot that drops a lease. A revival the rate refuses answers
`not_renewed` for that lease, and the other leases in the same call are renewed. So does an item whose liveness the
broker does not know. An approved node is held to no rate. The broker logs the number of refusals about twice a minute.

## Sign-in limits

Anyone who reaches the broker can start a sign-in, and anyone with an account at the identity provider can finish one.
These limits bound what either can make the broker keep. They are built in.

| Limit                                                     | Value                                |
| --------------------------------------------------------- | ------------------------------------ |
| People waiting for admission                              | 1,000, each for 30 days              |
| Issuer, `sub`, and email of a person waiting, each        | 256 bytes                            |
| Unfinished sign-ins                                       | 10,000, each for 15 minutes          |

The people waiting are in the store. See [admissions](users-and-access.md#admissions) for which one goes at the cap.

The sign-ins are held in memory, so a restart drops them. A sign-in is unfinished from its start until the identity
provider's answer reaches the broker. A finished one stays until its form is submitted. The cap counts both.

At the cap, a new sign-in pushes out the oldest unfinished one, whose callback is then refused. A finished one goes only
when no unfinished one is left. So a flood of starts from outside cannot take away a form already shown. Only an admitted
person gets a form.

A flood can still lock out people who are between their start and the provider's answer. With few forms open, 10,000
starts have to arrive in that time. At about 200 starts a second, anyone who takes more than 50 seconds at the provider
is locked out, for as long as the flood goes on.

## Backup and restore

The paths and commands here are for a broker under launchd. For a broker on Kubernetes, see
[Backing up](kubernetes.md#backing-up) and [Restoring](kubernetes.md#restoring). What a restore does, below, holds for
both.

### What to back up

Back up these files from the broker host:

- the store, `~/Library/Application Support/nitipan/broker.json` or the path in `store`
- the config, `~/.config/nitipan/broker.json`
- the certificate and key that `cert_file` and `key_file` name

Each store write replaces the file whole by `rename`, so a copy taken while the broker runs is a complete store as of
some write. The copy includes leases and grants that will be out of date by the time you restore it.

### Restoring

Stop the broker with `launchctl bootout`, put the store file back at its path, and start it again with
`launchctl bootstrap`. Restoring a 1.x file onto a 2.0 broker runs the upgrade again.

Everything written after the backup is gone. That covers leases, request outcomes, bindings, admissions, delegations,
grants, and queued mail. A `forget`, a `delete`, or a `revoke-user` run after the backup is undone too. Run each one
again after the restore, and run `forget` before `delete`. The restored file can also turn cross-user features back on or
off, as they were at the backup.

### What a restore does to fencing tokens

Every broker grant carries a fencing token. A push compares the holder's token with the fence refs on the remote. See
[Pushing](../reference/pushing.md). A restored store holds an older counter, which could reissue a token already on a
remote. The broker guards against that in two ways.

The first is the clock floor. Each new token is the larger of the counter plus one and the broker's wall clock in
microseconds. The broker puts no floor on the counter when it loads the store. Each grant floors its own token instead.
A restored broker whose clock has moved forward issues tokens above every token issued before the restore. The
residual risk is a restored broker whose clock is also behind.

The second is the fence report. A push refused by a fence token higher than its own reports that token to the broker.
The broker answers with one of three verdicts:

| Verdict    | When                                                         | What the broker does                       |
| ---------- | ------------------------------------------------------------ | ------------------------------------------ |
| `known`    | The token is at or below the counter.                        | Nothing. It issued that token or a later one. |
| `raised`   | The token is above the counter and at most now plus 24 hours. | Sets the counter to the token in one write. |
| `unusable` | The token is more than 24 hours past the broker's clock.     | Nothing. No honest counter issued it.      |

An `unusable` verdict is only the reply. The broker stores nothing for it. The pusher treats that fence ref as unusable,
and its refusal says the ref looks like the result of a broker restore or of damage. The bound keeps one garbage value
from pushing the counter to its top.

### Renewals after a restore

A restore also loses the lease table since the backup. A holder whose lease the restored broker does not know gets
`not_found` on renewal. It is lost. The broker never revives a lease it has no record of, because two sessions would
then each believe they hold it. A holder whose push gets a lease check sees `the broker has no record of lease <id>`. A lease check follows a remote that
cannot take an atomic push or refuses the fence ref, and any push under `nitipan.<remote>.fence = false`.

The broker revives only a lapsed lease it still holds and nobody else took. A revived lease keeps its token.

On load, every live lease in the restored file is given one full term from the broker's start. That is the restart
grace. Holders that are still running renew within it.

### Deleting a fence ref after a restore

`nitipan fence delete <remote> <key>` removes one fence ref from a remote. Use it when a push refusal names a fence ref
that cannot be used, such as one the `unusable` verdict marks. Run it from your own terminal, inside a clone of the
repo:

```sh
nitipan fence delete origin repo:<root-sha>#<path>
```

The key is a fence ref name, `<root-sha>/<encoded-path>`, or a repo name as `acquire` prints it,
`repo:<root-sha>#<path>`. The ref is deleted only if it still holds the value the command read.

The command refuses any caller with agent variables, or with an agent process above it. No error an agent reads names
it. Deleting a live fence ref lets a stale push land, so check first that no live holder depends on it. Fence refs are
never removed automatically.

## Upgrading the broker binary

On Kubernetes, a new image tag restarts the broker. See [Upgrading](kubernetes.md#upgrading).

Under launchd, the broker does not watch its own executable. Unlike the node, it keeps running the old binary after
`make install`. Restart it to run the new one:

```sh
make install
launchctl bootout gui/$(id -u)/dev.nitipan.broker
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/dev.nitipan.broker.plist
```

Live leases survive the restart. On load, each one is given a full term from the new start, and nodes reconnect on their
own. Check `~/Library/Logs/nitipan/broker.log` for the `node registered` lines.

A new broker that changes the store's major version writes the kept file first. See "Upgrading the store to 2.0" above.

The broker, each node, and each `nitipan` on PATH are separate deploy units, and no upgrade order is required. A node
newer than the broker reports "broker too old" for calls the broker does not serve. Upgrade the broker to clear it. See
[Running nodes](nodes.md) for the node side.

## Logs

The broker logs to standard error in Go's `slog` text format. The LaunchAgent sends that to
`~/Library/Logs/nitipan/broker.log`. On Kubernetes, read it with `kubectl logs`. The broker logs each node registration
with the node's label, uid, version, and whether it used HTTPS. It also logs refused admin socket connections and store
errors.
