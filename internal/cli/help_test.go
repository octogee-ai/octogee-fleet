package cli

import (
	"net/http"
	"strings"
	"testing"
)

func expectHelp(t *testing.T, run fleetRun) {
	t.Helper()
	if run.exit != 0 {
		t.Fatalf("exit %d: %s", run.exit, run.stderr)
	}
	if len(run.requests) != 0 {
		t.Fatalf("help sent requests: %+v", run.requests)
	}
}

func TestHelpForACommandShowsUsageFlagsAndExamples(t *testing.T) {
	for _, argv := range [][]string{
		{"help", "gateway", "park"},
		{"gateway", "park", "--help"},
		{"gw", "park", "-h"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			run := fleetWithoutEnvironment(t, argv...)
			expectHelp(t, run)
			expectContains(t, run.stdout, "octogee-fleet --env=<name> gateway park <gateway>")
			expectContains(t, run.stdout, "--apply")
			expectContains(t, run.stdout, "Without it, the Admin API only checks the change")
			expectContains(t, run.stdout, "gateway park shared-b --apply")
		})
	}
}

func TestHelpForANounListsOnlyItsCommands(t *testing.T) {
	for _, argv := range [][]string{{"help", "user"}, {"user"}} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			run := fleetWithoutEnvironment(t, argv...)
			expectHelp(t, run)
			expectContains(t, run.stdout, "user migrate")
			expectContains(t, run.stdout, "user assign")
			if strings.Contains(run.stdout, "gateway ls") {
				t.Fatalf("user help lists gateway commands:\n%s", run.stdout)
			}
		})
	}
}

func TestTheCommandListIsGroupedByNoun(t *testing.T) {
	run := fleetWithoutEnvironment(t, "help")
	expectHelp(t, run)
	order := []string{"Gateways", "gateway ls", "Users", "user ls", "Operations", "ops ls", "Builds and releases", "builds ls"}
	last := -1
	for _, text := range order {
		at := strings.Index(run.stdout, text)
		if at <= last {
			t.Fatalf("expected %q after the previous heading or command in:\n%s", text, run.stdout)
		}
		last = at
	}
}

func TestAnUnknownCommandSuggestsTheNearestOne(t *testing.T) {
	cases := map[string][]string{
		"gateway ls":      {"gateways", "ls"},
		"gateway inspect": {"gateway", "inspct", "shared-a"},
		"user migrate":    {"user", "migrat", "ada", "--to=shared-b"},
		"ops ls":          {"opps", "ls"},
	}
	for want, argv := range cases {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			run := fleet(t, argv...)
			expectNothingSent(t, run)
			expectContains(t, run.stderr, "did you mean `octogee-fleet "+want+"`?")
		})
	}
}

func TestAnUnrelatedCommandPointsAtHelp(t *testing.T) {
	run := fleet(t, "launch", "rockets")
	expectNothingSent(t, run)
	expectContains(t, run.stderr, "octogee-fleet help")
	if strings.Contains(run.stderr, "did you mean") {
		t.Fatalf("suggested a command for nonsense:\n%s", run.stderr)
	}
}

func TestAnUnknownFlagSuggestsTheNearestOne(t *testing.T) {
	run := fleet(t, "gateway", "add", "--id=shared-c", "--shaa="+sha)
	expectNothingSent(t, run)
	expectContains(t, run.stderr, "gateway add does not accept --shaa")
	expectContains(t, run.stderr, "did you mean --sha?")
}

func TestShowIsAnAliasForInspect(t *testing.T) {
	run := fleet(t, "ops", "show", "op-1")
	expectRead(t, run)
	if !run.containsRequest(adminRequest{Method: http.MethodGet, Path: "/api/admin/operations/op-1"}) {
		t.Fatalf("requests %+v", run.requests)
	}
	expectContains(t, run.stdout, "quiesce-source")
}

func TestHelpCoversOpsCancelAndConfigShow(t *testing.T) {
	cancelHelp := fleetWithoutEnvironment(t, "help", "ops", "cancel")
	expectHelp(t, cancelHelp)
	expectContains(t, cancelHelp.stdout, "ops cancel <operation> --reason=<why> [--allow-uncommitted-final]")
	expectContains(t, cancelHelp.stdout, "--allow-uncommitted-final")
	expectContains(t, cancelHelp.stdout, "--apply")

	for _, argv := range [][]string{{"help", "config"}, {"help", "config", "show"}, {"help", "config", "inspect"}} {
		run := fleetWithoutEnvironment(t, argv...)
		expectHelp(t, run)
		expectContains(t, run.stdout, "config inspect")
	}
}

func TestHelpCoversOpsRecoverMissingSchedules(t *testing.T) {
	for _, argv := range [][]string{
		{"help", "ops", "recover-missing-schedules"},
		{"help", "op", "recover-missing-schedules"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			run := fleetWithoutEnvironment(t, argv...)
			expectHelp(t, run)
			expectContains(t, run.stdout, "ops recover-missing-schedules <operation> --reason=<why> --confirm-empty-schedules")
			expectContains(t, run.stdout, "--confirm-empty-schedules")
			expectContains(t, run.stdout, "--apply")
			expectContains(t, run.stdout, "op recover-missing-schedules")
		})
	}
}

func TestHelpCoversOperatorConvergenceCommands(t *testing.T) {
	quarantine := fleetWithoutEnvironment(t, "help", "gw", "quarantine-orphaned-agents")
	expectHelp(t, quarantine)
	expectContains(t, quarantine.stdout, "gateway quarantine-orphaned-agents <gateway> [--operation-id=<id>]")
	expectContains(t, quarantine.stdout, "--operation-id=<id>")
	expectContains(t, quarantine.stdout, "--apply")

	retire := fleetWithoutEnvironment(t, "help", "gateway", "retire-owned")
	expectHelp(t, retire)
	expectContains(t, retire.stdout, "gateway retire-owned <gateway> --reason=<why> [--owner=<uid>] [--lease-id=<id>] [--generation=<n>]")
	expectContains(t, retire.stdout, "--lease-id=<id>")
	expectContains(t, retire.stdout, "--generation=<n>")
	expectContains(t, retire.stdout, "--expected-desired-status=running|paused|draining")
	expectContains(t, retire.stdout, "--expected-updated-at=<ms>")
	expectContains(t, retire.stdout, "--authoritative-gateway=<id>")
	expectContains(t, retire.stdout, "--authoritative-lease-status=provisioning|activating|returning")
	expectContains(t, retire.stdout, "--telemetry-fence-op=<id>")
	expectContains(t, retire.stdout, "--telemetry-fence-status=succeeded|terminal-failure")
	expectContains(t, retire.stdout, "--zero-workload-recovery-op=<id>")
	expectContains(t, retire.stdout, "--apply")

	for _, argv := range [][]string{{"help", "ops", "parked"}, {"help", "op", "parked"}} {
		parked := fleetWithoutEnvironment(t, argv...)
		expectHelp(t, parked)
		expectContains(t, parked.stdout, "ops parked")
	}

	release := fleetWithoutEnvironment(t, "help", "user", "release")
	expectHelp(t, release)
	expectContains(t, release.stdout, "user release <user> [--expected-gateway=<gateway>]")
	expectContains(t, release.stdout, "--expected-gateway=<gateway>")
	expectContains(t, release.stdout, "--apply")
}

func TestHelpCoversGatewayWakeAndSleep(t *testing.T) {
	for _, argv := range [][]string{{"help", "gateway", "wake"}, {"help", "gw", "wake"}, {"gateway", "wake", "--help"}} {
		run := fleetWithoutEnvironment(t, argv...)
		expectHelp(t, run)
		expectContains(t, run.stdout, "gateway wake <gateway> [--reason=<why>]")
		expectContains(t, run.stdout, "--reason=<why>")
		expectContains(t, run.stdout, "--apply")
		if strings.Contains(run.stdout, "--force") {
			t.Fatalf("gateway wake help unexpectedly listed --force:\n%s", run.stdout)
		}
	}
	for _, argv := range [][]string{{"help", "gateway", "sleep"}, {"help", "gw", "sleep"}, {"gateway", "sleep", "--help"}} {
		run := fleetWithoutEnvironment(t, argv...)
		expectHelp(t, run)
		expectContains(t, run.stdout, "gateway sleep <gateway> [--reason=<why>] [--force]")
		expectContains(t, run.stdout, "--reason=<why>")
		expectContains(t, run.stdout, "--force")
		expectContains(t, run.stdout, "--apply")
	}
}
