# Running the broker on Kubernetes

The repo ships a Dockerfile and a Kustomize base that run the broker on Kubernetes. This guide covers how to deploy it,
reach it, back it up, upgrade it, and recover it. [Running the broker](broker.md) covers the config fields, the store,
and the limits. They apply here too.

The manifests and commands on this page have not been run against a cluster yet. The manifests build with Kustomize.
Nothing more is proven about them.

The examples use the namespace `nitipan` and the host name `broker.example.com`. Replace each `<placeholder>`.

## What the base holds

`deploy/kustomize/base` holds these objects:

| Object      | Name                    | What it does                                                             |
| ----------- | ----------------------- | ------------------------------------------------------------------------ |
| StatefulSet | `nitipan-broker`        | One broker, run as `nitipan broker --insecure`, probed on `/healthz`.    |
| Claim       | `data-nitipan-broker-0` | The volume that holds the store, mounted at `/data`. It asks for 1 GiB.  |
| Service     | `nitipan-broker`        | A ClusterIP on port 8443.                                                |
| Secret      | `nitipan-broker-config` | `broker.json`, mounted as one file. Its real name ends in a hash.        |

It holds no namespace, Ingress, or NetworkPolicy. Your overlay adds those.

The broker serves plain HTTP, so TLS must end in front of it, at an ingress or something like it. Its config is:

```json
{
  "version": "1.0",
  "listen": "0.0.0.0:8443",
  "store": "/data/nitipan/broker.json"
}
```

These rules constrain what a deployment may change:

- Run one replica. The store is one file under an exclusive lock.
- The volume must be on a local filesystem: ext2, ext3, ext4, XFS, or Btrfs. The broker refuses NFS, CephFS, overlay,
  tmpfs, and every type it does not know. A block volume, such as a GCE Persistent Disk or EBS, is normally one of the
  allowed types.
- The store sits one directory below the mount. The broker creates `/data/nitipan` and owns it. It refuses the root of
  the volume, which belongs to root.
- `store` must be set. The default store path is a macOS one.
- The pod's user and group are 10001. The image's user has these numbers. `fsGroup` lets that group write the volume and
  read the config, which root owns.
- `fsGroupChangePolicy` stays `OnRootMismatch`. Without it, Kubernetes can open the store's directory to its group on a
  remount, and the broker refuses that.

The claim outlives the StatefulSet. What happens to the store when the claim or its namespace is deleted depends on the
storage class's reclaim policy. Under `Delete`, the volume and the store go with the claim. Under `Retain`, the volume
stays.

## The image

The `nitipan-main` build pushes the image to Artifact Registry, in the project that runs the build:

```
<location>-docker.pkg.dev/<build-project>/<repository>/nitipan:<full commit SHA>
```

The build config defaults the location to `us-central1` and the repository to `nitipan`. Pull request builds push
nothing.

A push does not create a repository. Before the first build on `main`, create a private one, and give the main
trigger's service account the writer role on it:

```sh
gcloud artifacts repositories create nitipan --repository-format=docker \
  --location=us-central1 --project=<build-project>

gcloud artifacts repositories add-iam-policy-binding nitipan \
  --location=us-central1 --project=<build-project> \
  --member=serviceAccount:<trigger-service-account> --role=roles/artifactregistry.writer
```

### Pull access

The cluster's pull identity needs the reader role on the repository. On GKE that identity is the nodes' service account:

```sh
gcloud artifacts repositories add-iam-policy-binding nitipan \
  --location=us-central1 --project=<build-project> \
  --member=serviceAccount:<node-service-account> --role=roles/artifactregistry.reader
```

A cluster outside Google Cloud needs an image pull secret instead, which your overlay adds to the pod.

The repository is never public. Grant nothing on it to `allUsers` or `allAuthenticatedUsers`.

## Deploying

Keep your overlay outside the nitipan repo, in a private place. It names your project and your host, and its
`broker.json` can hold the OIDC client secret. The layout below puts the overlay beside a clone of nitipan:

```
nitipan/                 # a clone of this repo
nitipan-deploy/
  kustomization.yaml
  broker.json
  ingress.yaml
  networkpolicy.yaml
```

`kustomization.yaml`:

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization

namespace: nitipan

resources:
  - ../nitipan/deploy/kustomize/base
  - ingress.yaml
  - networkpolicy.yaml

images:
  - name: nitipan
    newName: <location>-docker.pkg.dev/<build-project>/<repository>/nitipan
    newTag: "<full commit SHA>"

secretGenerator:
  - name: nitipan-broker-config
    behavior: replace
    files:
      - broker.json

patches:
  - target:
      kind: StatefulSet
      name: nitipan-broker
    patch: |-
      - op: add
        path: /spec/volumeClaimTemplates/0/spec/storageClassName
        value: <storage-class>
```

The `images` entry sets which image runs. The base names only `nitipan`.

Choose the storage class before the first apply. Kubernetes refuses to change it on an existing StatefulSet. Leave the
patch out to use the cluster's default class.

Write `broker.json` as under [The config](#the-config), and the other two files as under
[The ingress](#the-ingress) and [NetworkPolicy](#networkpolicy). Then apply:

```sh
kubectl create namespace nitipan
kubectl apply -k nitipan-deploy
kubectl -n nitipan rollout status statefulset/nitipan-broker
```

The broker logs to standard error:

```sh
kubectl -n nitipan logs nitipan-broker-0
```

It logs one warning about `--insecure` at each start. That is expected behind an ingress.

Point each node's `node.json` at `https://broker.example.com`. Then approve each machine, as under
[Admin commands](#admin-commands).

## The config

`behavior: replace` swaps the whole `broker.json`, since Kustomize cannot merge JSON inside a Secret. Keep all the
base's fields in yours:

```json
{
  "version": "1.0",
  "listen": "0.0.0.0:8443",
  "store": "/data/nitipan/broker.json",
  "trusted_proxies": ["<proxy-only-subnet>", "<load-balancer-address>"]
}
```

A config change gives the Secret a new name, so `kubectl apply -k` restarts the pod.

### Proxies in front of the broker

Set `trusted_proxies` to every proxy hop in front of the broker. A missing hop counts every node as one source, and one
noisy host then delays every unapproved machine.

The example above is for GKE's internal HTTP(S) load balancer, which keeps the ingress private. It has two entries:

- The region's proxy-only subnet. The load balancer's proxies connect to the pod from it.
- The load balancer's own address. The load balancer appends it to `X-Forwarded-For`, after the node's address. Reserve
  a static address for it, so that the entry stays true. See [GKE](#gke).

A global external load balancer connects from `130.211.0.0/22` and `35.191.0.0/16` instead. Those two ranges are only
for that kind of load balancer. It has a public address, so any host on the internet can then register a node and start
a sign-in. That goes against [keeping the ingress private](#the-ingress).

Another ingress has other addresses. See [Proxies in front of the broker](broker.md#proxies-in-front-of-the-broker).
Google documents [the internal load balancer](https://docs.cloud.google.com/load-balancing/docs/l7-internal). None of
this has been run.

### Cross-user features

The listener is plain HTTP on a wildcard address, so [cross-user features](users-and-access.md) do not turn on.
`--insecure` does not change that. Turning them on takes a certificate on the broker and an ingress that re-encrypts.
An overlay then mounts the certificate and key, sets `cert_file` and `key_file`, and changes the three probes to HTTPS.

A store that already has the features on keeps them on. The broker checks its listener only when they are turned on. So
a [store moved from a Mac](#restoring) can run them behind this plain hop. Either meet the rule above, or turn them off:

```sh
kubectl -n nitipan exec nitipan-broker-0 -- nitipan broker cross-user false
```

[Turn cross-user features off](users-and-access.md#turn-cross-user-features-off) says what that does to coworkers.

A node sends its key with its requests. While the broker listens in plain HTTP, that key crosses the hop from the
ingress to the pod in the clear. The broker marks a key from what its node reports, and a node behind a TLS ingress
reports HTTPS. So `nitipan broker cross-user true` does not refuse such a key, and does not name its label.

Replace each key that a node used while the broker listened in plain HTTP. Do it once the broker serves TLS and the
ingress re-encrypts, since a new key sent any earlier crosses in the clear too. Do it before you turn the features on. A
store that already has them on needs it too. For each such machine:

1. Run `nitipan broker forget <label>` in the pod.
2. On the machine, run `nitipan node rekey`, then restart the node. See
   [Reinstalling a machine](nodes.md#reinstalling-a-machine).
3. Bind the new key. The route depends on whose machine it is, as in step 4 of
   [Reinstalling a machine](nodes.md#reinstalling-a-machine):

   - For your own machine, run `nitipan broker approve <label> <fingerprint>` in the pod.
   - For a coworker's machine, the coworker runs `nitipan node pair` on it. They then bind the label on the sign-in page
     with the printed code.

Approving a coworker's machine takes it over. `approve` binds the label to you, the broker owner, and their machine then
acts as yours. It also bounces the mail held for the label, drops every delegation to the label, and moves its leases to
you. A second `forget` does not bring any of that back.

## The ingress

Keep the ingress on a private network. Any host that reaches the broker can register a node and start a sign-in. The
broker [limits what an unapproved host can do](broker.md#registration-limits), but it does not keep that host out.

A minimal `ingress.yaml` for an ingress controller that runs in the cluster. GKE's built-in ingress differs, as under
[GKE](#gke).

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: nitipan-broker
spec:
  ingressClassName: <ingress-class>
  tls:
    - hosts: ["broker.example.com"]
      secretName: <tls-secret>
  rules:
    - host: broker.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: nitipan-broker
                port:
                  number: 8443
```

An ingress that needs a health check can use `GET /healthz`. It answers 200 with no key.

### Streams and timeouts

Each node holds one long response open, and the broker pushes events on it. An idle stream carries a keepalive every
15 seconds.

- An idle timeout that is longer than 15 seconds leaves the stream alone.
- A response timeout bounds the whole response, so it can cut the stream however busy it is. The node then reconnects,
  again and again. Raise that timeout.

GKE's HTTP(S) load balancer has a response timeout, the backend service timeout. It defaults to 30 seconds. The
[GKE](#gke) section raises it.

### GKE

This section follows Google's pages on
[GKE Ingress](https://docs.cloud.google.com/kubernetes-engine/docs/concepts/ingress),
[internal load balancers](https://docs.cloud.google.com/kubernetes-engine/docs/how-to/internal-load-balance-ingress),
and [Ingress configuration](https://docs.cloud.google.com/kubernetes-engine/docs/how-to/ingress-configuration). None of
it has been run.

GKE picks its ingress class from the `kubernetes.io/ingress.class` annotation, and not from `ingressClassName`. The
class `gce-internal` makes an internal load balancer, which keeps the ingress private. An internal load balancer needs a
proxy-only subnet in the region before you apply. GKE does not create the firewall rule that lets the proxies reach the
pods, so allow TCP port 8443 from that subnet yourself.

`ingress.yaml`:

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: nitipan-broker
  annotations:
    kubernetes.io/ingress.class: gce-internal
    kubernetes.io/ingress.allow-http: "false"
    kubernetes.io/ingress.regional-static-ip-name: <static-ip-name>
spec:
  tls:
    - secretName: <tls-secret>
  rules:
    - host: broker.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: nitipan-broker
                port:
                  number: 8443
```

The `allow-http` annotation turns off plain HTTP on the load balancer. Point `broker.example.com` at the reserved
address.

Raise the backend service timeout with a `BackendConfig`, in `backendconfig.yaml`:

```yaml
apiVersion: cloud.google.com/v1
kind: BackendConfig
metadata:
  name: nitipan-broker
spec:
  timeoutSec: 3600
  healthCheck:
    type: HTTP
    requestPath: /healthz
    port: 8443
```

Name that file under `resources`. Then annotate the Service, as one more entry under `patches`:

```yaml
  - target:
      kind: Service
      name: nitipan-broker
    patch: |-
      - op: add
        path: /metadata/annotations
        value:
          cloud.google.com/backend-config: '{"default": "nitipan-broker"}'
          cloud.google.com/neg: '{"ingress": true}'
```

The `neg` annotation turns on container-native load balancing, which an internal load balancer requires. GKE adds it by
itself on some clusters only.

## NetworkPolicy

The Service listens on every pod address without TLS. Any pod in the cluster can reach it, past any allowlist on the
ingress. Admit only the ingress controller to the broker's pods.

A NetworkPolicy takes effect only on a cluster that enforces NetworkPolicy. A cluster that does not enforce it accepts
the object and ignores it.

For an ingress controller that runs as pods, `networkpolicy.yaml` selects them:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: nitipan-broker
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/name: nitipan-broker
  policyTypes: ["Ingress"]
  ingress:
    - from:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: <ingress-namespace>
          podSelector:
            matchLabels:
              <ingress-pod-label>: <ingress-pod-value>
      ports:
        - protocol: TCP
          port: 8443
```

GKE's load balancer is not a pod, so a pod selector would block it. For the internal load balancer, admit the
proxy-only subnet and the health check range instead, with this `from` list:

```yaml
    - from:
        - ipBlock:
            cidr: <proxy-only-subnet>
        - ipBlock:
            cidr: 35.191.0.0/16
```

Google lists `35.191.0.0/16` as the IPv4 range of the
[health check probes](https://docs.cloud.google.com/load-balancing/docs/health-check-concepts). A global external load
balancer connects from `130.211.0.0/22` and `35.191.0.0/16`. Admitting those serves a
[public load balancer](#proxies-in-front-of-the-broker), and not the private ingress this page advises. These lists have
not been run.

## Admin commands

The [broker-host commands](users-and-access.md) run inside the pod, through `kubectl exec`:

```sh
kubectl -n nitipan exec nitipan-broker-0 -- nitipan broker pending
kubectl -n nitipan exec nitipan-broker-0 -- nitipan broker approve <label> <fingerprint>
```

`kubectl exec` into the pod is access to the broker host. No agent session may read the kubeconfig that can exec into
this pod. These commands hand out authority, and they prove the person's choice only because no agent session can run
them. See [ADR-08](../../spec/adrs/ADR-08-broker-authority-needs-a-proof-no-session-can-make.md).

## Backing up

The store holds all of the broker's state. The config lives in your overlay. Copy the store out of the running pod:

```sh
(
  umask 077
  backup="broker-backup-$(date +%Y%m%dT%H%M%S).json"
  kubectl -n nitipan exec nitipan-broker-0 -- cat /data/nitipan/broker.json >"$backup.part" &&
    python3 -m json.tool "$backup.part" >/dev/null &&
    mv "$backup.part" "$backup" &&
    echo "saved $backup"
)
```

Each backup gets its own name, so a later attempt never overwrites an earlier one. A copy that failed or was cut short
keeps the `.part` name and prints no `saved` line. The broker replaces the store whole on each write, so a copy taken
while it runs is a complete store. [Backup and restore](broker.md#backup-and-restore) says what a restore loses.

## Upgrading

1. [Back up the store](#backing-up). Do this before each upgrade. A newer broker can rewrite the store at a version the
   older one refuses, so a rollback past that point restores the backup.
2. Note the tag that runs now.
3. Set `newTag` to the new commit's SHA.
4. Apply it, and wait:

   ```sh
   kubectl apply -k nitipan-deploy
   kubectl -n nitipan rollout status statefulset/nitipan-broker
   ```

The old pod stops before the new one starts, so the broker is down in between. Live leases survive the restart.

## Rolling back

Set `newTag` back to the old SHA, and apply:

```sh
kubectl apply -k nitipan-deploy
```

A StatefulSet does not replace a pod that never became ready. When the new image never became ready, delete the stuck
pod. The next pod runs the old image:

```sh
kubectl -n nitipan delete pod nitipan-broker-0
```

A config change that stops the broker sticks the same way. Fix the config, apply, and delete the pod.

The newer broker may have rewritten the store before it failed. The old broker's log then says that the store is a
version it cannot use. Scale to zero and [restore the backup](#restoring) in that case. A rollback that leaves the store
in place can still drop fields. See [the list](broker.md#fields-that-do-not-raise-the-version).

## Restoring

Stop the broker, and start a helper pod that mounts its volume. Save this as `helper.yaml`, with the image the broker
runs:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: nitipan-broker-helper
spec:
  # The same settings as the broker's pod. Without OnRootMismatch, this pod could open the store's directory to its
  # group.
  securityContext:
    runAsUser: 10001
    runAsGroup: 10001
    fsGroup: 10001
    fsGroupChangePolicy: OnRootMismatch
  restartPolicy: Never
  # sleep runs as the container's first process and ignores SIGTERM.
  terminationGracePeriodSeconds: 1
  containers:
    - name: helper
      image: <location>-docker.pkg.dev/<build-project>/<repository>/nitipan:<full commit SHA>
      command: ["sleep", "3600"]
      volumeMounts:
        - name: data
          mountPath: /data
  volumes:
    - name: data
      persistentVolumeClaim:
        claimName: data-nitipan-broker-0
```

When the broker's pod needs an image pull secret, the helper needs it too. Add the same `imagePullSecrets` to its spec.

Name the backup to restore:

```sh
backup=<backup file>
```

These steps also move a broker from a Mac. The backup is then the Mac's store file. Deploy once first, so that the claim
exists.

Check the file's cross-user setting before you write it into the claim. A moved store keeps the setting, and a backup
can turn the features back on. No command prints the setting, so read it from the file:

```sh
python3 -c 'import json, sys; print(json.load(open(sys.argv[1])).get("cross_user_enabled", False))' "$backup"
```

`True` means the broker will start with [cross-user features](#cross-user-features) on. The base's listener puts them
behind the ingress's plain hop. To avoid that with a Mac's store, run `nitipan broker cross-user false` on the Mac while
its broker still runs. Then stop it, and copy the store file again. With a backup from the cluster, turn the features
off once the broker starts, as under [Cross-user features](#cross-user-features).

Scale the StatefulSet to zero, then write the backup into the volume:

```sh
kubectl -n nitipan scale statefulset nitipan-broker --replicas=0
kubectl -n nitipan wait --for=delete pod/nitipan-broker-0 --timeout=60s
kubectl -n nitipan apply -f helper.yaml
kubectl -n nitipan wait --for=condition=Ready pod/nitipan-broker-helper --timeout=120s
python3 -m json.tool "$backup" >/dev/null &&
  kubectl -n nitipan exec -i nitipan-broker-helper -- sh -c '
    umask 077 &&
      mkdir -p /data/nitipan &&
      cd /data/nitipan &&
      cat >restore.tmp &&
      { [ ! -e broker.json ] || cp -p broker.json "broker.json.before-restore-$(date +%Y%m%dT%H%M%S)"; } &&
      mv restore.tmp broker.json
  ' <"$backup"
kubectl -n nitipan delete pod nitipan-broker-helper
```

The write does not happen when the backup fails the JSON check. The store that was there stays beside the restored one,
as `broker.json.before-restore-<time>`. Remove it once the broker runs well.

Put the store in `/data/nitipan`, never at the root of the volume. The broker refuses a store at the root, and it may
write to that file before it refuses.

Start the broker again:

```sh
kubectl -n nitipan scale statefulset nitipan-broker --replicas=1
```

In a rollback, apply the overlay with the old tag instead. That also sets the replica count back to one.

## A store directory open to its group

The broker stops with this error, and the pod restarts in a loop:

```
nitipan: serving: /data/nitipan is accessible to others (mode 0770). Fix it with chmod 700
```

Something changed the directory's mode, such as a mount without `OnRootMismatch`. `kubectl exec` cannot fix it, since
the broker's container does not stay up. Fix it from the [helper pod](#restoring):

```sh
kubectl -n nitipan scale statefulset nitipan-broker --replicas=0
kubectl -n nitipan wait --for=delete pod/nitipan-broker-0 --timeout=60s
kubectl -n nitipan apply -f helper.yaml
kubectl -n nitipan wait --for=condition=Ready pod/nitipan-broker-helper --timeout=120s
kubectl -n nitipan exec nitipan-broker-helper -- chmod 700 /data/nitipan
kubectl -n nitipan delete pod nitipan-broker-helper
```

Before the broker starts again, check that your overlay still sets the policy:

```sh
kubectl kustomize nitipan-deploy | grep fsGroupChangePolicy
```

It must print `fsGroupChangePolicy: OnRootMismatch`. Fix the overlay when it does not. Then apply it, which also sets
the replica count back to one:

```sh
kubectl apply -k nitipan-deploy
```
