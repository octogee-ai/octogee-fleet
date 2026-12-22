package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestOpsListFiltersByStatusAndLimit(t *testing.T) {
	run := fleet(t, "ops", "ls", "--status=running", "--limit=20")
	expectRead(t, run)
	if !run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/operations", Query: map[string]string{"status": "running", "limit": "20"}}) {
		t.Fatalf("requests %+v", run.requests)
	}
	expectContains(t, run.stdout, "op-1")
}

func TestOpsInspectShowsStepsAndFailureReason(t *testing.T) {
	run := fleet(t, "ops", "inspect", "op-1")
	expectRead(t, run)
	if !run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/operations/op-1"}) {
		t.Fatalf("requests %+v", run.requests)
	}
	expectContains(t, run.stdout, "quiesce-source")
	expectContains(t, run.stdout, "source drain timed out")
}

func lineWith(t *testing.T, text, want string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, want) {
			return line
		}
	}
	t.Fatalf("no line contains %q:\n%s", want, text)
	return ""
}

func TestOpsListNamesAnAuditWithoutAKindByWhatItDid(t *testing.T) {
	run := fleetWith(t, fixture, forcedColor, "ops", "ls")
	expectContains(t, lineWith(t, run.stdout, "audit-1"), "update gateway desired configuration")
}

func TestOpsListSaysHowLongAgoEachOperationStarted(t *testing.T) {
	run := fleet(t, "ops", "ls")
	expectContains(t, lineWith(t, fleetWith(t, fixture, forcedColor, "ops", "ls").stdout, "op-1"), "3m ago")
	expectContains(t, lineWith(t, run.stdout, "op-1"), "2026-11-10T00:02:00Z")
}

func TestOpsInspectShowsTheOperationAsFields(t *testing.T) {
	run := fleet(t, "ops", "inspect", "op-1")
	if strings.HasPrefix(strings.TrimSpace(run.stdout), "{") {
		t.Fatalf("expected fields, not JSON:\n%s", run.stdout)
	}
	expectContains(t, lineWith(t, run.stdout, "error"), "migration failed at quiesce-source")
	expectContains(t, lineWith(t, run.stdout, "created"), "2026-11-10T00:02:00Z")
	terminal := fleetWith(t, fixture, forcedColor, "ops", "inspect", "op-1")
	expectContains(t, ansiPattern.ReplaceAllString(lineWith(t, terminal.stdout, "created"), ""), "2026-11-10 00:02:00 UTC (3m ago)")
	expectContains(t, lineWith(t, run.stdout, "reserve-target"), "completed")
}

func TestOpsInspectReportsAnUnknownOperation(t *testing.T) {
	run := fleet(t, "ops", "inspect", "op-missing")
	if run.exit == 0 {
		t.Fatalf("expected a failure, got: %s", run.stdout)
	}
	expectContains(t, run.stderr, "404")
}

func TestBuildsListFiltersByServiceAndLimit(t *testing.T) {
	run := fleet(t, "builds", "ls", "--service=gateway", "--limit=5")
	expectRead(t, run)
	if !run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/builds", Query: map[string]string{"service": "gateway", "limit": "5"}}) {
		t.Fatalf("requests %+v", run.requests)
	}
}

func TestBuildsListIsATable(t *testing.T) {
	run := fleet(t, "builds", "ls")
	expectContains(t, run.stdout, "TAG")
	row := lineWith(t, run.stdout, "v42")
	expectContains(t, row, "2026-11-09T22:05:00Z")
	expectContains(t, row, "sha256:0123456789ab")
	if strings.Contains(row, "0123456789abcdef0123") {
		t.Fatalf("expected a short digest:\n%s", row)
	}
}

func TestReleaseStatusIsReadOnly(t *testing.T) {
	run := fleet(t, "release", "status")
	expectRead(t, run)
	expectContains(t, run.stdout, "1 of 1 serving gateways converged")
}

func TestLimitMustBeAPositiveInteger(t *testing.T) {
	expectNothingSent(t, fleet(t, "ops", "ls", "--limit=all"))
}

func TestLogsStreamsTheFilteredLines(t *testing.T) {
	run := fleet(t, "logs", "--level=warn", "--service=api", "--user=ada", "--migration=m-1", "--no-follow")
	expectRead(t, run)
	if !run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/logs", Query: map[string]string{"level": "warn", "service": "api", "user": "ada", "migration": "m-1", "follow": "false"}}) {
		t.Fatalf("requests %+v", run.requests)
	}
	expectContains(t, run.stdout, "WARNING api a line from the log stream")
}

func TestLogsPassesJSONThroughUnchanged(t *testing.T) {
	run := fleet(t, "logs", "--no-follow", "--format=json")
	expectContains(t, run.stdout, `"severity":"WARNING"`)
}

func TestLogsWithoutFollowStopsWhenTheAdminAPIDoesNotFinish(t *testing.T) {
	run := fleetWith(t, fixture, runOptions{logsHang: true, historyLimit: 50 * time.Millisecond}, "logs", "--no-follow", "--since=2h")
	if run.exit == 0 {
		t.Fatalf("expected a failure, got: %s", run.stdout)
	}
	expectContains(t, run.stderr, "older entries may not have been read")
	expectContains(t, run.stderr, "shorten --since")
}

func TestLogsSaysWhenOlderEntriesWereNotRead(t *testing.T) {
	run := fleetWith(t, fixture, runOptions{logsTruncated: true}, "logs", "--no-follow", "--since=2h")
	if run.exit != 0 {
		t.Fatalf("exit %d: %s", run.exit, run.stderr)
	}
	expectContains(t, run.stderr, "older entries in this window were not read; shorten --since or add a filter")
	if strings.Contains(run.stdout, "Older entries") {
		t.Fatalf("the truncation marker is not a log line:\n%s", run.stdout)
	}
}

func TestLogsInJSONKeepTheTruncationMarker(t *testing.T) {
	run := fleetWith(t, fixture, runOptions{logsTruncated: true}, "logs", "--no-follow", "--format=json")
	expectContains(t, run.stdout, `"truncated":true`)
	expectContains(t, run.stderr, "older entries in this window were not read")
}

func TestLogsColourTheSeverityOnATerminal(t *testing.T) {
	run := fleetWith(t, fixture, forcedColor, "logs", "--no-follow")
	expectContains(t, run.stdout, ansiYellow+"WARNING")
}

func TestLogsRefusesAnUnknownFormat(t *testing.T) {
	expectNothingSent(t, fleet(t, "logs", "--format=xml"))
}

func TestReleaseStatusUsesPlatformAssessment(t *testing.T) {
	run := fleet(t, "release", "status", "--sha="+sha)
	expectRead(t, run)
	if !run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/release-status", Query: map[string]string{"targetSourceSha": sha}}) {
		t.Fatalf("requests %+v", run.requests)
	}
	expectContains(t, lineWith(t, run.stdout, "guest-a"), "home under recovery")
	expectContains(t, fleet(t, "release", "status", "--sha="+sha, "--format=json").stdout, "gatewayReleaseAssessment")
	expectNothingSent(t, fleet(t, "release", "status", "--sha=short"))
	stale := fleet(t, "release", "status", "--sha="+strings.Repeat("b", 40))
	if stale.exit == 0 {
		t.Fatal("accepted an untargeted serving report")
	}
}

func TestResumeParkedOperation(t *testing.T) {
	run := fleet(t, "ops", "resume", "op-1", "--reason=controller updated", "--apply")
	if run.exit == 0 || len(run.mutations()) != 0 {
		t.Fatal("must refuse an operation that is not parked")
	}
	for _, args := range [][]string{nil, {"--reason=  "}} {
		run := fleet(t, append([]string{"ops", "resume", "op-parked", "--apply"}, args...)...)
		if run.exit == 0 || len(run.requests) != 0 {
			t.Fatalf("invalid reason must not send a request: %+v", run.requests)
		}
	}
	req := fleet(t, "ops", "resume", "op-parked", "--reason= controller updated ").onlyDryRun(t)
	if req.Method != http.MethodPost || req.Path != "/api/admin/operations/op-parked/resume-parked" || req.Body["reason"] != "controller updated" {
		t.Fatalf("unexpected resume request: %+v", req)
	}

	offline := fleet(t, "ops", "resume", "op-parked", "--reason=controller updated", "--offline")
	expectRead(t, offline)
	if len(offline.requests) != 0 {
		t.Fatalf("--offline sent requests: %+v", offline.requests)
	}
	expectContains(t, offline.stdout, "POST /api/admin/operations/op-parked/resume-parked")
	expectContains(t, offline.stdout, `"reason": "controller updated"`)
	expectContains(t, offline.stdout, "dry run, nothing sent")

	badOffline := fleet(t, "ops", "resume", "op-parked", "--reason=   ", "--offline")
	expectNothingSent(t, badOffline)
}

func TestOpsParked(t *testing.T) {
	run := fleet(t, "ops", "parked")
	expectRead(t, run)
	if !run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/operations/parked"}) {
		t.Fatalf("requests %+v", run.requests)
	}
	row := lineWith(t, run.stdout, "op-parked")
	expectContains(t, row, "migrate-user")
	expectContains(t, row, "u-ada")
	expectContains(t, row, "shared-a->shared-b")
	expectContains(t, row, "5m")
	expectContains(t, row, "1")
	expectContains(t, row, "no-progress")

	empty := fleetWith(t, fixture, runOptions{emptyParked: true}, "ops", "parked")
	expectRead(t, empty)
	expectContains(t, empty.stdout, "no parked operations")

	asJSON := fleet(t, "op", "parked", "--format=json")
	expectRead(t, asJSON)
	var doc struct {
		Operations []struct {
			OperationID   string `json:"operationId"`
			Kind          string `json:"kind"`
			UID           string `json:"uid"`
			FromGatewayID string `json:"fromGatewayId"`
			ToGatewayID   string `json:"toGatewayId"`
			ParkedForMs   int64  `json:"parkedForMs"`
			QueuedBehind  []struct {
				ID        string `json:"id"`
				Kind      string `json:"kind"`
				WaitingOn string `json:"waitingOn"`
			} `json:"queuedBehind"`
		} `json:"operations"`
		GeneratedAt string `json:"generatedAt"`
	}
	if err := json.Unmarshal([]byte(asJSON.stdout), &doc); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, asJSON.stdout)
	}
	if len(doc.Operations) != 1 || doc.Operations[0].OperationID != "op-parked" || doc.Operations[0].ParkedForMs != 300000 || len(doc.Operations[0].QueuedBehind) != 1 || doc.GeneratedAt == "" {
		t.Fatalf("unexpected parked json: %+v", doc)
	}
}

func TestOpsCancel(t *testing.T) {
	for _, args := range [][]string{
		{"ops", "cancel", "op-1"},
		{"ops", "cancel", "op-1", "--reason=   "},
		{"ops", "cancel", "op-1/extra", "--reason=abort"},
		{"ops", "cancel", "bad id", "--reason=abort"},
	} {
		expectNothingSent(t, fleet(t, args...))
	}

	missing := fleet(t, "ops", "cancel", "op-missing", "--reason=abort", "--apply")
	if missing.exit == 0 || len(missing.mutations()) != 0 {
		t.Fatalf("expected 404 before mutation, got exit=%d mutations=%d stderr=%s", missing.exit, len(missing.mutations()), missing.stderr)
	}
	expectContains(t, missing.stderr, "404")

	already := fleet(t, "ops", "cancel", "op-cancelled", "--reason=abort")
	expectRead(t, already)
	if len(already.dryRuns()) != 0 {
		t.Fatalf("sent dry run for already-cancelled operation: %+v", already.dryRuns())
	}
	expectContains(t, already.stdout, "already cancelled")

	offline := fleet(t, "ops", "cancel", "op-1", "--reason=abort", "--offline")
	expectRead(t, offline)
	if len(offline.requests) != 0 {
		t.Fatalf("--offline sent requests: %+v", offline.requests)
	}
	expectContains(t, offline.stdout, "POST /api/admin/operations/op-1/cancel")
	expectContains(t, offline.stdout, "dry run, nothing sent")

	dryRun := fleet(t, "ops", "cancel", "op-1", "--reason= operator abort ")
	expectRead(t, dryRun)
	req := dryRun.onlyDryRun(t)
	if req.Method != http.MethodPost || req.Path != "/api/admin/operations/op-1/cancel" || req.Body["reason"] != "operator abort" {
		t.Fatalf("unexpected cancel dry-run request: %+v", req)
	}
	expectContains(t, dryRun.stdout, "dry run, nothing changed")

	applied := fleet(t, "ops", "cancel", "op-1", "--reason= operator abort ", "--idempotency-key=cancel-1", "--apply")
	if applied.exit != 0 {
		t.Fatalf("exit %d: %s", applied.exit, applied.stderr)
	}
	mut := applied.mutations()[0]
	if len(applied.mutations()) != 1 || mut.Method != http.MethodPost || mut.Path != "/api/admin/operations/op-1/cancel" || mut.Body["reason"] != "operator abort" || mut.idempotencyKey != "cancel-1" {
		t.Fatalf("unexpected cancel mutation: %+v", mut)
	}
	expectContains(t, applied.stdout, "cancelled=true")
	expectContains(t, applied.stdout, "op-1")
	expectContains(t, applied.stdout, "ops inspect op-1")

	asJSON := fleet(t, "ops", "cancel", "op-1", "--reason=operator abort", "--format=json", "--apply")
	if asJSON.exit != 0 {
		t.Fatalf("json exit %d: %s", asJSON.exit, asJSON.stderr)
	}
	var doc struct {
		DryRun   bool `json:"dryRun"`
		Response struct {
			OperationID string `json:"operationId"`
			Cancelled   bool   `json:"cancelled"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(asJSON.stdout), &doc); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, asJSON.stdout)
	}
	if doc.DryRun || doc.Response.OperationID != "op-1" || !doc.Response.Cancelled {
		t.Fatalf("unexpected json doc: %+v", doc)
	}

	refused := fleetWith(t, fixture, runOptions{refuseApplyWith: http.StatusConflict, errorCode: "precondition-failed"}, "ops", "cancel", "op-1", "--reason=abort", "--apply")
	if refused.exit == 0 {
		t.Fatalf("expected conflict error, got stdout=%s", refused.stdout)
	}
	expectContains(t, refused.stderr, "409 precondition-failed")

	expectNothingSent(t, fleet(t, "ops", "cancel", "op-1", "--reason=abort", "--allow-uncommitted-final=true"))

	forcedOffline := fleet(t, "ops", "cancel", "op-1", "--reason=final sync stalled", "--allow-uncommitted-final", "--offline")
	expectRead(t, forcedOffline)
	if len(forcedOffline.requests) != 0 {
		t.Fatalf("--offline sent requests: %+v", forcedOffline.requests)
	}
	expectContains(t, forcedOffline.stdout, `"allowUncommittedFinal": true`)

	forcedDryRun := fleet(t, "ops", "cancel", "op-1", "--reason=final sync stalled", "--allow-uncommitted-final")
	expectRead(t, forcedDryRun)
	forcedReq := forcedDryRun.onlyDryRun(t)
	if forcedReq.Method != http.MethodPost || forcedReq.Path != "/api/admin/operations/op-1/cancel" || forcedReq.Body["reason"] != "final sync stalled" || forcedReq.Body["allowUncommittedFinal"] != true {
		t.Fatalf("unexpected forced cancel dry-run request: %+v", forcedReq)
	}
	expectContains(t, forcedDryRun.stdout, "forced: yes")

	forcedApplied := fleet(t, "ops", "cancel", "op-1", "--reason=final sync stalled", "--allow-uncommitted-final", "--apply")
	if forcedApplied.exit != 0 {
		t.Fatalf("forced apply exit %d: %s", forcedApplied.exit, forcedApplied.stderr)
	}
	forcedMut := forcedApplied.mutations()[0]
	if len(forcedApplied.mutations()) != 1 || forcedMut.Body["reason"] != "final sync stalled" || forcedMut.Body["allowUncommittedFinal"] != true {
		t.Fatalf("unexpected forced cancel mutation: %+v", forcedMut)
	}
}

func TestOpsRecoverMissingSchedules(t *testing.T) {
	for _, args := range [][]string{
		{"ops", "recover-missing-schedules", "op-1", "--confirm-empty-schedules"},
		{"ops", "recover-missing-schedules", "op-1", "--reason=   ", "--confirm-empty-schedules"},
		{"ops", "recover-missing-schedules", "op-1", "--reason=schedules missing", "--confirm-empty-schedules=true"},
		{"ops", "recover-missing-schedules", "op-1/extra", "--reason=schedules missing", "--confirm-empty-schedules"},
		{"ops", "recover-missing-schedules", "bad id", "--reason=schedules missing", "--confirm-empty-schedules"},
	} {
		expectNothingSent(t, fleet(t, args...))
	}

	unconfirmed := fleet(t, "ops", "recover-missing-schedules", "op-1", "--reason=schedules missing", "--apply")
	expectNothingSent(t, unconfirmed)
	expectContains(t, unconfirmed.stderr, "--confirm-empty-schedules")

	missing := fleet(t, "ops", "recover-missing-schedules", "op-missing", "--reason=schedules missing", "--confirm-empty-schedules", "--apply")
	if missing.exit == 0 || len(missing.mutations()) != 0 {
		t.Fatalf("expected 404 before mutation, got exit=%d mutations=%d stderr=%s", missing.exit, len(missing.mutations()), missing.stderr)
	}
	expectContains(t, missing.stderr, "404")

	offline := fleet(t, "ops", "recover-missing-schedules", "op-1", "--reason=schedules missing", "--confirm-empty-schedules", "--offline")
	expectRead(t, offline)
	if len(offline.requests) != 0 {
		t.Fatalf("--offline sent requests: %+v", offline.requests)
	}
	expectContains(t, offline.stdout, "POST /api/admin/operations/op-1/recover-missing-schedules")
	expectContains(t, offline.stdout, "dry run, nothing sent")

	dryRun := fleet(t, "op", "recover-missing-schedules", "op-1", "--reason= schedules missing ", "--confirm-empty-schedules")
	expectRead(t, dryRun)
	req := dryRun.onlyDryRun(t)
	if req.Method != http.MethodPost || req.Path != "/api/admin/operations/op-1/recover-missing-schedules" || req.Body["reason"] != "schedules missing" || req.Body["confirmEmptySchedules"] != true {
		t.Fatalf("unexpected recover-missing-schedules dry-run request: %+v", req)
	}
	expectContains(t, dryRun.stdout, "dry run, nothing changed")

	applied := fleet(t, "ops", "recover-missing-schedules", "op-1", "--reason= schedules missing ", "--confirm-empty-schedules", "--idempotency-key=recover-1", "--apply")
	if applied.exit != 0 {
		t.Fatalf("exit %d: %s", applied.exit, applied.stderr)
	}
	mut := applied.mutations()[0]
	if len(applied.mutations()) != 1 || mut.Method != http.MethodPost || mut.Path != "/api/admin/operations/op-1/recover-missing-schedules" || mut.Body["reason"] != "schedules missing" || mut.Body["confirmEmptySchedules"] != true || mut.idempotencyKey != "recover-1" {
		t.Fatalf("unexpected recover-missing-schedules mutation: %+v", mut)
	}
	expectContains(t, applied.stdout, "recovered=true")
	expectContains(t, applied.stdout, "op-1")
	expectContains(t, applied.stdout, "ops inspect op-1")

	alreadyPresent := fleetWith(t, fixture, runOptions{alterApplied: func(answer map[string]any) {
		delete(answer, "recovered")
		answer["alreadyPresent"] = true
	}}, "ops", "recover-missing-schedules", "op-1", "--reason=schedules missing", "--confirm-empty-schedules", "--apply")
	if alreadyPresent.exit != 0 {
		t.Fatalf("alreadyPresent exit %d: %s", alreadyPresent.exit, alreadyPresent.stderr)
	}
	expectContains(t, alreadyPresent.stdout, "alreadyPresent=true")
	expectContains(t, alreadyPresent.stdout, "op-1")

	asJSON := fleet(t, "ops", "recover-missing-schedules", "op-1", "--reason=schedules missing", "--confirm-empty-schedules", "--format=json", "--apply")
	if asJSON.exit != 0 {
		t.Fatalf("json exit %d: %s", asJSON.exit, asJSON.stderr)
	}
	var doc struct {
		DryRun   bool `json:"dryRun"`
		Response struct {
			OperationID string `json:"operationId"`
			Recovered   bool   `json:"recovered"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(asJSON.stdout), &doc); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, asJSON.stdout)
	}
	if doc.DryRun || doc.Response.OperationID != "op-1" || !doc.Response.Recovered {
		t.Fatalf("unexpected json doc: %+v", doc)
	}

	refused := fleetWith(t, fixture, runOptions{refuseApplyWith: http.StatusConflict, errorCode: "precondition-failed"}, "ops", "recover-missing-schedules", "op-1", "--reason=schedules missing", "--confirm-empty-schedules", "--apply")
	if refused.exit == 0 {
		t.Fatalf("expected conflict error, got stdout=%s", refused.stdout)
	}
	expectContains(t, refused.stderr, "409 precondition-failed")
}

func TestConfigShow(t *testing.T) {
	for _, verb := range []string{"show", "inspect"} {
		t.Run(verb, func(t *testing.T) {
			run := fleet(t, "config", verb)
			expectRead(t, run)
			if !run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/fleet/state", Query: map[string]string{"sections": "config"}}) {
				t.Fatalf("requests %+v", run.requests)
			}
			expectContains(t, run.stdout, "sharedGatewayAutoscaling")
			expectContains(t, run.stdout, "enabled")
			expectContains(t, run.stdout, "4")
			expectContains(t, run.stdout, "600000ms")
			expectContains(t, run.stdout, "default")
			expectContains(t, run.stdout, "standard")
			if strings.Contains(run.stdout, "defaultGatewayId") {
				t.Fatalf("unexpected defaultGatewayId when omitted:\n%s", run.stdout)
			}
		})
	}

	asJSON := fleet(t, "config", "show", "--format=json")
	expectRead(t, asJSON)
	var doc struct {
		Sections []string `json:"sections"`
		Config   struct {
			SharedGatewayAutoscaling struct {
				Enabled            bool `json:"enabled"`
				BuildersPerGateway int  `json:"buildersPerGateway"`
			} `json:"sharedGatewayAutoscaling"`
			DisposableGatewayIdleMs int64 `json:"disposableGatewayIdleMs"`
		} `json:"config"`
	}
	if err := json.Unmarshal([]byte(asJSON.stdout), &doc); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, asJSON.stdout)
	}
	if len(doc.Sections) != 1 || doc.Sections[0] != "config" || !doc.Config.SharedGatewayAutoscaling.Enabled || doc.Config.SharedGatewayAutoscaling.BuildersPerGateway != 4 || doc.Config.DisposableGatewayIdleMs != 600000 {
		t.Fatalf("unexpected config json: %+v", doc)
	}

	withDefault := fleetWith(t, fixture, runOptions{alterConfig: func(cfg map[string]any) {
		cfg["defaultGatewayId"] = "shared-a"
	}}, "config", "show")
	expectRead(t, withDefault)
	expectContains(t, withDefault.stdout, "shared-a")

	nullAuto := fleetWith(t, fixture, runOptions{alterConfig: func(cfg map[string]any) {
		cfg["sharedGatewayAutoscaling"] = nil
		cfg["disposableGatewayIdleMs"] = nil
	}}, "config", "show")
	expectRead(t, nullAuto)
	expectContains(t, nullAuto.stdout, "unset")

	malformed := fleetWith(t, fixture, runOptions{alterConfig: func(cfg map[string]any) {
		cfg["sharedGatewayAutoscaling"] = "corrupt"
	}}, "config", "show")
	expectRead(t, malformed)
	expectContains(t, malformed.stdout, "corrupt")
}
