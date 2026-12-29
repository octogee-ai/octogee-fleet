# The octogee-fleet command line

The platform runs OpenClaw gateways for its users:

- A **shared gateway** hosts many users.
- An **isolated gateway** hosts one user in a pod or VM, according to its sizing profile. Use `user migrate --to-isolated` to create and place the user on it.

## Terms

| Term | Meaning |
| --- | --- |
| Operator | The person who runs the platform. Every `octogee-fleet` request carries the operator's identity. |
| User | A person the platform serves. Each user is placed on one gateway and has an OpenClaw agent there. |
| Gateway | An OpenClaw gateway the platform runs: shared or isolated. |
| VM | The machine an isolated gateway runs on. Its home disk holds the user's state; its boot disk is replaceable. |
| Placement | Which gateway a user is assigned to. A gateway reports the users it has actually mounted; a mismatch between the two is drift. |
| Migration | A journaled move of a user from one gateway to another, carrying their channels, repositories and agent. |
| Operation | One entry in the operations journal. Every applied fleet mutation writes one. |
| Release | A numbered, immutable deployment of a build to one gateway. A gateway can roll back to an earlier release. |

## How every command behaves

- **`--env=<name>` is required.** Names come from the operator's configuration; none are built in.
- **The Admin API is the only boundary.** `octogee-fleet` needs no database, cluster or cloud credentials, and starts no process except an environment's `tokenCommand` or the OS keyring helper (`/usr/bin/security` on macOS, `secret-tool` on Linux, unless `OCTOGEE_FLEET_TOKEN_STORE=file`).
- **Every request carries an operator bearer token.** Fleet obtains it through OpenID Connect sign-in (storing the session envelope-encrypted with AES-256-GCM under a key in the OS keyring when available) or runs the environment's `tokenCommand`. Fleet inspects JWT `exp` claims to refresh expiring bearers automatically (with a one-minute skew) and evicts cached tokens on `401`. The Admin API verifies the token.
- **Reads come first, then at most one mutating request, or one dry run of it.** A token the Admin API rejects stops the command before any mutation.
- **Mechanism, not policy.** Users move one at a time with `user migrate`. `octogee-fleet` does not decide when to add or retire shared gateways, when to rebalance users, or when to wake or idle an isolated gateway, and it has no commands for automated or advanced recovery of a gateway stuck mid-move; those belong to whatever you run on top of the platform. The one repair it has is `user restore-serving`, for a user a failed move left quiescing.
- **Dry run by default.** Without `--apply`, a mutating command prints the request it would send, then sends it to the Admin API marked `dryRun=true`. The Admin API runs the checks it makes before admitting the change and answers with what it would do, or with the refusal `--apply` would get. Nothing is changed, and a refusal exits non-zero. A bare `--apply` sends the request for real.
- **A dry run is not a guarantee.** It does not predict checks the Admin API makes while it applies a change, such as capacity or a conflicting change that lands first. It does not predict failures later in the operation either. `gateway park` and `gateway resume` are the exception for checks made while applying: their dry run also reports a retirement claim, a user migration in flight and an unresolved runtime outcome. `user unassign` and the `replace-vm` commands are checked only for a well-formed request.
- **`--offline`** prints the request without sending a dry run. The command's reads still run. It cannot be combined with `--apply`.
- **An Admin API that does not answer dry runs is never sent one.** Such a server would ignore the marker and apply the request, so `octogee-fleet` sends a dry run only after a read in the same command showed that the server supports it. Otherwise it prints the request and says that it was not checked.
- **`--idempotency-key=<key>`** becomes the request's `Idempotency-Key` header. A retried command with the same key changes nothing twice.
- **Applied mutations are journaled.** The command says what changed and prints the operation ids the Admin API returns, with the command to follow the first one. If the Admin API returns no id, the command says so and points at `ops ls`.
- **Break glass takes two flags.** Replacing a VM in a way that loses boot-disk data needs `--force --accept-boot-data-loss`; either flag alone is refused.
- **Refusals send no mutation and exit non-zero.** That covers an unknown command, an unknown or repeated flag, an unknown user or gateway, and a malformed commit sha. Flags are written `--name=value` or `--name`. A mistyped command or flag gets a suggestion.
- **Errors name the status and the server's code.** A refusal that carries a reason code names it too, as in `409 precondition-failed, reason source-not-stranded`. A `403` is reported as not permitted, with the Admin API's code, rather than as a rejected sign-in. Each error says what to try next.
- **Text for people, JSON for scripts.** At a terminal, text is coloured, states carry marks, and times are relative. Piped text has the same columns without colour or marks, prints times as absolute RFC 3339 in UTC, and keeps each cell free of spaces where it can: a VM state reads `suspended(idle)` and an audit's kind reads `update-gateway-desired-configuration`. `NO_COLOR` or `--no-color` drops the colour; `FORCE_COLOR` or `CLICOLOR_FORCE` keeps the terminal output when piped. Every command that prints data takes `--format=json`: a read prints the Admin API's response with absolute times, and a mutation prints `{"dryRun", "checked", "request", "plans"}` for a dry run or `{"dryRun": false, "request", "response"}` once applied. A change already in place prints `{"unchanged": true, "reason"}`. JSON is never decorated, and warnings go to stderr.
- **Text from the Admin API cannot drive the terminal.** In text output, control characters and invisible format characters in any string the Admin API returns, such as an escape or a right-to-left override, are printed as visible escapes like `\x1b` or `\u202e`. Text is escaped only as it is written: the ids and names a command matches and sends are used exactly as the Admin API sent them, and one-time passwords are printed as sent. JSON output carries the strings as the Admin API sent them.
- **A field shown only for reading never blocks a command.** A display field the command cannot read is shown as it arrived, or as `?`. Only the fields a command acts on, such as a gateway's id, class, desired status and owner, must be well formed.
- **A read that could not finish exits non-zero.** `gateway ls` and `user inspect` read each isolated gateway's VM state, four at a time. If one of those reads fails, or the command is interrupted, they print what they read with a warning for each gateway they could not read, then exit non-zero with `could not read the VM state of N of M isolated gateways`.
- **Help is built in.** `octogee-fleet help`, `octogee-fleet help <noun>` and `octogee-fleet help <command>` or `<command> --help` print the commands, flags and examples. `show` is an alias of `inspect`.
- **`<user>`** is a user's name or id. **`<gateway>`** is a gateway id. `gw` is short for `gateway`.

Requests below are relative to `/api/admin`.

## Sign-in commands

These talk to the environment's OIDC issuer, not the Admin API.

| Command | What it does | Request |
| --- | --- | --- |
| `login` | Signs in with the device authorization grant and keeps the session for this environment (AES-256-GCM envelope-encrypted with the OS keyring when available) | The issuer's device and token endpoints |
| `logout` | Forgets this environment's session and removes its key from the OS keyring | None |

## Gateway commands

| Command | What it does | Request |
| --- | --- | --- |
| `gateway ls [--all]` | Lists gateways with status (including `sleeping`, `waking` and `sleeping_prep`), the VM state of each isolated gateway, version, mounted users and last heartbeat. `--all` includes retired gateways. | `GET /gateways`, then `GET /gateways/<gateway>/details` for each isolated gateway that is not retired |
| `gateway inspect <gateway>` | Shows one gateway's state, release, VM, pods, last error, optional sleep metadata, mounted users and recent operations | `GET /gateways?all=true`, `GET /gateways/<gateway>/details` |
| `gateway add --id=<id> [--sha=<full-sha>]` | Adds a shared gateway on an existing immutable build, or on the build the platform is running when `--sha` is omitted. The operator owns it: no automation replaces, drains or retires it. | `POST /gateways` |
| `gateway deploy <gateway> --sha=<full-sha>` | Deploys an existing immutable build to one gateway | `POST /gateways/<gateway>/deploy` |
| `gateway recover-source <gateway> --sha=<full-sha> [--paired-source-sha=<full-sha>] [--supersede-recovery=<operation>]` | Plans Shared source repair. Applying briefly interrupts every tenant on the source. Refuses servers that do not advertise `dry-run`, never prints raw tenant details, and validates checkpoint coverage during dry run. | `POST /gateways/<gateway>/recover-source` |
| `gateway restart <gateway>` | Restarts the gateway | `POST /gateways/<gateway>/restart` |
| `gateway wake <gateway> [--reason=<why>]` | Wakes a sleeping gateway | `POST /gateways/<gateway>/wake` |
| `gateway sleep <gateway> [--reason=<why>] [--force]` | Puts a gateway to sleep. `--force` bypasses active-work checks. | `POST /gateways/<gateway>/sleep` |
| `gateway park <gateway>` | Pauses the gateway | `PATCH /gateways/<gateway>` `{desiredStatus: "paused"}` |
| `gateway resume <gateway>` | Resumes a parked gateway | `PATCH /gateways/<gateway>` `{desiredStatus: "running"}` |
| `gateway retire <gateway> [--retain-data] [--retain-service-account]` | Retires an empty gateway | `DELETE /gateways/<gateway>` |
| `gateway releases <gateway>` | Lists the gateway's releases | `GET /gateways/<gateway>/releases` |
| `gateway rollback <gateway> --release=<n>` | Rolls the gateway back to release `n` | `POST /gateways/<gateway>/releases/<n>/rollback` |
| `gateway replace-vm <gateway> [--force --accept-boot-data-loss]` | Replaces an isolated gateway's VM from the current image, keeping the verified home disk | `POST /gateways/<gateway>/vm/replace` |
| `gateway quarantine-orphaned-agents <gateway> [--operation-id=<id>]` | Quarantines orphaned detached prelaunch agent directories on a running isolated gateway. Dry run previews `wouldQuarantine` on the gateway without modifying files. | `POST /isolated-gateways/<gateway>/quarantine-orphaned-agents` |
| `gateway retire-owned <gateway> --reason=<why> [--owner=<uid>] [--lease-id=<id>] [--generation=<n>] [--expected-desired-status=running\|paused\|draining] [--expected-updated-at=<ms>] [--authoritative-gateway=<id>] [--authoritative-lease-status=provisioning\|activating\|returning] [--telemetry-fence-op=<id>] [--telemetry-fence-status=succeeded\|terminal-failure] [--zero-workload-recovery-op=<id>]` | Retires an owned isolated gateway through its allocation lifecycle. Validates `--reason` against the Admin API enum (`provisioning-timeout`, `provisioning-target-paused`, `builder-authorization-ended`, `activation-failed`, `builder-returned`, `operator-terminated`, `parked-computer-replaced`, `owned-gateway-not-kept`). Requires `--expected-desired-status` and `--expected-updated-at` for `owned-gateway-not-kept`. Auto-reads owner, lease and generation from gateway metadata when omitted. | `POST /isolated-gateways/<gateway>/retire-owned` |

A shared gateway stays on the build it was added on, and the Admin API refuses `gateway deploy` and `gateway rollback` on it. To move a shared gateway to a new build, add a shared gateway on that build with `gateway add --sha=`, move each user to it with `user migrate`, then retire the old gateway with `gateway retire`.

## User commands

| Command | What it does | Request |
| --- | --- | --- |
| `user ls [--gateway=<gateway>]` | Lists users and their placement, and reports drift in both directions | `GET /placement` |
| `user inspect <user>` | Shows one user's placement, provisioning and drift, and their isolated gateway with its VM state | `GET /placement`, `GET /gateways`, then `GET /gateways/<gateway>/details` for each isolated gateway the user owns |
| `user add <name> --email=<address>` | Creates a user and admits them. The platform places no user by itself: the operator places them with `user assign`, and a product built on top of the platform may place users itself. Refuses a taken name. | `POST /users` |
| `user issue-passwords <user>` | Sets new random chat and git passwords and prints them once. Run it after `user inspect` shows provisioning `complete`, and again if a password is lost. Refuses a user who has not finished provisioning. | `POST /users/<id>/one-time-passwords` |
| `user assign <user> --to=<gateway>` | Places a user who has no gateway. Refuses a parked gateway and another user's isolated gateway. | `POST /users/<id>/assign` |
| `user migrate <user> --to=<gateway> [--source-transfer=retained-pod]` | Moves a placed user to another gateway as a journaled migration | `POST /users/<id>/migrate` |
| `user migrate <user> --to-isolated=<sizing profile> [--sha=<full-sha>]` | Boots a new isolated gateway at the sizing profile and queues the migration. Use `--sha` to select a published Gateway release. Takes exactly one of `--to` and `--to-isolated`. Once the user has an isolated gateway, move them back to it with `--to=<gateway>`. | `POST /users/<id>/isolated-gateway` |
| `user restore-serving <user>` | Returns a user to serving on their source gateway after a move failed and its rollback could not resume them. See [below](#returning-a-user-to-serving). | `POST /users/<id>/restore-serving` |
| `user unassign <user>` | Removes a user's placement | `POST /users/<id>/unassign` |
| `user release <user> [--expected-gateway=<gateway>]` | Releases an operator-managed user back to automatic fleet placement (`cowboy`), optionally fenced on the shared gateway they are serving on | `PATCH /users/<id>/placement` |
| `user archive-home <user>` | Queues a parked computer's home snapshot and disk release after the owner has returned to Shared. Requires server-side enrollment. | `POST /users/<id>/vm/archive` |
| `user replace-vm <user> [--force --accept-boot-data-loss]` | Replaces the VM of the user's isolated gateway | `POST /users/<id>/vm/replace` |
| `user delete <user> [--erase-now]` | Schedules the user's deletion; `--erase-now` erases at once | `POST /users/<id>/delete` |
| `user broker <user>` | Shows the user's model broker usage by window; `--format=json` adds daily usage by model, the token breakdown and recent calls | `GET /users/<id>/broker-diagnostics` |

### Returning a user to serving

A move that fails after it closed its source rolls back by resuming the user on the source gateway. When that resume fails too, the user is left quiescing with no move in flight and gets no answer. `user restore-serving` repairs that one case.

- **Refusals.** The Admin API refuses, with a reason code, a user who is not in that state, a user whose account is not active, and a source gateway that is retired or paused. After `gateway resume` brings a paused gateway back, run the command again. [The Admin API contract](admin-api.md#post-usersidrestore-serving) lists the reason codes. The dry run makes the same checks without asking the gateway to resume the user.
- **A gateway that does not resume the user.** The command says so, and nothing is changed. Run it again once the gateway answers, without `--idempotency-key` or with a new key: the Admin API answers a repeat of a used key with `409` and does not ask the gateway again.
- **It can take about two minutes.** The Admin API waits on the gateway twice, up to a minute each time, before it answers. The command waits three minutes for the answer, where other commands wait two.
- **Scheduled work.** The repair also restores the scheduled work the failed move took off the source. If that fails, the user still serves again, and the command warns that their scheduled work was not restored and needs attention. If the failed move stopped while it was taking the scheduled work off the source, the command warns that it may have been left disabled and needs checking. It also warns when the Admin API's answer about scheduled work is one it does not know. `octogee-fleet` has no command to restore scheduled work.
- **A draining gateway.** If the source gateway is draining, the user serves again on a gateway that is being emptied, and nothing moves them off it automatically. The command warns about it and prints the command to move them: `user migrate <user> --to=<gateway>`, with a gateway you choose.

## Sizing profile commands

A sizing profile names the size of gateway a user can be given. `user migrate --to-isolated` takes the name of an isolated one, which needs a VM machine type, provisioning model and boot disk. [The Admin API contract](admin-api.md#sizing-profiles) describes a profile's fields.

| Command | What it does | Request |
| --- | --- | --- |
| `sizing ls` | Lists sizing profiles with their isolation, tier and VM settings | `GET /sizing-profiles` |
| `sizing inspect <name>` | Shows one sizing profile. `sizing show` is the same command. | `GET /sizing-profiles/<name>` |
| `sizing set <name> --file=<path>` | Creates or replaces a sizing profile from a JSON file holding the profile, as `sizing inspect <name> --format=json` prints it under `profile`. A file that matches the stored profile changes nothing. The Admin API refuses an isolated profile whose VM settings differ from another isolated profile at the same tier. | `GET /sizing-profiles`, then `PUT /sizing-profiles/<name>` |

A move to an isolated gateway also needs the isolated gateway image, the `vm-bridge` image and the VM image. The platform's releases publish the first two but not the VM image yet, so on an install built only from its published images, a sizing profile does not by itself make that move work.

## Platform commands

| Command | What it does | Request |
| --- | --- | --- |
| `ops ls [--status=] [--limit=]` | Lists operations and audits from the journal. An audit without a kind is named by what it did. | `GET /operations` |
| `ops inspect <operation>` | Shows one operation's fields, steps and failure reason. `ops show` is the same command. | `GET /operations/<operation>` |
| `ops parked` | Lists parked operations waiting on operator resume, with duration, queued waiters and park reason. | `GET /operations/parked` |
| `ops resume <operation> --reason=<why>` | Resumes a parked operation after addressing its stall. Honors `--offline` by skipping the pre-read. | `POST /operations/<operation>/resume-parked` |
| `ops cancel <operation> --reason=<why> [--allow-uncommitted-final]` | Cancels a `migrate-user` operation that has not committed; `--allow-uncommitted-final` cancels a stalled uncommitted final sync after server-side target verification. | `POST /operations/<operation>/cancel` |
| `ops recover-missing-schedules <operation> --reason=<why> --confirm-empty-schedules` | Recovers missing schedules for an operation after explicitly confirming they are empty. | `POST /operations/<operation>/recover-missing-schedules` |
| `ops retry-shared-rebuild <operation> --reason=<why>` | Retries an automatic Shared rebuild after verified rollback. Refuses servers that do not advertise `dry-run` and never prints raw tenant details. | `POST /operations/<operation>/retry-shared-rebuild` |
| `ops retarget-shared-rebuild <operation> --to=<gateway> --reason=<why>` | Moves a parked automatic Shared rebuild to another Shared gateway, for a move whose target can no longer finish the restore. Refuses servers that do not advertise `dry-run` and never prints raw tenant details. An `--apply` repeated with the same `--idempotency-key` skips the parked check, so a lost answer can be read again. | `POST /operations/<operation>/retarget-shared-rebuild` |
| `config inspect` | Shows platform fleet configuration (`sharedGatewayAutoscaling`, `defaultGatewayId` when present, `disposableGatewayIdleMs`, `sizingProfiles`). `config show` is the same command. | `GET /fleet/state?sections=config` |
| `builds ls [--service=] [--limit=]` | Lists builds with their tag, push time and digest | `GET /builds` |
| `release status [--sha=<full-sha>]` | Shows serving convergence or assesses all non-retired gateways against a specific build | `GET /release-status` |
| `logs [--level=] [--service=] [--user=] [--migration=] [--gateway=] [--since=] [--no-follow] [--format=text\|json]` | Tails shared-gateway and VM-gateway logs together. With `--no-follow` it stops after two minutes if the Admin API has not finished, and says when older entries in the window were not read. | `GET /logs` |

## Shell commands

| Command | What it does | Request |
| --- | --- | --- |
| `completion bash\|fish\|zsh` | Prints a completion script for commands and flags. It needs no `--env`. | None |

## JSON output

With `--format=json`, each read prints one JSON document on stdout:

| Command | Prints |
| --- | --- |
| `gateway ls` | `{"gateways": [summary]}`, the Admin API's gateway summaries. It reads no VM states. |
| `gateway inspect` | `{"gateway": summary, "details": details}` |
| `gateway releases` | The Admin API's response |
| `user ls` | `{"users": [user]}`, the Admin API's placement records, filtered by `--gateway` |
| `user inspect` | `{"user": user, "isolatedGateways": [{"gateway": summary, "vm": vm}], "errors": [{"gatewayId", "error"}]}`. `vm` is the details' `control.vm`, or `null` when it could not be read, and `errors` says why. |
| `user broker` | The Admin API's broker diagnostics |
| `sizing ls` | The Admin API's response: `{"sizingProfiles": [{"name", "profile"}]}` |
| `sizing inspect` | The Admin API's response: `{"name", "profile"}` |
| `ops ls` | The Admin API's response: `{"operations", "generatedAt"}` |
| `ops inspect` | The Admin API's response: `{"operation": operation}` |
| `ops parked` | The Admin API's response: `{"operations": [{"operationId", "kind", "uid", "fromGatewayId", "toGatewayId", "gatewayId", "park", "parkedForMs", "queuedBehind"}], "generatedAt"}` |
| `config inspect` | The Admin API's response: `{"generatedAt", "fleetControllerStartedAt", "sections": ["config"], "config"}` |
| `builds ls` | The Admin API's response: `{"service", "builds": [{"tag", "pushedAt", "digest"}], "generatedAt"}` |
| `release status --sha=<full-sha>` | The platform assessment with state, action and reason per gateway. Product pin and operator exclusions are applied separately by the product. |
| `release status` | The Admin API's response: `{"summary", "defaultGatewayId", "defaultSelection", "gateways"}` |
| `logs` | One JSON log entry per line |

Three reads printed JSON of a different shape before `--format` existed, when they printed JSON by default:

| Command | Before | Now |
| --- | --- | --- |
| `ops inspect` | The operation object alone | `{"operation": operation}` |
| `builds ls` | The `builds` array alone | `{"service", "builds", "generatedAt"}` |
| `user inspect` | `{"id", "name", "assignedGatewayId", "mountedGatewayId", "provisioningStatus", "driftState"}`, followed by a line of text when the user drifted | `{"user", "isolatedGateways", "errors"}`, where `user` is the whole placement record, `driftState` included |

`gateway inspect` and `user broker` keep their shapes. All five now print text unless `--format=json` is given.
