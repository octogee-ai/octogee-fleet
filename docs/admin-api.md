# The Admin API contract

`octogee-fleet` depends on the platform only through these responses. Requests are listed in [the command reference](octogee-fleet-cli.md). All are under `/api/admin`, carry `Authorization: Bearer <OIDC ID token>`, and return JSON. Fields not listed here are ignored.

## Identity

The bearer is an ID token from an OpenID Connect issuer the platform trusts, which today is Google, or a short-lived operator JWT signed for the deployment's `FLEET_OPERATOR_TOKEN_AUDIENCE`. The Admin API checks its signature, issuer, audience and expiry. A verified email on the platform's operator list holds the operator role. `octogee-fleet` reads only a JWT token's `exp` claim to proactively refresh it within one minute of expiry, and evicts its cached bearer on `401`.

## Errors

A failed request returns a non-2xx status with `{"error": "<message>"}`, and a machine-readable `code` where the route has one. A refusal may also carry a `reasonCode` that narrows the `code`. `401` means the token is missing, expired or not from a trusted issuer. `403` means the identity may not do this, such as one without the operator role. `429` means the caller exceeded the Admin API rate limit. `octogee-fleet` prints the status, `code` and `reasonCode` with the message.

## Mutations

A journaled mutation returns `{"operationId": "<id>"}`, and a mutation that starts more than one operation names each in a field ending in `OperationId`, such as `erasureOperationId`. A change journaled as an audit, such as `PATCH /gateways/<gateway>`, `POST /users/<id>/assign` or `POST /users/<id>/unassign`, returns the audit's id as `operationId`.

## Dry runs

A mutating request with the query parameter `dryRun=true` is checked and not applied. The Admin API runs every check it makes before admitting the change, then returns `200`:

```json
{
  "dryRun": true,
  "plans": [{
    "what": "restart gateway",
    "target": { "gatewayId": "shared-a" },
    "preActionStatus": { "desiredStatus": "running", "desiredRelease": 3 },
    "forced": false
  }]
}
```

`what` names the change, `target` is what it acts on, and `preActionStatus` is the state it would start from. `forced` is true for a break-glass request. A plan also carries `why`, `kind` and `mutation` as the operations journal would record them.

A dry run writes nothing and leaves its `Idempotency-Key` unused, so `octogee-fleet` sends none. A request the Admin API would refuse gets the status and error of the real request. `dryRun` must be `true` or `false`; any other value returns `400`.

Every response carries the header `Admin-Api-Capabilities: dry-run`. An Admin API without it ignores `dryRun` and applies the request, so `octogee-fleet` sends a dry run only after it has seen the header. A `2xx` answer without `"dryRun": true` is reported as a change that may have been applied.

A dry run of `PATCH /gateways/<gateway>` also makes the checks the change makes while it is applied: a retirement claim, a user migration in flight, and an unresolved runtime outcome. Other dry runs do not predict checks made while a change is applied. No dry run predicts an idempotency key that was already used, or failures later in the operation.

## `GET /gateways`

`?all=true` includes retired gateways.

```json
{
  "gateways": [{
    "gatewayId": "shared-a",
    "gatewayClass": "shared",
    "desiredStatus": "running",
    "status": "ready",
    "imageTag": "v42",
    "openclawVersion": "2026.11.1",
    "mountedUsers": ["ada"],
    "lastHeartbeatAt": "2026-11-10T00:00:00.000Z",
    "ownerId": null,
    "disposableRuntime": null
  }]
}
```

`gatewayClass` is `shared` or `isolated`. An isolated gateway names its `ownerId`, and when allocated as a disposable builder runtime also carries `disposableRuntime` (`{"ownerUid", "generation", "leaseId"}`). `imageTag` and `openclawVersion` are what the gateway last reported, so a paused gateway shows the image it last ran, not the release it starts with when it resumes; `GET /gateways/<gateway>/releases` names that one. A summary also carries `lastError` (`{"slug", "message", "at"}`) and `podDiagnostics` when the platform has them:

```json
{
  "status": "ready", "totalPods": 1, "readyPods": 1,
  "pods": [{ "name": "<pod>", "phase": "Running", "readyContainers": 2, "totalContainers": 2, "restarts": 0, "reason": null }]
}
```

`octogee-fleet` counts a pod as ready when its `phase` is `Running` and every container is ready.

A summary may also carry an optional `sleep` sub-object with sleep/wake metadata (`sleepState` or `state`, `sleepEpoch` or `epoch`, `sleepDriver` or `driver`, `wakeMode`, `lastActivityAt`, `lastStateChangeAt`, `lastWokeAt`, `nextScheduledWakeAt`, and `lastSleepError`). Non-awake sleep states (`sleeping`, `waking`, `sleeping_prep`) are projected into the `gateway ls` status column for non-paused, non-retired gateways, and full sleep fields are shown in `gateway inspect` and preserved verbatim in `--format=json`.

## `GET /gateways/<gateway>/details`

```json
{
  "mountedUsers": [{ "uid": "u-ada", "username": "ada", "email": "ada@example.com", "lastActive": "2026-11-10T00:00:00Z" }],
  "recentOperations": [{ "id": "op-1", "kind": "restart-gateway", "status": "completed", "createdBy": "operator", "createdAt": 1794268800000 }],
  "control": {
    "desiredRelease": 3,
    "liveRelease": 3,
    "sizingTier": "standard",
    "vm": { "instanceName": "<name>", "zone": "<zone>", "status": "SUSPENDED", "stopReason": "idle", "provisioningModel": "SPOT", "startedAt": 1794268800000, "updatedAt": 1794268800000 }
  }
}
```

`control.vm` is `null` for a gateway without a VM. `status` is the VM's state as the cloud reports it, such as `RUNNING`, `SUSPENDED` or `TERMINATED`, and `stopReason` is `idle`, `preempted`, `operator` or `null`. `GET /gateways` does not carry the VM, so `gateway ls` reads the details of each isolated gateway. `recentOperations` lists operations journaled against the gateway; audits of operator changes such as a restart or a park are not among them.

## `POST /gateways`

Takes `{"gatewayId": "shared-<lowercase letters or digits>", "sourceSha": "<full commit sha>"}`. `sourceSha` is optional; without it the gateway runs the build the platform is running. A body carrying `imageRepository` or `imageTag` returns `400`. Returns `202`:

```json
{ "gatewayId": "shared-c", "sourceSha": "<full commit sha>", "release": 1, "imageTag": "<tag>", "gatewayEdgeImageTag": "<tag>", "operationId": "<id>" }
```

`sourceSha` is `null` when the request named none. A dry run answers with one plan whose `mutation` has kind `add-gateway` and carries `gatewayId`, `build` (`{"sourceSha", "manifestDigest"}` or `"platform"`), `imageTag` and `gatewayEdgeImageTag`. Refusals are the same on a dry run and when applied. `400` means a malformed `sourceSha`, a gateway id the platform refuses, or no `sourceSha` while the platform's running build is unknown. `404` means no build manifest exists for `sourceSha`. `409` means the id is in use or the build's manifest does not match. `503` means build manifests are unavailable.

A shared gateway added this way belongs to the operator: no automation replaces, drains or retires it, and it stays on its build. `POST /gateways/<gateway>/deploy` and `POST /gateways/<gateway>/releases/<n>/rollback` on a shared gateway return `409`.

## `GET /placement`

```json
{
  "users": [{
    "id": "u-ada",
    "name": "ada",
    "email": "ada@example.com",
    "policyTargetGatewayId": "shared-a",
    "assignedGatewayId": "shared-a",
    "mountedGatewayId": "shared-a",
    "provisioningStatus": "complete",
    "driftState": "healthy",
    "latestOperation": { "id": "op-1", "kind": "migrate", "status": "completed" }
  }]
}
```

`driftState` is `healthy`, `in-flight`, `assigned-not-mounted`, `mounted-orphan`, `pointer-drift` or `missing-gateway`. `pointer-drift` means the user is placed on a gateway other than `policyTargetGatewayId`, which `octogee-fleet` calls the placement target. `missing-gateway` means the gateway the user is placed on, or the placement target, is retired or unknown.

## `GET /gateways/<gateway>/releases`

```json
{ "releases": [{ "release": 3, "imageTag": "v42", "createdAt": "2026-11-10T00:00:00Z", "createdBy": "operator", "live": true, "desired": true }] }
```

`live` marks the release the gateway runs. For a paused gateway it marks the release the gateway starts with when it resumes, which it may not have run yet.

## `GET /operations`

```json
{
  "operations": [
    { "id": "op-1", "kind": "deploy", "status": "running", "createdBy": "uid-ops", "actorEmail": "ops@example.com", "createdAt": 1794268800000 },
    { "id": "audit-1", "recordType": "audit", "what": "update gateway desired configuration", "status": "completed", "createdBy": "ops@example.com", "actorEmail": "ops@example.com", "createdAt": 1794268800000 }
  ]
}
```

An audit records an operator change. Its `kind` is the mutation's kind and may be missing; `what` always says what it did.

`createdBy` is the identity that made the change: a platform account id, an operator's email, or the name of a fleet controller process. `actorEmail` is `createdBy` when that is an email, and otherwise the email of the account it names. It is `null` for records the fleet controller wrote and for accounts the platform does not know, such as an erased user.

## `GET /operations/<operation>`

```json
{
  "operation": {
    "id": "op-1", "kind": "migrate", "status": "failed", "createdBy": "uid-ops", "actorEmail": "ops@example.com", "createdAt": 1794268800000,
    "error": "<message>",
    "steps": [{ "name": "quiesce-source", "status": "failed", "error": "<message>" }]
  }
}
```

## `GET /operations/parked`

Returns resumable parked operations waiting on operator intervention:

```json
{
  "operations": [{
    "operationId": "op-parked",
    "kind": "migrate-user",
    "uid": "u-ada",
    "fromGatewayId": "shared-a",
    "toGatewayId": "shared-b",
    "gatewayId": null,
    "park": { "parkedAt": 1794268500000, "reason": "no-progress" },
    "parkedForMs": 300000,
    "queuedBehind": [{ "id": "op-waiter", "kind": "migrate-user", "waitingOn": "op-parked" }]
  }],
  "generatedAt": "2026-11-10T00:05:00Z"
}
```

`uid`, `fromGatewayId`, `toGatewayId` and `gatewayId` are `null` when absent on the operation input. `queuedBehind` lists pending operations recorded as waiting on this operation when it parked.

## `POST /gateways/<gateway>/wake`

Takes `{}` or `{"reason": "<why>"}`. Supports `?dryRun=true`. Wakes a sleeping gateway.

## `POST /gateways/<gateway>/sleep`

Takes `{}` with optional `"reason": "<why>"` and `"force": true`. Supports `?dryRun=true`. Puts a gateway to sleep (`force: true` bypasses active-work checks).

## `POST /gateways/<gateway>/recover-source`

Takes `{"sourceSha": "<full commit sha>"}` with optional `"pairedSourceSha": "<full commit sha>"` (distinct from `sourceSha`) and `"supersedeRecoveryId": "<operation>"`. Requires a Shared gateway and `?dryRun=true` support on the Admin API. A dry run verifies `schedulerStateRecovery` and either `checkpointProof` coverage or non-empty `assignments` and `postgresAgentStores`. On apply, returns `{"gatewayId", "sourceSha", "operationId"}`. `octogee-fleet` redacts tenant identifiers, schemas and raw error text from its output.

## `POST /operations/<operation>/retry-shared-rebuild`

Takes `{"reason": "<why>"}` for a failed operation whose source rollback is verified complete. Requires `?dryRun=true` support on the Admin API. A dry run returns a plan with `preActionStatus.sourceRollback: "complete"` and `mutation.kind: "retry-rolled-back-shared-rebuild"` containing `retryOperationId`. On apply, returns `{"operationId": "<operation>", "retryOperationId": "<new-id>"}`. `octogee-fleet` redacts tenant identifiers, schemas and raw error text from its output.

## `POST /operations/<operation>/retarget-shared-rebuild`

Takes `{"toGatewayId": "<shared gateway>", "reason": "<why>"}` for a parked automatic Shared rebuild that has not committed. Requires `?dryRun=true` support on the Admin API. A dry run returns a plan with `mutation.kind: "retarget-shared-rebuild"`, the `operationId`, the `oldTargetGatewayId` and the `toGatewayId`. Applying returns 202 with the same `operationId` and `toGatewayId`; the operation keeps its ID and starts again toward the new target.

## `GET /builds`

```json
{ "service": "gateway", "builds": [{ "tag": "<tag>", "pushedAt": "2026-11-10T00:00:00Z", "digest": "sha256:<hex>" }], "generatedAt": "2026-11-10T00:00:00Z" }
```

## `GET /release-status`

With `?targetSourceSha=<full-sha>`, returns `gatewayReleaseAssessment` with the resolved source SHA, payload hash and a `gateways` map. Each entry reports state, proposed action and reason for that target. This read never starts an upgrade. Omit the parameter for the serving report below.

```json
{
  "summary": { "status": "converged", "converged": 1, "serving": 1, "blockers": [] },
  "gateways": [{ "gatewayId": "shared-a", "desiredRelease": 3, "liveRelease": 3, "runtimeRelease": 3, "observation": "converged" }]
}
```

## `GET /logs`

A stream of newline-delimited JSON, open until the client disconnects unless `follow=false`. It accepts `level`, `service`, `user`, `migration`, `gateway`, `since` and `follow`.

```json
{ "timestamp": "2026-11-10T00:00:00Z", "severity": "WARNING", "service": "api", "message": "..." }
```

With `follow=false`, the Admin API reads the window's history before it writes any of it. When it stops before the start of the window, its last entry carries `"details": {"truncated": true}`.

## `POST /users`

Takes `{"name": "<name>", "email": "<address>"}`. Returns `201 {"userId": "<id>", "operationId": "<id>"}`. `400` means the name or email is malformed. `409` means either is taken. `501` means this platform has no user account backend. `503` (`agent_store_capacity_exhausted`) means no active PostgreSQL agent-store cell has capacity to admit another user.

## `POST /users/<id>/one-time-passwords`

Takes no body. Sets new random passwords on chat and git and returns them once. They are not stored or journaled, and the response carries `Cache-Control: no-store`.

```json
{
  "operationId": "<id>",
  "chat": { "username": "<name>", "password": "<password>" },
  "git": { "username": "<name>", "password": "<password>" }
}
```

`404` means the user does not exist. `409` means the user has not finished provisioning or the account is not active. Any other failure returns no passwords; calling it again replaces both.

## `POST /users/<id>/isolated-gateway`

Takes `{"sizingProfile": "<name>"}`. Creates the user's isolated gateway at that sizing profile and queues a migration of the user to it. Returns `202`:

```json
{ "uid": "u-ada", "gatewayId": "<id>", "operationId": "<id>", "sizingProfile": "<name>", "fromGatewayId": "shared-a", "managedBy": "operator" }
```

A dry run answers with one plan whose `mutation` carries `uid`, `sizingProfile` and `fromGatewayId`. Refusals carry `{"code": "<code>", "error": "<message>"}`, on a dry run as well as when applied. `400` means the sizing profile is unknown. `404` with `user-not-found` means the user does not exist. `409` with `user-has-isolated-gateway` means the user already has one, named by `gatewayId`; `isolated-gateway-retiring`, `user-not-provisioned` and `user-not-active` are also `409`.

## `POST /users/<id>/restore-serving`

Takes no body. Finishes the rollback of a failed move that could not resume the user on its source gateway. Such a move leaves the user quiescing there with no move in flight, so the user gets no answer. The Admin API checks that the user is in that state and asks the source gateway to resume them. Only when the gateway confirms does it mark the user serving. Returns `200`:

```json
{
  "uid": "u-ada", "slug": "ada", "gatewayId": "shared-a", "targetGatewayId": "shared-b", "state": "serving",
  "failedMoveId": "<id>", "operationId": "<id>", "schedulesRestored": true, "sourceDraining": false
}
```

`gatewayId` is the source gateway, and `targetGatewayId` is the gateway the failed move was headed to. `operationId` is the audit of the repair. `failedMoveId` is the operation of the failed move; its name does not end in `OperationId` because the repair did not start it.

`schedulesRestored` says what became of the scheduled work the failed move took off the source:

| Value | Meaning |
| --- | --- |
| `true` | It is back on the source. |
| `"none"` | The failed move took none. |
| `false` | Restoring it failed. `octogee-fleet` warns that it was not restored and needs attention. |
| `"unknown"` | The failed move stopped while it was taking the scheduled work off the source and kept no record of it, so some scheduled jobs may be left disabled. `octogee-fleet` warns that it needs checking. |

Neither `false` nor `"unknown"` holds the repair back: the user serves again. A repeat of the request then answers `source-not-stranded`, and the Admin API has no route that restores scheduled work later. `octogee-fleet` warns about any other value too, and names it.

`sourceDraining` is `true` when the source gateway is draining. The user then serves again on a gateway that is being emptied, and nothing moves them off it automatically. `octogee-fleet` warns about it and prints the `user migrate` command to move them.

The Admin API answers after its calls to the gateway: the resume and, when there is scheduled work to restore, the restore. It waits up to a minute on each, so a request can take about two minutes. `octogee-fleet` waits three minutes for this answer.

A dry run makes the same checks and does not ask the gateway. It answers with one plan, or with the `404` or `409` of the real request.

| Status | Code | Meaning |
| --- | --- | --- |
| `404` | | The user does not exist, or this Admin API does not have the route. |
| `409` | `precondition-failed` | A check does not hold. `reasonCode` names it, as below. |
| `502` | `source-resume-failed` | The source gateway answered the resume with an error. Nothing was changed. |
| `503` | `source-resume-failed` | The source gateway could not be reached. Nothing was changed. |

| `reasonCode` | Meaning |
| --- | --- |
| `user-missing` | The user does not exist. |
| `source-not-stranded` | The user is not quiescing on a gateway that a failed move of theirs left closed. A repeat after a repair answers this. |
| `migration-in-flight` | The failed move is pending or running again, or another operation for the user or for the source gateway is. |
| `rollback-not-proven` | The failed move may have taken effect on its target, or its recorded steps do not show that it unmounted the target and had only the source left to resume. |
| `fleet-state-changed` | The user's placement does not match the failed move, or it changed during the call. |
| `account-not-active` | The user's account is suspended, scheduled for deletion or being erased, so the user is not served. |
| `source-gateway-retired` | The source gateway is retired, so it cannot resume the user. |
| `source-gateway-paused` | The source gateway is paused. The request can be repeated once the gateway is resumed. |

A `409` changes no record. When the check fails only after the gateway resumed the user, the user stays quiescing and the request can be repeated.

An `Idempotency-Key` names one attempt, not the repair. A repeat with a key that was already used answers `409` and does not ask the gateway again, and that holds after a `502` or `503` too. To try again, send the request without the header or with a new key.

## Sizing profiles

A sizing profile names the size of gateway a user can be given. `POST /users/<id>/isolated-gateway` takes the name of an isolated one. A profile is shared:

```json
{ "isolation": "shared" }
```

or isolated, with its VM settings under `computer`:

```json
{
  "isolation": "isolated",
  "sizingTier": "s",
  "computer": {
    "runtime": "gce-vm",
    "desktop": "x11",
    "machineType": "e2-medium",
    "provisioningModel": "SPOT",
    "bootDisk": { "sizeGb": 80, "type": "pd-balanced" },
    "homeSizeGiB": 10
  },
  "fallbackStorageGb": null
}
```

`sizingTier` is `xs`, `s`, `m` or `l`. `desktop` is `x11` or `omarchy`, `provisioningModel` is `SPOT` or `STANDARD`, and `bootDisk.type` is `pd-balanced` or `pd-ssd`. `bootDisk.sizeGb`, `homeSizeGiB` and `fallbackStorageGb` are positive whole numbers; `fallbackStorageGb` may be `null`. A profile carries no other fields.

Isolated profiles at the same `sizingTier` must have the same VM settings, because the platform sizes an isolated gateway's VM by its tier.

A move to an isolated gateway also needs the isolated gateway image, the `vm-bridge` image and the VM image. The platform's releases do not publish those yet, so on an install built only from its published images, a sizing profile does not by itself make that move work.

### `GET /sizing-profiles`

```json
{ "sizingProfiles": [{ "name": "default", "profile": { "isolation": "shared" } }] }
```

Each `profile` is as stored, in the shape above. Profiles are sorted by name. A platform that has never stored one returns an empty list.

### `GET /sizing-profiles/<name>`

```json
{ "name": "default", "profile": { "isolation": "shared" } }
```

`404` with `sizing-profile-unknown` means no profile has that name.

### `PUT /sizing-profiles/<name>`

Takes the profile as the body and creates or replaces it, leaving the other profiles as they are. The write is journaled as an audit. Returns `200`:

```json
{ "name": "standard", "profile": "<the profile as stored>", "operationId": "<id>" }
```

A dry run answers with one plan whose `kind` is `set-sizing-profile`, whose `preActionStatus` is `{"profile": <the stored profile, or null>}`, and whose `mutation` carries `sizingProfile` and `profile`. Refusals carry `{"code": "<code>", "error": "<message>"}`, on a dry run as well as when applied, and write nothing:

| Status | Code | Meaning |
| --- | --- | --- |
| `400` | `sizing-profile-name-invalid` | The name is not 1 to 63 lower-case letters, digits or hyphens starting and ending with a letter or digit. |
| `400` | `sizing-profile-invalid` | The body is not a profile of the shape above. |
| `400` | `sizing-profile-no-vm` | An isolated profile has no `machineType`, `provisioningModel` or `bootDisk`. |
| `409` | `sizing-tier-conflict` | Another isolated profile at the same tier has different VM settings. The response names the tier in `sizingTier` and the other profiles in `sizingProfiles`. |

## `POST /isolated-gateways/<gateway>/quarantine-orphaned-agents`

Takes `{}` or `{"operationId": "<id>"}` where `operationId` matches `^[A-Za-z0-9_-]{1,128}$`. Quarantines orphaned detached prelaunch agent directories on a running isolated GCE VM gateway whose owner is serving on Shared with no active assignments or fences on the isolated gateway.

With `?dryRun=true`, the Admin API runs a read-only preview on the gateway and returns a dry-run plan whose `mutation.wouldQuarantine` lists the agent directories that would be quarantined. On apply, returns `200`:

```json
{
  "gatewayId": "<gateway>",
  "ownerUid": "<uid>",
  "slug": "<slug>",
  "operationId": "<id>",
  "quarantined": ["octogee-<slug>-coach"],
  "quarantineDir": ".migration-publications/<slug>/quarantined-orphaned-agents-<id>"
}
```

## `POST /isolated-gateways/<gateway>/retire-owned`

Takes `{"ownerUid": "<uid>", "generation": <n>, "reason": "<reason>"}` with optional `"leaseId": "<id>"`. `reason` must be one of `provisioning-timeout`, `provisioning-target-paused`, `builder-authorization-ended`, `activation-failed`, `builder-returned`, `operator-terminated`, `parked-computer-replaced`, or `owned-gateway-not-kept`. When `reason` is `owned-gateway-not-kept`, `"expectedDesiredStatus"` (`"running"`, `"paused"` or `"draining"`) and `"expectedUpdatedAt"` (integer `>= 0`) are required. Optional fence and receipt fields are `"authoritativeGatewayId"`, `"authoritativeLeaseStatus"` (`"provisioning"`, `"activating"` or `"returning"`; requires `authoritativeGatewayId`), `"telemetryFenceOperationId"`, `"telemetryFenceStatus"` (`"succeeded"` or `"terminal-failure"`; requires `telemetryFenceOperationId`), and `"zeroWorkloadRecoveryOperationId"`. Supports `?dryRun=true`. On apply, returns `200`:

```json
{ "gatewayId": "<gateway>", "operationId": "<id>", "retired": true }
```

## `POST /operations/<operation>/cancel`

Takes `{"reason": "<why>"}` with optional `"allowUncommittedFinal": true` to cancel a stalled `migrate-user` operation whose final sync has not committed (verified against the target gateway by the controller). Supports `?dryRun=true`. On apply, returns `202`:

```json
{ "operationId": "<operation>", "cancelled": true }
```

## `PATCH /users/<id>/placement`

Takes `{"managedBy": "cowboy"}` with optional `"expectedGatewayId": "<shared-gateway>"` to release an operator-managed user back to automatic fleet placement. When `expectedGatewayId` is set, the server verifies the user is serving on that shared gateway with no pending or running operations. Supports `?dryRun=true`. On apply, returns `200`:

```json
{ "uid": "<id>", "managedBy": "cowboy", "operationId": "<audit-id>" }
```
