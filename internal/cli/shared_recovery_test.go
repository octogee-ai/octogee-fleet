package cli

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestSharedRecoveryCommands(t *testing.T) {
	pair := strings.Repeat("b", 40)
	const sensitive = "private-tenant-detail"
	private := map[string]any{"uid": sensitive, "slug": sensitive}
	src := map[string]any{"sourceSha": sha, "schedulerStateRecovery": true, "assignments": []any{private}, "postgresAgentStores": []any{private, private}, "pairedRelease": map[string]any{"sourceSha": pair}, "supersede": map[string]any{"operationId": "previous"}}
	for _, tc := range []struct {
		name              string
		args              []string
		path              string
		body, plan, reply map[string]any
		want, next        string
	}{
		{"source", []string{"gw", "recover-source", "shared-a", "--sha=" + sha, "--paired-source-sha=" + pair, "--supersede-recovery=previous"}, "gateways/shared-a/recover-source", map[string]any{"sourceSha": sha, "pairedSourceSha": pair, "supersedeRecoveryId": "previous"}, map[string]any{"mutation": map[string]any{"gatewayId": "shared-a", "sourceRecovery": src}}, map[string]any{"gatewayId": "shared-a", "sourceSha": sha, "operationId": "new-operation"}, "stores", "new-operation"},
		{"retry", []string{"op", "retry-shared-rebuild", "op-1", "--reason=" + sensitive}, "operations/op-1/retry-shared-rebuild", map[string]any{"reason": sensitive}, map[string]any{"preActionStatus": map[string]any{"sourceRollback": "complete"}, "mutation": map[string]any{"kind": "retry-rolled-back-shared-rebuild", "operationId": "op-1", "retryOperationId": "new-operation"}}, map[string]any{"operationId": "op-1", "retryOperationId": "new-operation"}, "complete", "new-operation"},
		{"retarget", []string{"op", "retarget-shared-rebuild", "op-parked", "--to=shared-b", "--reason=" + sensitive}, "operations/op-parked/retarget-shared-rebuild", map[string]any{"toGatewayId": "shared-b", "reason": sensitive}, map[string]any{"mutation": map[string]any{"kind": "retarget-shared-rebuild", "operationId": "op-parked", "oldTargetGatewayId": "shared-a", "toGatewayId": "shared-b", "uid": sensitive}}, map[string]any{"operationId": "op-parked", "toGatewayId": "shared-b", "slug": sensitive}, "shared-a", "op-parked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.plan["target"] = private
			opts := runOptions{recoveryPlan: tc.plan, alterApplied: func(answer map[string]any) {
				for k, v := range tc.reply {
					answer[k] = v
				}
			}}
			invoke := func(opt runOptions, flags ...string) fleetRun {
				r := fleetWith(t, fixture, opt, append(append([]string{}, tc.args...), flags...)...)
				if strings.Contains(r.stdout+r.stderr, sensitive) {
					t.Fatal("recovery output exposed private data")
				}
				return r
			}
			expected := adminRequest{Method: http.MethodPost, Path: "/api/admin/" + tc.path, Body: tc.body}
			for _, format := range []string{"text", "json"} {
				r := invoke(opts, "--format="+format, "--idempotency-key=test-key")
				expectRead(t, r)
				if format == "json" && !json.Valid([]byte(r.stdout)) {
					t.Fatal("invalid summary")
				}
				expectContains(t, r.stdout, tc.want)
				req := r.onlyDryRun(t)
				if len(req.Query) != 1 || req.idempotencyKey != "" {
					t.Fatal("invalid preview request")
				}
				req.Query = nil
				if !reflect.DeepEqual(req.adminRequest, expected) {
					t.Fatal("unexpected preview")
				}
			}
			applied := invoke(opts, "--apply", "--idempotency-key=test-key")
			expectApplied(t, applied, expected)
			if applied.mutations()[0].idempotencyKey != "test-key" {
				t.Fatal("missing idempotency key")
			}
			expectContains(t, applied.stdout, "ops inspect "+tc.next)
			offline := invoke(opts, "--offline")
			expectRead(t, offline)
			if len(offline.requests) != 0 {
				t.Fatal("offline made a request")
			}
			unsupported := invoke(runOptions{withoutDryRuns: true})
			expectRefused(t, unsupported)
			if len(unsupported.dryRuns()) != 0 {
				t.Fatal("unchecked POST")
			}
			expectRefused(t, invoke(runOptions{refuseDryRunWith: 409, errorMessage: sensitive}))
			expectRefused(t, invoke(runOptions{plansNothing: true}))
		})
	}
}

func TestCheckpointPreview(t *testing.T) {
	proof := map[string]any{"ready": true, "assignments": 7, "mounted": 7, "stores": 10, "workspaces": 7, "schedules": 7, "retirementReceipts": 2, "raw": "private-field"}
	plan := map[string]any{"mutation": map[string]any{"gatewayId": "shared-a", "sourceRecovery": map[string]any{"sourceSha": sha, "schedulerStateRecovery": true, "checkpointProof": proof}}}
	run := func() fleetRun {
		return fleetWith(t, fixture, runOptions{recoveryPlan: plan}, "gateway", "recover-source", "shared-a", "--sha="+sha, "--format=json")
	}
	good := run()
	expectRead(t, good)
	if strings.Contains(good.stdout, "private-field") {
		t.Fatal("unfiltered checkpoint proof")
	}
	expectContains(t, good.stdout, "retirementReceipts")
	proof["workspaces"] = 6
	expectRefused(t, run())
	proof["workspaceFailed"] = 1
	proof["ready"] = false
	blocked := run()
	expectRefused(t, blocked)
	expectContains(t, blocked.stdout, "workspaceFailed")
}

func TestSharedRecoveryInputs(t *testing.T) {
	for _, args := range [][]string{
		{"gw", "recover-source", "shared-a", "--sha=short"},
		{"gw", "recover-source", "shared-a", "--sha=" + sha, "--paired-source-sha=" + sha},
		{"gw", "recover-source", "shared-a", "--sha=" + sha, "--supersede-recovery=a/b"},
		{"ops", "retry-shared-rebuild", "op-1", "--reason= "},
		{"op", "retry-shared-rebuild", "op-1/extra", "--reason=test"},
		{"ops", "retarget-shared-rebuild", "op-1", "--to=shared-b", "--reason= "},
		{"ops", "retarget-shared-rebuild", "op-1", "--to=iso-grace", "--reason=test"},
		{"ops", "retarget-shared-rebuild", "op-1/extra", "--to=shared-b", "--reason=test"},
	} {
		expectNothingSent(t, fleet(t, args...))
	}
	expectRefused(t, fleet(t, "gw", "recover-source", "iso-grace", "--sha="+sha, "--apply"))
}

func TestSharedRetargetRefusesAnAnswerForAnotherMove(t *testing.T) {
	args := []string{"ops", "retarget-shared-rebuild", "op-parked", "--to=shared-b", "--reason=target lost the restore"}
	for name, mutation := range map[string]map[string]any{
		"another operation": {"kind": "retarget-shared-rebuild", "operationId": "op-1", "oldTargetGatewayId": "shared-a", "toGatewayId": "shared-b"},
		"another target":    {"kind": "retarget-shared-rebuild", "operationId": "op-parked", "oldTargetGatewayId": "shared-a", "toGatewayId": "shared-c"},
		"same target":       {"kind": "retarget-shared-rebuild", "operationId": "op-parked", "oldTargetGatewayId": "shared-b", "toGatewayId": "shared-b"},
		"another change":    {"kind": "retry-rolled-back-shared-rebuild", "operationId": "op-parked", "oldTargetGatewayId": "shared-a", "toGatewayId": "shared-b"},
	} {
		t.Run(name, func(t *testing.T) {
			expectRefused(t, fleetWith(t, fixture, runOptions{recoveryPlan: map[string]any{"mutation": mutation}}, args...))
		})
	}
	expectRefused(t, fleet(t, "ops", "retarget-shared-rebuild", "op-1", "--to=shared-b", "--reason=not parked"))
	for name, answered := range map[string][2]string{"another operation": {"op-1", "shared-b"}, "another target": {"op-parked", "shared-c"}} {
		t.Run("applied answer for "+name, func(t *testing.T) {
			wrong := runOptions{alterApplied: func(answer map[string]any) { answer["operationId"], answer["toGatewayId"] = answered[0], answered[1] }}
			applied := fleetWith(t, fixture, wrong, append(args, "--apply")...)
			if applied.exit == 0 || strings.Contains(applied.stdout, "accepted") || len(applied.mutations()) != 1 {
				t.Fatalf("accepted an answer for %s or never asked: %s", name, applied.stdout)
			}
		})
	}
	right := runOptions{alterApplied: func(answer map[string]any) { answer["operationId"], answer["toGatewayId"] = "op-parked", "shared-b" }}
	expectApplied(t, fleetWith(t, fixture, right, append(args, "--apply")...), adminRequest{Method: http.MethodPost, Path: "/api/admin/operations/op-parked/retarget-shared-rebuild", Body: map[string]any{"toGatewayId": "shared-b", "reason": "target lost the restore"}})
}

func TestSharedRetargetReplaysAnApplyAfterTheMoveResumed(t *testing.T) {
	answered := runOptions{alterApplied: func(answer map[string]any) { answer["operationId"], answer["toGatewayId"] = "op-1", "shared-b" }}
	replayed := fleetWith(t, fixture, answered, "ops", "retarget-shared-rebuild", "op-1", "--to=shared-b", "--reason=target lost the restore", "--apply", "--idempotency-key=first-attempt")
	expectApplied(t, replayed, adminRequest{Method: http.MethodPost, Path: "/api/admin/operations/op-1/retarget-shared-rebuild", Body: map[string]any{"toGatewayId": "shared-b", "reason": "target lost the restore"}})
	if replayed.mutations()[0].idempotencyKey != "first-attempt" {
		t.Fatal("replay sent without its idempotency key")
	}
	expectRefused(t, fleetWith(t, fixture, answered, "ops", "retarget-shared-rebuild", "op-1", "--to=shared-b", "--reason=target lost the restore", "--apply"))
}
