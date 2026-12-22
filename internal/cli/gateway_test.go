package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestGatewayMutations(t *testing.T) {
	const prefix = "/api/admin/gateways/"
	cases := []struct {
		argv []string
		want adminRequest
	}{
		{[]string{"gateway", "deploy", "shared-a", "--sha=" + sha}, adminRequest{Method: http.MethodPost, Path: prefix + "shared-a/deploy", Body: map[string]any{"sourceSha": sha}}},
		{[]string{"gateway", "restart", "shared-a"}, adminRequest{Method: http.MethodPost, Path: prefix + "shared-a/restart"}},
		{[]string{"gateway", "park", "shared-a"}, adminRequest{Method: http.MethodPatch, Path: prefix + "shared-a", Body: map[string]any{"desiredStatus": "paused"}}},
		{[]string{"gateway", "resume", "shared-parked"}, adminRequest{Method: http.MethodPatch, Path: prefix + "shared-parked", Body: map[string]any{"desiredStatus": "running"}}},
		{[]string{"gateway", "retire", "shared-b"}, adminRequest{Method: http.MethodDelete, Path: prefix + "shared-b"}},
		{[]string{"gateway", "retire", "shared-b", "--retain-data", "--retain-service-account"}, adminRequest{Method: http.MethodDelete, Path: prefix + "shared-b", Query: map[string]string{"retainData": "true", "retainServiceAccount": "true"}}},
		{[]string{"gateway", "rollback", "shared-a", "--release=7"}, adminRequest{Method: http.MethodPost, Path: prefix + "shared-a/releases/7/rollback"}},
		{[]string{"gateway", "replace-vm", "iso-grace"}, adminRequest{Method: http.MethodPost, Path: prefix + "iso-grace/vm/replace", Body: map[string]any{}}},
	}
	for _, testCase := range cases {
		t.Run(strings.Join(testCase.argv, " "), func(t *testing.T) {
			expectApplied(t, fleet(t, append(append([]string{}, testCase.argv...), "--apply")...), testCase.want)
		})
	}
}

func TestGatewayAddNamesTheBuildBySha(t *testing.T) {
	expectApplied(t, fleet(t, "gateway", "add", "--id=shared-c", "--sha="+sha, "--apply"), adminRequest{
		Method: http.MethodPost, Path: "/api/admin/gateways",
		Body: map[string]any{"gatewayId": "shared-c", "sourceSha": sha},
	})
}

func TestGatewayAddWithoutAShaLeavesTheBuildToThePlatform(t *testing.T) {
	expectApplied(t, fleet(t, "gateway", "add", "--id=shared-c", "--apply"), adminRequest{
		Method: http.MethodPost, Path: "/api/admin/gateways",
		Body: map[string]any{"gatewayId": "shared-c"},
	})
}

func TestGatewayAddSendsNoImageFields(t *testing.T) {
	for _, argv := range [][]string{
		{"gateway", "add", "--id=shared-c"},
		{"gateway", "add", "--id=shared-c", "--sha=" + sha},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			for name := range fleet(t, append(argv, "--apply")...).onlyMutation(t).Body {
				if strings.Contains(strings.ToLower(name), "image") {
					t.Fatalf("sent %q", name)
				}
			}
		})
	}
}

func TestGatewayAddNoLongerTakesAnImageTag(t *testing.T) {
	run := fleet(t, "gateway", "add", "--id=shared-c", "--image-tag=v42", "--apply")
	expectNothingSent(t, run)
	expectContains(t, run.stderr, "does not accept --image-tag")
}

func TestGatewayAddRefusals(t *testing.T) {
	cases := map[string][]string{
		"an id that already exists":  {"gateway", "add", "--id=shared-a", "--apply"},
		"an id that is not DNS safe": {"gateway", "add", "--id=Not_Safe", "--apply"},
		"an isolated gateway":        {"gateway", "add", "--id=c", "--class=isolated", "--apply"},
		"an owner":                   {"gateway", "add", "--id=c", "--owner=alan", "--apply"},
	}
	for name, argv := range cases {
		t.Run(name, func(t *testing.T) {
			expectRefused(t, fleet(t, argv...))
		})
	}
}

func TestGatewayRefusesAnythingButAFullLowercaseSha(t *testing.T) {
	for _, argv := range [][]string{
		{"gateway", "deploy", "shared-a", "--sha=main"},
		{"gateway", "deploy", "shared-a", "--sha=" + strings.ToUpper(sha)},
		{"gateway", "deploy", "shared-a", "--sha=" + sha[:12]},
		{"gateway", "add", "--id=shared-c", "--sha=main"},
		{"gateway", "add", "--id=shared-c", "--sha=" + strings.ToUpper(sha)},
		{"gateway", "add", "--id=shared-c", "--sha=" + sha[:12]},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			expectRefused(t, fleet(t, append(argv, "--apply")...))
		})
	}
}

func TestGatewayRollbackRefusesAReleaseThatIsNotAPositiveInteger(t *testing.T) {
	for _, release := range []string{"latest", "0", "-1"} {
		t.Run(release, func(t *testing.T) {
			expectRefused(t, fleet(t, "gateway", "rollback", "shared-a", "--release="+release, "--apply"))
		})
	}
}

func TestGatewayReplaceVMRequiresBothBreakGlassFlags(t *testing.T) {
	expectRefused(t, fleet(t, "gateway", "replace-vm", "iso-grace", "--force", "--apply"))

	full := fleet(t, "gateway", "replace-vm", "iso-grace", "--force", "--accept-boot-data-loss", "--apply")
	if body := full.onlyMutation(t).Body; !reflect.DeepEqual(body, map[string]any{"force": true, "acceptBootDataLoss": true}) {
		t.Fatalf("body %+v", body)
	}
	if !regexp.MustCompile(`(?i)boot disk`).MatchString(full.stdout) {
		t.Fatalf("expected a boot-disk warning in:\n%s", full.stdout)
	}
}

func TestGatewayRestartRefusesExtraPositionalArguments(t *testing.T) {
	expectNothingSent(t, fleet(t, "gateway", "restart", "shared-a", "shared-b", "--apply"))
}

func TestGatewayRestartHasNoForceMode(t *testing.T) {
	expectRefused(t, fleet(t, "gateway", "restart", "iso-grace", "--force", "--apply"))
	expectRefused(t, fleet(t, "gateway", "restart", "iso-grace", "--resolve-force=audit-1", "--apply"))
}

func TestGatewayListIsReadOnlyAndNamesEveryGateway(t *testing.T) {
	run := fleet(t, "gateway", "ls")
	expectRead(t, run)
	for _, id := range []string{"shared-a", "shared-b", "iso-grace", "shared-parked"} {
		expectContains(t, run.stdout, id)
	}
}

func TestGatewayListAllAsksForRetiredGateways(t *testing.T) {
	run := fleet(t, "gateway", "ls", "--all")
	expectRead(t, run)
	if !run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/gateways", Query: map[string]string{"all": "true"}}) {
		t.Fatalf("requests %+v", run.requests)
	}
}

func TestGatewayInspectIsReadOnly(t *testing.T) {
	run := fleet(t, "gateway", "inspect", "iso-grace")
	expectRead(t, run)
	expectContains(t, run.stdout, "iso-grace")
}

func TestGatewayInspectShowsPodsAndLastError(t *testing.T) {
	run := fleet(t, "gateway", "inspect", "iso-grace")
	expectRead(t, run)
	expectContains(t, run.stdout, "pod-iso-grace")
	expectContains(t, run.stdout, "ensure failed on iso-grace")
}

func TestGatewayListShowsTheVMStateOfIsolatedGateways(t *testing.T) {
	run := fleet(t, "gateway", "ls")
	expectRead(t, run)
	expectContains(t, run.stdout, "VM")
	expectContains(t, lineWith(t, run.stdout, "iso-grace"), "suspended(idle)")
	if strings.Contains(lineWith(t, run.stdout, "shared-a"), "suspended") {
		t.Fatalf("a shared gateway has no VM:\n%s", run.stdout)
	}
	if !run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/gateways/iso-grace/details"}) {
		t.Fatalf("requests %+v", run.requests)
	}
	if run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/gateways/shared-a/details"}) {
		t.Fatalf("read details of a shared gateway: %+v", run.requests)
	}
}

func TestGatewayListPrintsWhatItReadAndFailsWhenAVMStateCouldNotBeRead(t *testing.T) {
	run := fleetWith(t, fixture, runOptions{detailsFailWith: http.StatusInternalServerError}, "gateway", "ls")
	if run.exit == 0 {
		t.Fatalf("expected a failure:\n%s", run.stdout)
	}
	expectContains(t, lineWith(t, run.stdout, "iso-grace"), "unknown")
	expectContains(t, lineWith(t, run.stdout, "shared-a"), "ready")
	expectContains(t, run.stderr, "details are unavailable")
	expectContains(t, run.stderr, "could not read the VM state of 1 of 1 isolated gateways")
}

func withIsolatedGateway(id, owner, vm string) fleetFixture {
	changed := fixture
	changed.gateways = append(append([]fixtureGateway{}, fixture.gateways...), fixtureGateway{id: id, class: "isolated", desired: "running", owner: owner, vm: vm})
	return changed
}

func TestGatewayListReadsAtMostFourVMStatesAtOnce(t *testing.T) {
	many := fixture
	many.gateways = append([]fixtureGateway{}, fixture.gateways...)
	for index := range 12 {
		many.gateways = append(many.gateways, fixtureGateway{id: fmt.Sprintf("iso-%02d", index), class: "isolated", desired: "running", owner: "u-grace", vm: "RUNNING"})
	}
	run := fleetWith(t, many, runOptions{detailsPause: 20 * time.Millisecond}, "gateway", "ls")
	if run.exit != 0 {
		t.Fatalf("exit %d: %s", run.exit, run.stderr)
	}
	if run.detailsPeak > 4 {
		t.Fatalf("read %d gateway details at once; expected at most 4", run.detailsPeak)
	}
}

func TestGatewayListNamesEachGatewayWhoseVMStateCouldNotBeRead(t *testing.T) {
	two := withIsolatedGateway("iso-alan", "u-alan", "RUNNING")
	run := fleetWith(t, two, runOptions{detailsFailWith: http.StatusInternalServerError, detailsFailFor: "iso-alan"}, "gateway", "ls")
	if run.exit == 0 {
		t.Fatalf("expected a failure:\n%s", run.stdout)
	}
	expectContains(t, lineWith(t, run.stdout, "iso-grace"), "suspended")
	expectContains(t, lineWith(t, run.stdout, "iso-alan"), "unknown")
	expectContains(t, lineWith(t, run.stderr, "details are unavailable"), "iso-alan")
	expectContains(t, run.stderr, "could not read the VM state of 1 of 2 isolated gateways")
}

func TestAnInterruptWhileReadingVMStatesFails(t *testing.T) {
	run := fleetWith(t, fixture, runOptions{interruptDetails: true}, "gateway", "ls")
	if run.exit == 0 {
		t.Fatalf("expected a failure:\n%s", run.stdout)
	}
	expectContains(t, run.stderr, "interrupted")
}

func TestGatewayInspectShowsTheGatewayAsFields(t *testing.T) {
	run := fleet(t, "gateway", "inspect", "iso-grace")
	if strings.HasPrefix(strings.TrimSpace(run.stdout), "{") {
		t.Fatalf("expected fields, not JSON:\n%s", run.stdout)
	}
	expectContains(t, lineWith(t, run.stdout, "vm"), "suspended(idle)")
	expectContains(t, lineWith(t, run.stdout, "owner"), "u-grace")
	expectContains(t, lineWith(t, run.stdout, "grace@example.test"), "grace")
	expectContains(t, lineWith(t, run.stdout, "op-9"), "restart-gateway")
}

func firstPod(summary map[string]any) map[string]any {
	return summary["podDiagnostics"].(map[string]any)["pods"].([]map[string]any)[0]
}

func TestGatewayInspectReadsPodReadinessFromItsContainers(t *testing.T) {
	run := fleet(t, "gateway", "inspect", "iso-grace")
	row := lineWith(t, run.stdout, "pod-iso-grace")
	expectContains(t, row, "ready 2/2")
	if strings.Contains(row, "not ready") {
		t.Fatalf("a running pod with every container ready is ready:\n%s", row)
	}
}

func TestAPodWithAContainerThatIsNotReadyIsNotReady(t *testing.T) {
	alter := func(_ string, summary map[string]any) { firstPod(summary)["readyContainers"] = 1 }
	run := fleetWith(t, fixture, runOptions{alterSummary: alter}, "gateway", "inspect", "iso-grace")
	expectContains(t, lineWith(t, run.stdout, "pod-iso-grace"), "not ready 1/2")
}

func TestAPodThatIsNotRunningIsNotReadyAndNamesItsPhase(t *testing.T) {
	alter := func(_ string, summary map[string]any) { firstPod(summary)["phase"] = "Pending" }
	run := fleetWith(t, fixture, runOptions{alterSummary: alter}, "gateway", "inspect", "iso-grace")
	row := lineWith(t, run.stdout, "pod-iso-grace")
	expectContains(t, row, "not ready 2/2")
	expectContains(t, row, "Pending")
}

func oddDisplayFields(id string, summary map[string]any) {
	if id != "shared-a" {
		return
	}
	summary["lastError"] = map[string]any{"message": 42}
	summary["podDiagnostics"] = map[string]any{"pods": "unavailable"}
	summary["mountedUsers"] = "two"
	summary["status"] = 7
	summary["openclawVersion"] = map[string]any{"major": 2026}
}

func TestOddDisplayFieldsNeverBlockAMutation(t *testing.T) {
	for _, argv := range [][]string{
		{"gateway", "park", "shared-a"},
		{"gateway", "restart", "shared-a"},
		{"gateway", "deploy", "shared-a", "--sha=" + strings.Repeat("a", 40)},
	} {
		run := fleetWith(t, fixture, runOptions{alterSummary: oddDisplayFields}, argv...)
		if run.exit != 0 {
			t.Fatalf("%v: exit %d: %s", argv, run.exit, run.stderr)
		}
		run.onlyDryRun(t)
	}
}

func TestOddDisplayFieldsAreShownAsSent(t *testing.T) {
	run := fleetWith(t, fixture, runOptions{alterSummary: oddDisplayFields}, "gateway", "inspect", "shared-a")
	if run.exit != 0 {
		t.Fatalf("exit %d: %s", run.exit, run.stderr)
	}
	expectContains(t, lineWith(t, run.stdout, "last error"), "42")
	expectContains(t, lineWith(t, run.stdout, "pods"), "unavailable")
	listed := fleetWith(t, fixture, runOptions{alterSummary: oddDisplayFields}, "gateway", "ls")
	expectContains(t, lineWith(t, listed.stdout, "shared-a"), "7")
}

func TestGatewayInspectOfAnUnknownGatewaySendsNoDetailsRead(t *testing.T) {
	run := fleet(t, "gateway", "inspect", "nowhere")
	expectRefused(t, run)
	expectContains(t, run.stderr, `unknown gateway "nowhere"`)
}

func TestGatewayReleasesIsReadOnly(t *testing.T) {
	expectRead(t, fleet(t, "gateway", "releases", "shared-a"))
}

func TestGwIsShortForGateway(t *testing.T) {
	expectApplied(t, fleet(t, "gw", "park", "shared-a", "--apply"), adminRequest{Method: http.MethodPatch, Path: "/api/admin/gateways/shared-a", Body: map[string]any{"desiredStatus": "paused"}})
}

func TestRetirementLookupIncludesPreviousClaims(t *testing.T) {
	for _, action := range []string{"retire", "restart"} {
		run := fleet(t, "gateway", action, "shared-b")
		run.onlyDryRun(t)
		if got := run.requests[0]; got.Path != "/api/admin/gateways" || (got.Query["all"] == "true") != (action == "retire") {
			t.Fatalf("%s lookup: %+v", action, got)
		}
	}
}

func TestGatewayQuarantineOrphanedAgents(t *testing.T) {
	for _, args := range [][]string{
		{"gateway", "quarantine-orphaned-agents", "Not_Safe"},
		{"gateway", "quarantine-orphaned-agents", "iso-grace", "--operation-id=bad/id"},
		{"gateway", "quarantine-orphaned-agents", "iso-grace", "--operation-id=   "},
	} {
		expectNothingSent(t, fleet(t, args...))
	}

	shared := fleet(t, "gateway", "quarantine-orphaned-agents", "shared-a", "--apply")
	expectRefused(t, shared)
	expectContains(t, shared.stderr, "not an isolated gateway")

	offline := fleet(t, "gateway", "quarantine-orphaned-agents", "iso-grace", "--operation-id=op-q-1", "--offline")
	expectRead(t, offline)
	if len(offline.requests) != 0 {
		t.Fatalf("--offline sent requests: %+v", offline.requests)
	}
	expectContains(t, offline.stdout, "POST /api/admin/isolated-gateways/iso-grace/quarantine-orphaned-agents")
	expectContains(t, offline.stdout, `"operationId": "op-q-1"`)
	expectContains(t, offline.stdout, "dry run, nothing sent")

	dryRun := fleet(t, "gw", "quarantine-orphaned-agents", "iso-grace")
	expectRead(t, dryRun)
	req := dryRun.onlyDryRun(t)
	if req.Method != http.MethodPost || req.Path != "/api/admin/isolated-gateways/iso-grace/quarantine-orphaned-agents" || !reflect.DeepEqual(req.Body, map[string]any{}) {
		t.Fatalf("unexpected dry-run request: %+v", req)
	}
	expectContains(t, dryRun.stdout, "would quarantine:")
	expectContains(t, dryRun.stdout, "octogee-grace-coach")
	expectContains(t, dryRun.stdout, "dry run, nothing changed")

	dryRunJSON := fleet(t, "gateway", "quarantine-orphaned-agents", "iso-grace", "--format=json")
	doc := decodeJSON(t, dryRunJSON)
	if doc["dryRun"] != true || doc["checked"] != true {
		t.Fatalf("unexpected dry-run json: %+v", doc)
	}
	expectContains(t, dryRunJSON.stdout, "octogee-grace-coach")

	applied := fleet(t, "gateway", "quarantine-orphaned-agents", "iso-grace", "--operation-id=op-q-2", "--idempotency-key=q-1", "--apply")
	if applied.exit != 0 {
		t.Fatalf("exit %d: %s", applied.exit, applied.stderr)
	}
	mut := applied.mutations()[0]
	if len(applied.mutations()) != 1 || mut.Method != http.MethodPost || mut.Path != "/api/admin/isolated-gateways/iso-grace/quarantine-orphaned-agents" || !reflect.DeepEqual(mut.Body, map[string]any{"operationId": "op-q-2"}) || mut.idempotencyKey != "q-1" {
		t.Fatalf("unexpected mutation: %+v", mut)
	}
	expectContains(t, applied.stdout, "quarantined=octogee-grace-coach")
	expectContains(t, applied.stdout, "quarantineDir=.migration-publications/grace/quarantined-orphaned-agents-op-quarantine")
	expectContains(t, applied.stdout, "ops inspect op-quarantine")

	asJSON := fleet(t, "gateway", "quarantine-orphaned-agents", "iso-grace", "--format=json", "--apply")
	var jsonDoc struct {
		DryRun   bool `json:"dryRun"`
		Response struct {
			GatewayID     string   `json:"gatewayId"`
			OperationID   string   `json:"operationId"`
			Quarantined   []string `json:"quarantined"`
			QuarantineDir string   `json:"quarantineDir"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(asJSON.stdout), &jsonDoc); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, asJSON.stdout)
	}
	if jsonDoc.DryRun || jsonDoc.Response.GatewayID != "iso-grace" || jsonDoc.Response.OperationID != "op-quarantine" || len(jsonDoc.Response.Quarantined) != 1 {
		t.Fatalf("unexpected json doc: %+v", jsonDoc)
	}

	refused := fleetWith(t, fixture, runOptions{refuseApplyWith: http.StatusConflict}, "gateway", "quarantine-orphaned-agents", "iso-grace", "--apply")
	if refused.exit == 0 {
		t.Fatalf("expected conflict error, got stdout=%s", refused.stdout)
	}
	expectContains(t, refused.stderr, "409")
}

func TestGatewayRetireOwned(t *testing.T) {
	for _, args := range [][]string{
		{"gateway", "retire-owned", "iso-grace"},
		{"gateway", "retire-owned", "iso-grace", "--reason=   "},
		{"gateway", "retire-owned", "Not_Safe", "--reason=operator-terminated"},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--generation=0"},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--generation=abc"},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--lease-id=  "},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--owner=  "},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--offline"},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--owner=u-grace", "--offline"},
	} {
		expectNothingSent(t, fleet(t, args...))
	}

	shared := fleet(t, "gateway", "retire-owned", "shared-a", "--reason=operator-terminated", "--apply")
	expectRefused(t, shared)
	expectContains(t, shared.stderr, "not an isolated gateway")

	missingGen := fleetWith(t, fixture, runOptions{alterSummary: func(id string, summary map[string]any) {
		if id == "iso-grace" {
			summary["disposableRuntime"] = nil
		}
	}}, "gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--apply")
	expectRefused(t, missingGen)
	expectContains(t, missingGen.stderr, "--generation")

	offline := fleet(t, "gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--owner=u-grace", "--generation=2", "--offline")
	expectRead(t, offline)
	if len(offline.requests) != 0 {
		t.Fatalf("--offline sent requests: %+v", offline.requests)
	}
	expectContains(t, offline.stdout, "POST /api/admin/isolated-gateways/iso-grace/retire-owned")
	expectContains(t, offline.stdout, `"ownerUid": "u-grace"`)
	expectContains(t, offline.stdout, `"generation": 2`)
	expectContains(t, offline.stdout, "dry run, nothing sent")

	dryRun := fleet(t, "gw", "retire-owned", "iso-grace", "--reason=operator-terminated")
	expectRead(t, dryRun)
	if got := dryRun.requests[0]; got.Path != "/api/admin/gateways" || got.Query["all"] != "true" {
		t.Fatalf("expected all=true gateway lookup, got %+v", got)
	}
	req := dryRun.onlyDryRun(t)
	wantAuto := map[string]any{"ownerUid": "u-grace", "generation": float64(1), "leaseId": "lease-iso-grace", "reason": "operator-terminated"}
	if req.Method != http.MethodPost || req.Path != "/api/admin/isolated-gateways/iso-grace/retire-owned" || !reflect.DeepEqual(req.Body, wantAuto) {
		t.Fatalf("unexpected dry-run request: %+v want body %+v", req, wantAuto)
	}
	expectContains(t, dryRun.stdout, "dry run, nothing changed")

	override := fleet(t, "gateway", "retire-owned", "iso-grace", "--reason=activation-failed", "--lease-id=lease-custom", "--generation=3", "--idempotency-key=ret-1", "--apply")
	if override.exit != 0 {
		t.Fatalf("exit %d: %s", override.exit, override.stderr)
	}
	mut := override.mutations()[0]
	wantOverride := map[string]any{"ownerUid": "u-grace", "generation": float64(3), "leaseId": "lease-custom", "reason": "activation-failed"}
	if len(override.mutations()) != 1 || mut.Method != http.MethodPost || mut.Path != "/api/admin/isolated-gateways/iso-grace/retire-owned" || !reflect.DeepEqual(mut.Body, wantOverride) || mut.idempotencyKey != "ret-1" {
		t.Fatalf("unexpected mutation: %+v want body %+v", mut, wantOverride)
	}
	expectContains(t, override.stdout, "retired=true")
	expectContains(t, override.stdout, "ops inspect placement-retire-u-grace-iso-grace-g1")

	asJSON := fleet(t, "gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--format=json", "--apply")
	var jsonDoc struct {
		DryRun   bool `json:"dryRun"`
		Response struct {
			GatewayID   string `json:"gatewayId"`
			OperationID string `json:"operationId"`
			Retired     bool   `json:"retired"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(asJSON.stdout), &jsonDoc); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, asJSON.stdout)
	}
	if jsonDoc.DryRun || jsonDoc.Response.GatewayID != "iso-grace" || !jsonDoc.Response.Retired || jsonDoc.Response.OperationID != "placement-retire-u-grace-iso-grace-g1" {
		t.Fatalf("unexpected json doc: %+v", jsonDoc)
	}

	refused := fleetWith(t, fixture, runOptions{refuseApplyWith: http.StatusConflict, errorCode: "precondition-failed", errorReason: "retirement-blocked"}, "gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--apply")
	if refused.exit == 0 {
		t.Fatalf("expected conflict error, got stdout=%s", refused.stdout)
	}
	expectContains(t, refused.stderr, "409 precondition-failed, reason retirement-blocked")
}

func TestGatewayRetireOwnedContractValidation(t *testing.T) {
	invalid := [][]string{
		{"gateway", "retire-owned", "iso-grace", "--reason=bogus-reason"},
		{"gateway", "retire-owned", "iso-grace", "--reason=owned-gateway-not-kept"},
		{"gateway", "retire-owned", "iso-grace", "--reason=owned-gateway-not-kept", "--expected-desired-status=running"},
		{"gateway", "retire-owned", "iso-grace", "--reason=owned-gateway-not-kept", "--expected-updated-at=100"},
		{"gateway", "retire-owned", "iso-grace", "--reason=owned-gateway-not-kept", "--expected-desired-status=retired", "--expected-updated-at=100"},
		{"gateway", "retire-owned", "iso-grace", "--reason=owned-gateway-not-kept", "--expected-desired-status=paused", "--expected-updated-at=-1"},
		{"gateway", "retire-owned", "iso-grace", "--reason=owned-gateway-not-kept", "--expected-desired-status=paused", "--expected-updated-at=abc"},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--authoritative-gateway=  "},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--authoritative-lease-status=  "},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--authoritative-lease-status=returning"},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--authoritative-gateway=shared-a", "--authoritative-lease-status=idle"},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--telemetry-fence-op=  "},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--telemetry-fence-status=  "},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--telemetry-fence-status=succeeded"},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--telemetry-fence-op=op-t1", "--telemetry-fence-status=pending"},
		{"gateway", "retire-owned", "iso-grace", "--reason=operator-terminated", "--zero-workload-recovery-op=  "},
	}
	for _, args := range invalid {
		t.Run("reject/"+strings.Join(args[3:], " "), func(t *testing.T) {
			expectNothingSent(t, fleet(t, args...))
		})
	}

	validReasons := []string{
		"provisioning-timeout",
		"provisioning-target-paused",
		"builder-authorization-ended",
		"activation-failed",
		"builder-returned",
		"operator-terminated",
		"parked-computer-replaced",
		"owned-gateway-not-kept",
	}
	for _, reason := range validReasons {
		t.Run("accept/"+reason, func(t *testing.T) {
			args := []string{"gateway", "retire-owned", "iso-grace", "--reason=" + reason, "--owner=u-grace", "--generation=1", "--offline"}
			if reason == "owned-gateway-not-kept" {
				args = append(args, "--expected-desired-status=draining", "--expected-updated-at=0")
			}
			run := fleet(t, args...)
			expectRead(t, run)
			if len(run.requests) != 0 {
				t.Fatalf("--offline sent requests: %+v", run.requests)
			}
			expectContains(t, run.stdout, `"reason": "`+reason+`"`)
		})
	}

	full := fleet(t,
		"gateway", "retire-owned", "iso-grace",
		"--reason=owned-gateway-not-kept",
		"--expected-desired-status=paused",
		"--expected-updated-at=1794268800000",
		"--authoritative-gateway=shared-a",
		"--authoritative-lease-status=activating",
		"--telemetry-fence-op=op-fence-1",
		"--telemetry-fence-status=terminal-failure",
		"--zero-workload-recovery-op=op-rec-0",
		"--apply",
	)
	if full.exit != 0 {
		t.Fatalf("exit %d: %s", full.exit, full.stderr)
	}
	want := map[string]any{
		"ownerUid":                        "u-grace",
		"generation":                      float64(1),
		"leaseId":                         "lease-iso-grace",
		"reason":                          "owned-gateway-not-kept",
		"expectedDesiredStatus":           "paused",
		"expectedUpdatedAt":               float64(1794268800000),
		"authoritativeGatewayId":          "shared-a",
		"authoritativeLeaseStatus":        "activating",
		"telemetryFenceOperationId":       "op-fence-1",
		"telemetryFenceStatus":            "terminal-failure",
		"zeroWorkloadRecoveryOperationId": "op-rec-0",
	}
	mut := full.onlyMutation(t)
	if mut.Method != http.MethodPost || mut.Path != "/api/admin/isolated-gateways/iso-grace/retire-owned" || !reflect.DeepEqual(mut.Body, want) {
		t.Fatalf("unexpected mutation: %+v\nwant body: %+v", mut, want)
	}
}
