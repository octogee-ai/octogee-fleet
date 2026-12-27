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
		{[]string{"gateway", "wake", "iso-grace"}, adminRequest{Method: http.MethodPost, Path: prefix + "iso-grace/wake", Body: map[string]any{}}},
		{[]string{"gateway", "wake", "iso-grace", "--reason=operator check"}, adminRequest{Method: http.MethodPost, Path: prefix + "iso-grace/wake", Body: map[string]any{"reason": "operator check"}}},
		{[]string{"gateway", "sleep", "iso-grace"}, adminRequest{Method: http.MethodPost, Path: prefix + "iso-grace/sleep", Body: map[string]any{}}},
		{[]string{"gateway", "sleep", "iso-grace", "--reason=maintenance", "--force"}, adminRequest{Method: http.MethodPost, Path: prefix + "iso-grace/sleep", Body: map[string]any{"reason": "maintenance", "force": true}}},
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

func TestGatewayListProjectsSleepStatesInStatusColumn(t *testing.T) {
	alter := func(id string, summary map[string]any) {
		switch id {
		case "iso-grace":
			summary["sleep"] = map[string]any{
				"sleepState":        "sleeping",
				"sleepEpoch":        42,
				"sleepDriver":       "gke-pod-snapshot",
				"wakeMode":          "snapshot",
				"lastActivityAt":    minutesAgo(15),
				"lastStateChangeAt": minutesAgo(10),
			}
		case "shared-a":
			summary["sleep"] = map[string]any{
				"state":             "waking",
				"epoch":             7,
				"driver":            "gke-pod-snapshot",
				"wakeMode":          "cold_upgrade",
				"lastActivityAt":    minutesAgo(5),
				"lastStateChangeAt": minutesAgo(1),
			}
		case "shared-b":
			summary["sleep"] = map[string]any{
				"sleepState": "sleeping_prep",
				"sleepEpoch": 3,
			}
		case "shared-parked":
			summary["status"] = "paused"
			summary["sleep"] = map[string]any{
				"sleepState": "sleeping",
				"sleepEpoch": 9,
			}
		}
	}

	run := fleetWith(t, fixture, runOptions{alterSummary: alter}, "gateway", "ls")
	expectRead(t, run)

	header := strings.Fields(lineWith(t, run.stdout, "GATEWAY"))
	for id, wantStatus := range map[string]string{
		"iso-grace":     "sleeping",
		"shared-a":      "waking",
		"shared-b":      "sleeping_prep",
		"shared-parked": "paused",
	} {
		row := lineWith(t, run.stdout, id)
		fields := strings.Fields(row)
		if len(fields) != len(header) {
			t.Fatalf("%s: piped row split into %d fields under %d headers:\n%s", id, len(fields), len(header), run.stdout)
		}
		if fields[3] != wantStatus {
			t.Fatalf("%s: status column = %q, want %q\n%s", id, fields[3], wantStatus, run.stdout)
		}
	}

	// Awake sleep state leaves the gateway's reported readiness status intact.
	awake := fleetWith(t, fixture, runOptions{alterSummary: func(id string, summary map[string]any) {
		if id == "iso-grace" {
			summary["sleep"] = map[string]any{"sleepState": "awake", "sleepEpoch": 43}
		}
	}}, "gateway", "ls")
	expectRead(t, awake)
	if fields := strings.Fields(lineWith(t, awake.stdout, "iso-grace")); fields[3] != "ready" {
		t.Fatalf("awake gateway status = %q, want ready\n%s", fields[3], awake.stdout)
	}

	// Colouring sleep states preserves table column alignment.
	plain := fleetWith(t, fixture, runOptions{env: map[string]string{"FORCE_COLOR": "1", "NO_COLOR": "1"}, alterSummary: alter}, "gateway", "ls")
	coloured := fleetWith(t, fixture, runOptions{env: map[string]string{"FORCE_COLOR": "1"}, alterSummary: alter}, "gateway", "ls")
	if got := ansiPattern.ReplaceAllString(coloured.stdout, ""); got != plain.stdout {
		t.Fatalf("coloured sleep table misaligned:\n%s\nplain:\n%s", got, plain.stdout)
	}
	expectContains(t, lineWith(t, coloured.stdout, "iso-grace"), ansiYellow+"sleeping"+ansiReset)
	expectContains(t, lineWith(t, coloured.stdout, "shared-a"), ansiYellow+"waking"+ansiReset)
	expectContains(t, lineWith(t, coloured.stdout, "shared-b"), ansiYellow+"sleeping_prep"+ansiReset)

	// --format=json preserves the sleep sub-object verbatim.
	asJSON := fleetWith(t, fixture, runOptions{alterSummary: alter}, "gateway", "ls", "--format=json")
	doc := decodeJSON(t, asJSON)
	gateways := doc["gateways"].([]any)
	found := false
	for _, item := range gateways {
		gw := item.(map[string]any)
		if gw["gatewayId"] != "iso-grace" {
			continue
		}
		found = true
		sleep := gw["sleep"].(map[string]any)
		if sleep["sleepState"] != "sleeping" || sleep["sleepEpoch"] != float64(42) || sleep["sleepDriver"] != "gke-pod-snapshot" || sleep["wakeMode"] != "snapshot" {
			t.Fatalf("sleep JSON not preserved verbatim: %+v", sleep)
		}
	}
	if !found {
		t.Fatal("iso-grace missing from JSON output")
	}
}

func TestGatewayInspectShowsSleepMetadataAndPreservesJSON(t *testing.T) {
	nextWake := fixedNow.Add(30 * time.Minute).UnixMilli()
	canonicalSleep := func(id string, summary map[string]any) {
		if id != "iso-grace" {
			return
		}
		summary["sleep"] = map[string]any{
			"sleepState":          "sleeping",
			"sleepEpoch":          42,
			"sleepDriver":         "gke-pod-snapshot",
			"wakeMode":            "snapshot",
			"lastActivityAt":      minutesAgo(15),
			"lastStateChangeAt":   minutesAgo(10),
			"lastWokeAt":          minutesAgo(60),
			"nextScheduledWakeAt": nextWake,
			"lastSleepError":      "previous checkpoint timed out",
		}
	}

	// Default fixture without sleep omits the Sleep section cleanly.
	withoutSleep := fleet(t, "gateway", "inspect", "iso-grace")
	expectRead(t, withoutSleep)
	if strings.Contains(withoutSleep.stdout, "\nSleep\n") {
		t.Fatalf("unexpected Sleep section without sleep metadata:\n%s", withoutSleep.stdout)
	}

	// Piped text output shows all sleep fields with absolute RFC3339 timestamps.
	run := fleetWith(t, fixture, runOptions{alterSummary: canonicalSleep}, "gateway", "inspect", "iso-grace")
	expectRead(t, run)
	expectContains(t, lineWith(t, run.stdout, "status"), "sleeping")
	expectContains(t, run.stdout, "\nSleep\n")
	expectContains(t, lineWith(t, run.stdout, "state  "), "sleeping")
	expectContains(t, lineWith(t, run.stdout, "epoch"), "42")
	expectContains(t, lineWith(t, run.stdout, "driver"), "gke-pod-snapshot")
	expectContains(t, lineWith(t, run.stdout, "wake mode"), "snapshot")
	expectContains(t, lineWith(t, run.stdout, "last activity"), "2026-11-09T23:50:00Z")
	expectContains(t, lineWith(t, run.stdout, "last state change"), "2026-11-09T23:55:00Z")
	expectContains(t, lineWith(t, run.stdout, "last woke"), "2026-11-09T23:05:00Z")
	expectContains(t, lineWith(t, run.stdout, "next scheduled wake"), "2026-11-10T00:35:00Z")
	expectContains(t, lineWith(t, run.stdout, "last sleep error"), "previous checkpoint timed out")

	// Terminal output formats relative timestamps (including future scheduled wake) and colour tones.
	tty := fleetWith(t, fixture, runOptions{env: map[string]string{"FORCE_COLOR": "1"}, alterSummary: canonicalSleep}, "gateway", "inspect", "iso-grace")
	expectRead(t, tty)
	expectContains(t, tty.stdout, "15m ago")
	expectContains(t, tty.stdout, "30m from now")
	expectContains(t, tty.stdout, ansiRed+"previous checkpoint timed out"+ansiReset)

	// Short field names (octogee-cloud sleepSummaryView: state/epoch/driver) and epoch=0 work identically.
	shortSleep := func(id string, summary map[string]any) {
		if id != "iso-grace" {
			return
		}
		summary["sleep"] = map[string]any{
			"state":             "awake",
			"epoch":             0,
			"driver":            "noop",
			"wakeMode":          "cold_boot",
			"lastActivityAt":    minutesAgo(2),
			"lastStateChangeAt": minutesAgo(2),
		}
	}
	shortRun := fleetWith(t, fixture, runOptions{alterSummary: shortSleep}, "gateway", "inspect", "iso-grace")
	expectRead(t, shortRun)
	expectContains(t, lineWith(t, shortRun.stdout, "state  "), "awake")
	expectContains(t, lineWith(t, shortRun.stdout, "epoch"), "0")
	expectContains(t, lineWith(t, shortRun.stdout, "driver"), "noop")
	expectContains(t, lineWith(t, shortRun.stdout, "wake mode"), "cold_boot")
	if strings.Contains(shortRun.stdout, "last sleep error") || strings.Contains(shortRun.stdout, "next scheduled wake") || strings.Contains(shortRun.stdout, "last woke") {
		t.Fatalf("optional absent sleep fields should be omitted:\n%s", shortRun.stdout)
	}

	// --format=json preserves gateway.sleep verbatim.
	asJSON := fleetWith(t, fixture, runOptions{alterSummary: canonicalSleep}, "gateway", "inspect", "iso-grace", "--format=json")
	doc := decodeJSON(t, asJSON)
	sleep := doc["gateway"].(map[string]any)["sleep"].(map[string]any)
	if sleep["sleepState"] != "sleeping" || sleep["sleepEpoch"] != float64(42) || sleep["lastSleepError"] != "previous checkpoint timed out" || sleep["nextScheduledWakeAt"] != float64(nextWake) {
		t.Fatalf("inspect JSON did not preserve sleep verbatim: %+v", sleep)
	}
}

func TestMalformedAndHostileSleepFieldsAreHandledSafely(t *testing.T) {
	malformed := func(id string, summary map[string]any) {
		if id == "iso-grace" {
			summary["sleep"] = "corrupt-sleep-payload"
		}
	}
	// Malformed sleep metadata never blocks mutations or listing.
	wakeDry := fleetWith(t, fixture, runOptions{alterSummary: malformed}, "gateway", "wake", "iso-grace")
	expectRead(t, wakeDry)
	wakeDry.onlyDryRun(t)

	listed := fleetWith(t, fixture, runOptions{alterSummary: malformed}, "gateway", "ls")
	expectRead(t, listed)
	expectContains(t, lineWith(t, listed.stdout, "iso-grace"), "ready")

	inspected := fleetWith(t, fixture, runOptions{alterSummary: malformed}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspected)
	expectContains(t, inspected.stdout, `corrupt-sleep-payload`)

	// Hostile escape sequences in sleep metadata are escaped before reaching the terminal.
	hostile := func(id string, summary map[string]any) {
		if id == "iso-grace" {
			summary["sleep"] = map[string]any{
				"sleepState":     "sleeping",
				"sleepDriver":    "driver" + clearScreen,
				"lastSleepError": "failed\x1b[31m\nforged",
			}
		}
	}
	escaped := fleetWith(t, fixture, runOptions{alterSummary: hostile}, "gateway", "inspect", "iso-grace")
	expectRead(t, escaped)
	expectNoControlCharacters(t, escaped.stdout)
	expectContains(t, escaped.stdout, `driver\x1b[2J`)
	expectContains(t, escaped.stdout, `failed\x1b[31m\x0aforged`)
}

func TestGatewayWakeAndSleepLifecycle(t *testing.T) {
	// Invalid arguments / flags send nothing.
	for _, args := range [][]string{
		{"gateway", "wake", "iso-grace", "--force"},
		{"gateway", "wake", "iso-grace", "--force", "--apply"},
		{"gateway", "wake", "iso-grace", "extra"},
		{"gateway", "sleep", "iso-grace", "extra"},
		{"gateway", "wake", "iso-grace", "--reason=   "},
		{"gateway", "sleep", "iso-grace", "--reason=   "},
		{"gateway", "wake", "iso-grace", "--offline", "--apply"},
		{"gateway", "sleep", "iso-grace", "--offline", "--apply"},
	} {
		t.Run("reject/"+strings.Join(args, " "), func(t *testing.T) {
			expectNothingSent(t, fleet(t, args...))
		})
	}

	// Unknown gateway is refused before any mutation or dry run.
	for _, verb := range []string{"wake", "sleep"} {
		run := fleet(t, "gateway", verb, "nowhere", "--apply")
		expectRefused(t, run)
		expectContains(t, run.stderr, `unknown gateway "nowhere"`)
	}

	// Offline prints planned request without sending a dry-run POST.
	wakeOffline := fleet(t, "gw", "wake", "iso-grace", "--reason=operator check", "--offline")
	expectRead(t, wakeOffline)
	if len(wakeOffline.dryRuns()) != 0 {
		t.Fatalf("--offline sent dry run: %+v", wakeOffline.dryRuns())
	}
	expectContains(t, wakeOffline.stdout, "POST /api/admin/gateways/iso-grace/wake")
	expectContains(t, wakeOffline.stdout, `"reason": "operator check"`)
	expectContains(t, wakeOffline.stdout, "dry run, nothing sent")

	sleepOffline := fleet(t, "gw", "sleep", "iso-grace", "--reason=maintenance", "--force", "--offline")
	expectRead(t, sleepOffline)
	if len(sleepOffline.dryRuns()) != 0 {
		t.Fatalf("--offline sent dry run: %+v", sleepOffline.dryRuns())
	}
	expectContains(t, sleepOffline.stdout, "POST /api/admin/gateways/iso-grace/sleep")
	expectContains(t, sleepOffline.stdout, `"force": true`)
	expectContains(t, sleepOffline.stdout, `"reason": "maintenance"`)
	expectContains(t, sleepOffline.stdout, "--force bypasses active-work checks")
	expectContains(t, sleepOffline.stdout, "dry run, nothing sent")

	// Dry run by default checks with Admin API without mutating.
	sleepDry := fleet(t, "gateway", "sleep", "iso-grace", "--force")
	expectRead(t, sleepDry)
	dryReq := sleepDry.onlyDryRun(t)
	if dryReq.Method != http.MethodPost || dryReq.Path != "/api/admin/gateways/iso-grace/sleep" || !reflect.DeepEqual(dryReq.Body, map[string]any{"force": true}) {
		t.Fatalf("unexpected sleep dry-run request: %+v", dryReq)
	}
	expectContains(t, sleepDry.stdout, "forced: yes")
	expectContains(t, sleepDry.stdout, "dry run, nothing changed")

	// --force warning goes to stderr in --format=json mode.
	sleepDryJSON := fleet(t, "gateway", "sleep", "iso-grace", "--force", "--reason=drain", "--format=json")
	doc := decodeJSON(t, sleepDryJSON)
	if doc["dryRun"] != true || doc["checked"] != true {
		t.Fatalf("unexpected sleep dry-run JSON: %+v", doc)
	}
	reqDoc := doc["request"].(map[string]any)
	if reqDoc["method"] != "POST" || reqDoc["path"] != "/api/admin/gateways/iso-grace/sleep" {
		t.Fatalf("unexpected request doc: %+v", reqDoc)
	}
	expectContains(t, sleepDryJSON.stderr, "--force bypasses active-work checks")

	// --apply sends idempotency key and reports operation id + follow-up command.
	wakeApplied := fleet(t, "gateway", "wake", "iso-grace", "--reason=support", "--idempotency-key=wake-1", "--apply")
	if wakeApplied.exit != 0 {
		t.Fatalf("exit %d: %s", wakeApplied.exit, wakeApplied.stderr)
	}
	mut := wakeApplied.mutations()
	if len(mut) != 1 || mut[0].Path != "/api/admin/gateways/iso-grace/wake" || mut[0].idempotencyKey != "wake-1" || !reflect.DeepEqual(mut[0].Body, map[string]any{"reason": "support"}) {
		t.Fatalf("unexpected wake mutation: %+v", mut)
	}
	expectContains(t, wakeApplied.stdout, "applied: wake of iso-grace queued")
	expectContains(t, wakeApplied.stdout, "operation op-wake")
	expectContains(t, wakeApplied.stdout, "ops inspect op-wake")

	sleepAppliedJSON := fleet(t, "gateway", "sleep", "iso-grace", "--reason=idle-sweep", "--format=json", "--apply")
	appliedDoc := decodeJSON(t, sleepAppliedJSON)
	if appliedDoc["dryRun"] != false {
		t.Fatalf("expected dryRun=false: %+v", appliedDoc)
	}
	resp := appliedDoc["response"].(map[string]any)
	if resp["gatewayId"] != "iso-grace" || resp["sleepState"] != "sleeping_prep" || resp["operationId"] != "op-sleep" {
		t.Fatalf("unexpected sleep applied response: %+v", resp)
	}

	// Admin API refusal on dry run and apply surfaces status, code and message.
	dryRefused := fleetWith(t, fixture, runOptions{refuseDryRunWith: http.StatusConflict, errorCode: "gateway_not_wakeable", errorMessage: "gateway is preparing to sleep"}, "gateway", "wake", "iso-grace")
	expectRefused(t, dryRefused)
	expectContains(t, dryRefused.stderr, "would refuse this request (409 gateway_not_wakeable): gateway is preparing to sleep")

	applyRefused := fleetWith(t, fixture, runOptions{refuseApplyWith: http.StatusConflict, errorCode: "busy", errorMessage: "1 active terminal session"}, "gateway", "sleep", "iso-grace", "--apply")
	if applyRefused.exit == 0 {
		t.Fatalf("expected sleep conflict failure:\n%s", applyRefused.stdout)
	}
	expectContains(t, applyRefused.stderr, "409 busy): 1 active terminal session")
}

func TestGatewayReadsGoFleetControllerDetailsNamespaceAndSudo(t *testing.T) {
	goSummary := func(id string, summary map[string]any) {
		summary["sizing"] = map[string]any{"tier": "medium"}
		if id == "iso-grace" {
			delete(summary, "namespace")
			summary["kubernetes"] = map[string]any{"namespace": "octogee-summary-ns", "status": "ready"}
		}
	}
	goDetails := func(id string, details map[string]any) {
		if id != "iso-grace" {
			return
		}
		// Match fleet-controller/go/internal/adminapi/routes_gateways.go:
		// mountedUsers uses slug without username (with a UID unrelated to slug),
		// and control nests FleetRegistryRecord under runtime without sizingTier.
		details["mountedUsers"] = []map[string]any{
			{"uid": "uid-1042", "slug": "grace", "gatewayId": "iso-grace"},
		}
		control := details["control"].(map[string]any)
		delete(control, "sizingTier")
		delete(control, "namespace")
		vm := control["vm"]
		delete(control, "vm")
		control["runtime"] = map[string]any{
			"gatewayId":  "iso-grace",
			"runtime":    "gce-vm",
			"kubernetes": map[string]any{"namespace": "octogee-runtime-ns", "status": "ready"},
			"vm":         vm,
		}
		control["builderAccess"] = map[string]any{
			"controlUiEnabled":      true,
			"allowPasswordlessSudo": true,
		}
	}

	listed := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: goDetails}, "gateway", "ls")
	expectRead(t, listed)
	expectContains(t, lineWith(t, listed.stdout, "iso-grace"), "suspended(idle)")

	inspected := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: goDetails}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspected)
	if fields := strings.Fields(lineWith(t, inspected.stdout, "namespace")); len(fields) != 2 || fields[1] != "octogee-runtime-ns" {
		t.Fatalf("expected runtime namespace precedence octogee-runtime-ns, got %v\n%s", fields, inspected.stdout)
	}
	if fields := strings.Fields(lineWith(t, inspected.stdout, "sizing")); len(fields) != 2 || fields[1] != "medium" {
		t.Fatalf("expected summary sizing fallback medium, got %v\n%s", fields, inspected.stdout)
	}
	sudoField := func(stdout string) string {
		line := strings.TrimSpace(lineWith(t, stdout, "passwordless sudo"))
		return strings.TrimSpace(strings.TrimPrefix(line, "passwordless sudo"))
	}

	expectContains(t, lineWith(t, inspected.stdout, "vm  "), "suspended(idle)")
	if got := sudoField(inspected.stdout); got != "builder enabled" {
		t.Fatalf("expected builder-only sudo field %q, got %q\n%s", "builder enabled", got, inspected.stdout)
	}
	if fields := strings.Fields(lineWith(t, inspected.stdout, "uid-1042")); len(fields) < 2 || fields[0] != "grace" {
		t.Fatalf("expected mounted user first column grace for uid-1042, got %v\n%s", fields, inspected.stdout)
	}

	// Summary-only namespace fallback when details omit control.namespace and control.runtime.kubernetes.
	summaryOnlyNamespace := func(id string, details map[string]any) {
		goDetails(id, details)
		if id == "iso-grace" {
			runtimeMap := details["control"].(map[string]any)["runtime"].(map[string]any)
			delete(runtimeMap, "kubernetes")
		}
	}
	inspectedSummaryNS := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: summaryOnlyNamespace}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspectedSummaryNS)
	if fields := strings.Fields(lineWith(t, inspectedSummaryNS.stdout, "namespace")); len(fields) != 2 || fields[1] != "octogee-summary-ns" {
		t.Fatalf("expected summary namespace fallback octogee-summary-ns, got %v\n%s", fields, inspectedSummaryNS.stdout)
	}

	// When allowPasswordlessSudo is explicitly false on userAccess alone, inspect reports the user scope explicitly.
	disabledSudo := func(id string, details map[string]any) {
		goDetails(id, details)
		if id == "iso-grace" {
			delete(details["control"].(map[string]any), "builderAccess")
			details["control"].(map[string]any)["userAccess"] = map[string]any{"allowPasswordlessSudo": false}
		}
	}
	inspectedDisabled := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: disabledSudo}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspectedDisabled)
	if got := sudoField(inspectedDisabled.stdout); got != "user disabled" {
		t.Fatalf("expected user-only sudo field %q, got %q\n%s", "user disabled", got, inspectedDisabled.stdout)
	}

	// When both builderAccess and userAccess carry allowPasswordlessSudo, inspect displays both scopes.
	mixedBuilderOffUserOn := func(id string, details map[string]any) {
		goDetails(id, details)
		if id == "iso-grace" {
			control := details["control"].(map[string]any)
			control["builderAccess"] = map[string]any{"allowPasswordlessSudo": false}
			control["userAccess"] = map[string]any{"allowPasswordlessSudo": true}
		}
	}
	inspectedBuilderOffUserOn := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: mixedBuilderOffUserOn}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspectedBuilderOffUserOn)
	if got := sudoField(inspectedBuilderOffUserOn.stdout); got != "builder disabled, user enabled" {
		t.Fatalf("expected mixed sudo field %q, got %q", "builder disabled, user enabled", got)
	}

	mixedBuilderOnUserOff := func(id string, details map[string]any) {
		goDetails(id, details)
		if id == "iso-grace" {
			control := details["control"].(map[string]any)
			control["builderAccess"] = map[string]any{"allowPasswordlessSudo": true}
			control["userAccess"] = map[string]any{"allowPasswordlessSudo": false}
		}
	}
	inspectedBuilderOnUserOff := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: mixedBuilderOnUserOff}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspectedBuilderOnUserOff)
	if got := sudoField(inspectedBuilderOnUserOff.stdout); got != "builder enabled, user disabled" {
		t.Fatalf("expected mixed sudo field %q, got %q", "builder enabled, user disabled", got)
	}

	// A conflicting top-level or summary gateway flag never hides scoped permissions.
	conflictingTopLevel := func(id string, details map[string]any) {
		goDetails(id, details)
		if id == "iso-grace" {
			control := details["control"].(map[string]any)
			control["allowPasswordlessSudo"] = false
			control["builderAccess"] = map[string]any{"allowPasswordlessSudo": true}
			control["userAccess"] = map[string]any{"allowPasswordlessSudo": false}
		}
	}
	inspectedConflictingTopLevel := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: conflictingTopLevel}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspectedConflictingTopLevel)
	if got := sudoField(inspectedConflictingTopLevel.stdout); got != "builder enabled, user disabled, gateway disabled" {
		t.Fatalf("expected conflicting top-level sudo field %q, got %q", "builder enabled, user disabled, gateway disabled", got)
	}

	allThreeEnabled := func(id string, details map[string]any) {
		goDetails(id, details)
		if id == "iso-grace" {
			control := details["control"].(map[string]any)
			control["allowPasswordlessSudo"] = true
			control["builderAccess"] = map[string]any{"allowPasswordlessSudo": true}
			control["userAccess"] = map[string]any{"allowPasswordlessSudo": true}
		}
	}
	inspectedAllThreeEnabled := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: allThreeEnabled}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspectedAllThreeEnabled)
	if got := sudoField(inspectedAllThreeEnabled.stdout); got != "builder enabled, user enabled, gateway enabled" {
		t.Fatalf("expected all-three-enabled sudo field %q, got %q", "builder enabled, user enabled, gateway enabled", got)
	}

	summaryFalseSudo := func(id string, summary map[string]any) {
		goSummary(id, summary)
		if id == "iso-grace" {
			summary["allowPasswordlessSudo"] = false
		}
	}
	noControlSudo := func(id string, details map[string]any) {
		goDetails(id, details)
		if id == "iso-grace" {
			delete(details["control"].(map[string]any), "builderAccess")
		}
	}
	inspectedSummaryFalse := fleetWith(t, fixture, runOptions{alterSummary: summaryFalseSudo, alterDetails: noControlSudo}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspectedSummaryFalse)
	if got := sudoField(inspectedSummaryFalse.stdout); got != "disabled" {
		t.Fatalf("expected summary-only sudo field %q, got %q", "disabled", got)
	}

	// Non-boolean allowPasswordlessSudo on summary decodes leniently without blocking directory reads or mutations.
	oddSudoSummary := func(id string, summary map[string]any) {
		goSummary(id, summary)
		summary["allowPasswordlessSudo"] = "unexpected-value"
	}
	listedOddSudo := fleetWith(t, fixture, runOptions{alterSummary: oddSudoSummary, alterDetails: noControlSudo}, "gateway", "ls")
	expectRead(t, listedOddSudo)
	sleepMutationWithOddSudo := fleetWith(t, fixture, runOptions{alterSummary: oddSudoSummary, alterDetails: noControlSudo}, "gateway", "sleep", "iso-grace", "--apply")
	if sleepMutationWithOddSudo.exit != 0 {
		t.Fatalf("expected sleep mutation to succeed despite odd allowPasswordlessSudo:\nstdout:\n%s\nstderr:\n%s", sleepMutationWithOddSudo.stdout, sleepMutationWithOddSudo.stderr)
	}
	inspectedOddSudo := fleetWith(t, fixture, runOptions{alterSummary: oddSudoSummary, alterDetails: noControlSudo}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspectedOddSudo)
	expectContains(t, lineWith(t, inspectedOddSudo.stdout, "passwordless sudo"), `"unexpected-value"`)

	// Valid runtime.vm beside an odd runtime.kubernetes value preserves the VM state.
	oddRuntimeKube := func(id string, details map[string]any) {
		goDetails(id, details)
		if id == "iso-grace" {
			details["control"].(map[string]any)["runtime"].(map[string]any)["kubernetes"] = "odd-kube-string"
		}
	}
	listedOddKube := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: oddRuntimeKube}, "gateway", "ls")
	expectRead(t, listedOddKube)
	expectContains(t, lineWith(t, listedOddKube.stdout, "iso-grace"), "suspended(idle)")
	inspectedOddKube := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: oddRuntimeKube}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspectedOddKube)
	expectContains(t, lineWith(t, inspectedOddKube.stdout, "vm  "), "suspended(idle)")

	// Non-null undecodable runtime.vm returns a read decode error instead of silently reporting no VM.
	undecodableRuntimeVM := func(id string, details map[string]any) {
		goDetails(id, details)
		if id == "iso-grace" {
			details["control"].(map[string]any)["runtime"].(map[string]any)["vm"] = map[string]any{"status": 123}
		}
	}
	failedInspectVM := fleetWith(t, fixture, runOptions{alterSummary: goSummary, alterDetails: undecodableRuntimeVM}, "gateway", "inspect", "iso-grace")
	if failedInspectVM.exit == 0 {
		t.Fatalf("expected undecodable runtime.vm to fail inspect, got:\n%s", failedInspectVM.stdout)
	}
	expectContains(t, failedInspectVM.stderr, "decode the details of iso-grace")

	// Legacy string control.runtime alongside top-level control.vm decodes cleanly.
	stringRuntime := func(id string, details map[string]any) {
		if id == "iso-grace" {
			details["control"].(map[string]any)["runtime"] = "gce-vm"
			details["control"].(map[string]any)["sizingTier"] = "large"
		}
	}
	inspectedStringRuntime := fleetWith(t, fixture, runOptions{alterDetails: stringRuntime}, "gateway", "inspect", "iso-grace")
	expectRead(t, inspectedStringRuntime)
	expectContains(t, lineWith(t, inspectedStringRuntime.stdout, "vm  "), "suspended(idle)")
	if fields := strings.Fields(lineWith(t, inspectedStringRuntime.stdout, "sizing")); len(fields) != 2 || fields[1] != "large" {
		t.Fatalf("expected control sizingTier large, got %v\n%s", fields, inspectedStringRuntime.stdout)
	}
}
