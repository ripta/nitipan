# Bugs

Each bug is a file named `YYYYMMDD-short-name.md`, where the date is when the bug was first observed. The file's
`**Status:**` line is the authority. The table below mirrors it. A status is `open`, `accepted`, `fixed`, or
`not-reproducible`.

| Bug | Summary | Status |
|-----|---------|--------|
| [20261114-who-am-i-ignores-json](20261114-who-am-i-ignores-json.md) | `who am-i --json` accepts the flag and prints text | fixed |
| [20261114-acting-for-help-says-scope](20261114-acting-for-help-says-scope.md) | `acquire --acting-for` help says "scope" where nitipan means reach | fixed |
| [20261114-revoke-user-owner](20261114-revoke-user-owner.md) | `broker revoke-user` accepts the broker owner's own user ID | fixed |
| [20261114-cross-user-help-order](20261114-cross-user-help-order.md) | `broker cross-user` help says it lists unbound labels first, but it commits first | fixed |
| [20261114-cross-user-flag-never-clears](20261114-cross-user-flag-never-clears.md) | The plain-HTTP refusal offers `node rekey` as a way out, but nothing clears the flag | fixed |
| [20261114-nonff-branch-refused-as-extra-fence](20261114-nonff-branch-refused-as-extra-fence.md) | A behind branch makes the pre-push hook refuse the fence ref as one the leases do not call for | fixed |
| [20261114-cli-tests-near-go-timeout](20261114-cli-tests-near-go-timeout.md) | The `internal/cli` test package runs close to go's 10-minute test timeout | fixed |
| [20261115-node-renewal-block-races-in-flight](20261115-node-renewal-block-races-in-flight.md) | The node lease rig's renewal block lets an in-flight renewal through, so a loss-notice test can flake under load | fixed |
| [20261115-fail-closed-push-blames-git](20261115-fail-closed-push-blames-git.md) | A fail-closed `nitipan push` says git refused, but git never ran | open |
| [20261115-late-refusal-anchor-flakes-under-load](20261115-late-refusal-anchor-flakes-under-load.md) | The late-refusal anchor test can fail under load, because its claim gives up on a 300 ms real-time wait | open |
| [20261220-registration-grows-store-without-bound](20261220-registration-grows-store-without-bound.md) | An unapproved host can grow the broker's store without bound by registering new keys or machine IDs | fixed |
| [20261220-rebind-bounces-old-users-sent-mail](20261220-rebind-bounces-old-users-sent-mail.md) | A label bound to a new user can receive bounces, with text, of mail the old user sent | open |
| [20261220-cross-user-listener-unchecked-at-start](20261220-cross-user-listener-unchecked-at-start.md) | Cross-user features stay on when the broker restarts on a plain-HTTP listener that is not loopback | open |
| [20261220-cloud-build-skips-make-ci](20261220-cloud-build-skips-make-ci.md) | Cloud Build runs `go vet` and `go test` instead of `make ci`, so lint, format, race, and build failures pass CI | open |
| [20261221-key-scheme-ignores-broker-listener](20261221-key-scheme-ignores-broker-listener.md) | A key that crosses a plain hop behind a TLS proxy stays marked as HTTPS, so it does not block turning cross-user features on | open |
| [20261220-node-text-stored-without-size-limit](20261220-node-text-stored-without-size-limit.md) | The broker stores text from a node, such as a mirrored lease's description, with no size limit | fixed |
| [20261221-pending-admission-rewrites-store](20261221-pending-admission-rewrites-store.md) | A repeat sign-in by a person waiting for admission rewrites the whole store | fixed |
| [20261223-node-version-has-no-length-limit](20261223-node-version-has-no-length-limit.md) | A registration's node version has no length limit, and the broker logs it whole | fixed |
| [20261223-refused-registration-decodes-whole-body](20261223-refused-registration-decodes-whole-body.md) | A refused registration still reads and decodes a body of up to 8 MiB | open |
| [20261223-atomic-write-leaves-temp-file-in-state-root](20261223-atomic-write-leaves-temp-file-in-state-root.md) | A crash during an atomic write leaves a temp file in the state root that nothing sweeps | open |
| [20261223-node-files-skip-the-format-marker](20261223-node-files-skip-the-format-marker.md) | The node's own files are written without the format marker check ADR-04 describes | open |
| [20261223-broker-commands-print-control-characters](20261223-broker-commands-print-control-characters.md) | Broker-host commands print node and provider text with control characters intact | open |
| [20261223-list-stalls-against-its-own-node](20261223-list-stalls-against-its-own-node.md) | `nitipan list` waits 5 seconds on a lock its own node needs | open |
| [20261223-unbound-label-loses-lapsed-leases-with-cross-user-on](20261223-unbound-label-loses-lapsed-leases-with-cross-user-on.md) | An unbound label loses its lapsed leases after 30 days with cross-user features on | open |
| [20261223-broker-writes-store-before-refusing-its-directory](20261223-broker-writes-store-before-refusing-its-directory.md) | The broker writes its store, and migrates an old one, before it refuses the store's directory | open |
| [20261223-forget-advice-takes-over-a-coworkers-machine](20261223-forget-advice-takes-over-a-coworkers-machine.md) | The advice printed after `broker forget` binds a coworker's machine to the owner | open |
| [20261223-lint-wrapper-cache-follows-the-working-directory](20261223-lint-wrapper-cache-follows-the-working-directory.md) | `bin/golangci-lint` keeps its cache relative to the working directory | open |
