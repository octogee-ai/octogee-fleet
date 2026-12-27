package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/octogee-ai/octogee-fleet/internal/admin"
)

var gatewayCommands = []*command{
	{
		path: words("gateway ls"), usage: "[--all]", summary: "List gateways with their state, build, mounted users and last heartbeat.",
		flags:    []flagSpec{bare("all", "Include retired gateways.")},
		examples: []string{"", "--all"},
		run:      gatewayList,
	},
	{
		path: words("gateway inspect"), usage: "<gateway>", argc: 1, summary: "Show the full diagnostic for one gateway.",
		examples: []string{"shared-a"},
		run:      gatewayInspect,
	},
	{
		path: words("gateway add"), usage: "--id=<id> [--sha=<full-sha>]", summary: "Add a shared gateway on an immutable build, or on the platform's build.",
		flags: []flagSpec{
			valued("id", "<id>", "The new gateway's id: lowercase letters, digits and hyphens."),
			valued("sha", "<full-sha>", "The build to run, as a full commit sha. Omit it for the platform's build."),
		},
		required: []string{"id"}, mutating: true,
		examples: []string{"--id=shared-c --sha=<full-sha>", "--id=shared-c --sha=<full-sha> --apply"},
		run:      gatewayAdd,
	},
	{
		path: words("gateway deploy"), usage: "<gateway> --sha=<full-sha>", argc: 1, summary: "Deploy an existing immutable build to one gateway.",
		flags:    []flagSpec{valued("sha", "<full-sha>", "The build to deploy, as a full commit sha.")},
		required: []string{"sha"}, mutating: true,
		examples: []string{"iso-ada --sha=<full-sha>"},
		run:      gatewayDeploy,
	},
	{
		path: words("gateway recover-source"), usage: "<gateway> --sha=<full-sha> [--paired-source-sha=<full-sha>] [--supersede-recovery=<operation>]", argc: 1,
		summary: "Plan Shared source repair. Applying briefly interrupts every tenant on the source.",
		flags: []flagSpec{
			valued("sha", "<full-sha>", "Immutable build for the source."),
			valued("paired-source-sha", "<full-sha>", "Distinct destination build with the same OpenClaw revision."),
			valued("supersede-recovery", "<operation>", "Failed recovery to supersede after server verification."),
		},
		required: []string{"sha"}, mutating: true,
		examples: []string{"shared-a --sha=<full-sha>"},
		run:      gatewayRecoverSource,
	},
	{
		path: words("gateway restart"), usage: "<gateway>", argc: 1, summary: "Restart a gateway.", mutating: true,
		examples: []string{"shared-a", "shared-a --apply"},
		run:      gatewayRestart,
	},
	{
		path: words("gateway wake"), usage: "<gateway> [--reason=<why>]", argc: 1, summary: "Wake a sleeping gateway.",
		flags: []flagSpec{
			valued("reason", "<why>", "Why the gateway is being woken."),
		},
		mutating: true,
		examples: []string{"iso-ada", `iso-ada --reason="operator investigation" --apply`},
		run:      gatewayWake,
	},
	{
		path: words("gateway sleep"), usage: "<gateway> [--reason=<why>] [--force]", argc: 1, summary: "Put a gateway to sleep.",
		flags: []flagSpec{
			valued("reason", "<why>", "Why the gateway is being put to sleep."),
			bare("force", "Sleep even if the gateway reports active work."),
		},
		mutating: true,
		examples: []string{"iso-ada", `iso-ada --reason="maintenance" --apply`, "iso-ada --force --apply"},
		run:      gatewaySleep,
	},
	{
		path: words("gateway park"), usage: "<gateway>", argc: 1, summary: "Pause a gateway.", mutating: true,
		examples: []string{"shared-b", "shared-b --apply"},
		run:      gatewayDesiredStatus(statusPaused),
	},
	{
		path: words("gateway resume"), usage: "<gateway>", argc: 1, summary: "Resume a parked gateway.", mutating: true,
		examples: []string{"shared-b --apply"},
		run:      gatewayDesiredStatus(statusRunning),
	},
	{
		path: words("gateway retire"), usage: "<gateway> [--retain-data] [--retain-service-account]", argc: 1, summary: "Retire an empty gateway or retry its failed retirement without options.",
		flags: []flagSpec{
			bare("retain-data", "Keep the gateway's data instead of deleting it."),
			bare("retain-service-account", "Keep the gateway's service account."),
		},
		mutating: true,
		examples: []string{"shared-b", "shared-b --retain-data --apply"},
		run:      gatewayRetire,
	},
	{
		path: words("gateway releases"), usage: "<gateway>", argc: 1, summary: "List a gateway's releases.",
		examples: []string{"iso-ada"},
		run:      gatewayReleases,
	},
	{
		path: words("gateway rollback"), usage: "<gateway> --release=<n>", argc: 1, summary: "Roll a gateway back to an earlier release.",
		flags:    []flagSpec{valued("release", "<n>", "The release to return to, from gateway releases.")},
		required: []string{"release"}, mutating: true,
		examples: []string{"iso-ada --release=3"},
		run:      gatewayRollback,
	},
	{
		path: words("gateway replace-vm"), usage: "<gateway> [--force --accept-boot-data-loss]", argc: 1, summary: "Replace an isolated gateway's VM, keeping the verified home disk.",
		flags:    breakGlassFlags,
		mutating: true,
		examples: []string{"iso-ada", "iso-ada --force --accept-boot-data-loss --apply"},
		run:      gatewayReplaceVM,
	},
	{
		path: words("gateway quarantine-orphaned-agents"), usage: "<gateway> [--operation-id=<id>]", argc: 1,
		summary: "Quarantine orphaned prelaunch agent directories on an isolated gateway.",
		flags: []flagSpec{
			valued("operation-id", "<id>", "Operation ID for the quarantine directory and audit record. Generated when omitted."),
		},
		mutating: true,
		examples: []string{"iso-ada", "iso-ada --operation-id=quarantine-1 --apply"},
		run:      gatewayQuarantineOrphanedAgents,
	},
	{
		path: words("gateway retire-owned"), usage: "<gateway> --reason=<why> [--owner=<uid>] [--lease-id=<id>] [--generation=<n>] [--expected-desired-status=running|paused|draining] [--expected-updated-at=<ms>] [--authoritative-gateway=<id>] [--authoritative-lease-status=provisioning|activating|returning] [--telemetry-fence-op=<id>] [--telemetry-fence-status=succeeded|terminal-failure] [--zero-workload-recovery-op=<id>]", argc: 1,
		summary: "Retire an owned isolated gateway through its allocation lifecycle.",
		flags: []flagSpec{
			valued("reason", "<why>", "Placement retirement reason: "+strings.Join(retireOwnedReasons, ", ")+". Required."),
			valued("owner", "<uid>", "Owner UID of the isolated gateway. Auto-detected from gateway metadata when omitted."),
			valued("lease-id", "<id>", "Allocation lease ID. Auto-detected from gateway metadata when omitted."),
			valued("generation", "<n>", "Allocation generation (positive integer). Auto-detected from gateway metadata when omitted."),
			valued("expected-desired-status", "running|paused|draining", "Expected gateway desired status. Required when --reason=owned-gateway-not-kept."),
			valued("expected-updated-at", "<ms>", "Expected gateway updatedAt timestamp (integer >= 0). Required when --reason=owned-gateway-not-kept."),
			valued("authoritative-gateway", "<id>", "Authoritative gateway ID holding the owner assignment."),
			valued("authoritative-lease-status", "provisioning|activating|returning", "Expected activation lease status on --authoritative-gateway."),
			valued("telemetry-fence-op", "<id>", "Return operation ID used to fence gateway telemetry."),
			valued("telemetry-fence-status", "succeeded|terminal-failure", "Expected terminal status of --telemetry-fence-op."),
			valued("zero-workload-recovery-op", "<id>", "Zero-workload recovery operation receipt ID."),
		},
		required: []string{"reason"},
		mutating: true,
		examples: []string{
			"iso-ada --reason=operator-terminated",
			"iso-ada --reason=operator-terminated --apply",
			"iso-ada --reason=owned-gateway-not-kept --expected-desired-status=paused --expected-updated-at=1794268800000",
		},
		run: gatewayRetireOwned,
	},
}

var breakGlassFlags = []flagSpec{
	bare("force", "Replace even if boot-disk data may be lost. Needs --accept-boot-data-loss."),
	bare("accept-boot-data-loss", "Accept that data on the boot disk may be lost. Needs --force."),
}

func gatewayList(i *invocation) error {
	gateways, err := i.gateways(i.has("all"))
	if err != nil {
		return err
	}
	if i.json {
		return i.printJSON(map[string]any{"gateways": recordsOf(gateways, func(g gatewaySummary) json.RawMessage { return g.record })})
	}
	var isolated []gatewaySummary
	for _, gateway := range gateways {
		if gateway.isolated() && gateway.DesiredStatus != statusRetired {
			isolated = append(isolated, gateway)
		}
	}
	reads, err := i.readVMs(isolated)
	if err != nil {
		return err
	}
	vms := map[string]string{}
	for index, gateway := range isolated {
		vms[gateway.GatewayID] = reads.cell(i.style, index)
	}
	rows := make([][]string, 0, len(gateways))
	for _, gateway := range gateways {
		rows = append(rows, []string{
			i.style.bold(gateway.GatewayID), dash(gateway.GatewayClass), i.style.state(gateway.DesiredStatus), i.style.state(gateway.displayStatus()),
			dash(vms[gateway.GatewayID]), dash(string(gateway.ImageTag)), gateway.mounted(), i.ago(gateway.LastHeartbeatAt),
		})
	}
	i.table([]string{"gateway", "class", "desired", "status", "vm", "image", "mounted", "heartbeat"}, rows, "no gateways")
	return reads.failed()
}

func gatewayInspect(i *invocation) error {
	gateways, err := i.gateways(true)
	if err != nil {
		return err
	}
	gateway, err := findGateway(gateways, i.args[0])
	if err != nil {
		return err
	}
	details, err := i.details(gateway.GatewayID)
	if err != nil {
		return err
	}
	if i.json {
		return i.printJSON(map[string]any{"gateway": gateway.record, "details": details.record})
	}
	i.line(i.style.bold(gateway.GatewayID) + "  " + dash(gateway.GatewayClass) + " gateway")
	image := dash(string(gateway.ImageTag))
	if gateway.OpenclawVersion != "" {
		image += " " + i.style.dim("(OpenClaw "+string(gateway.OpenclawVersion)+")")
	}
	vm := ""
	if gateway.isolated() {
		machine := details.vm()
		vm = i.style.toned(machine.tone(), machine.state(!i.style.glyphs))
		if machine != nil {
			vm += " " + i.style.dim(strings.TrimSpace(machine.InstanceName+" "+machine.Zone+" "+strings.ToLower(machine.ProvisioningModel)))
		}
	}
	sizing := details.Control.SizingTier
	if sizing == "" && gateway.Sizing.ok && gateway.Sizing.value != nil {
		sizing = string(gateway.Sizing.value.Tier)
	}
	lastError := i.style.red(gateway.lastError())
	i.fields([]field{
		{"desired", i.style.dot(gateway.DesiredStatus)},
		{"status", i.style.state(gateway.displayStatus())},
		{"namespace", details.namespace(gateway)},
		{"image", image},
		{"release", fmt.Sprintf("desired %s, live %s", release(details.Control.DesiredRelease), release(details.Control.LiveRelease))},
		{"sizing", sizing},
		{"owner", gateway.OwnerID},
		{"vm", vm},
		{"passwordless sudo", details.passwordlessSudo(gateway)},
		{"heartbeat", i.stamp(gateway.LastHeartbeatAt)},
		{"pods", i.pods(gateway)},
		{"last error", lastError},
	})
	i.printSleep(gateway, details)
	i.heading("Mounted users")
	users := make([][]string, 0, len(details.MountedUsers))
	for _, user := range details.MountedUsers {
		users = append(users, []string{i.style.bold(dash(cmp.Or(user.Username, user.Slug))), i.style.dim(user.UID), dash(user.Email), i.ago(user.LastActive)})
	}
	i.table([]string{"user", "id", "email", "active"}, users, "no mounted users")
	i.heading("Recent operations")
	operations := make([][]string, 0, len(details.RecentOperations))
	for _, operation := range details.RecentOperations {
		operations = append(operations, []string{i.style.bold(operation.ID), operation.label(!i.style.glyphs), i.style.state(operation.Status), dash(operation.CreatedBy), i.ago(operation.CreatedAt)})
	}
	i.table([]string{"id", "kind", "status", "by", "created"}, operations, "no recent operations")
	return nil
}

func (i *invocation) printSleep(gateway gatewaySummary, details gatewayDetails) {
	sleep := gateway.Sleep
	if sleep.unreadable() == "" && sleep.value == nil {
		sleep = details.Control.Sleep
	}
	if text := sleep.unreadable(); text != "" {
		i.heading("Sleep")
		i.fields([]field{{"state", text}})
		return
	}
	s := sleep.value
	if s == nil {
		return
	}
	var state string
	if raw := s.state(); raw != "" {
		state = i.style.dot(raw)
	}
	sleepFields := []field{
		{"state", state},
		{"epoch", s.epoch()},
		{"driver", s.driver()},
		{"wake mode", string(s.WakeMode)},
		{"last activity", i.stamp(s.LastActivityAt)},
		{"last state change", i.stamp(s.LastStateChangeAt)},
		{"last woke", i.stamp(s.LastWokeAt)},
		{"next scheduled wake", i.stamp(s.NextScheduledWakeAt)},
		{"last sleep error", i.style.red(string(s.LastSleepError))},
	}
	if slices.ContainsFunc(sleepFields, func(f field) bool { return f.value != "" }) {
		i.heading("Sleep")
		i.fields(sleepFields)
	}
}

// pods is each pod with whether it is ready, its ready containers, and its
// phase when it is not running.
func (i *invocation) pods(gateway gatewaySummary) string {
	if text := gateway.PodDiagnostics.unreadable(); text != "" {
		return text
	}
	pods := make([]string, 0, len(gateway.PodDiagnostics.value.Pods))
	for _, pod := range gateway.PodDiagnostics.value.Pods {
		state := "not ready"
		if pod.ready() {
			state = "ready"
		}
		text := fmt.Sprintf("%s %s %d/%d", pod.Name, i.style.state(state), pod.ReadyContainers, pod.TotalContainers)
		if pod.Phase != "Running" {
			text += " " + i.style.yellow(dash(string(pod.Phase)))
		}
		pods = append(pods, text)
	}
	return strings.Join(pods, ", ")
}

func gatewayAdd(i *invocation) error {
	id := i.value("id")
	if !gatewayIDPattern.MatchString(id) {
		return fmt.Errorf("--id must be a lowercase DNS-safe id of 1 to 32 characters, got %q", id)
	}
	body := map[string]any{"gatewayId": id}
	build := "the platform's build"
	if i.has("sha") {
		sha, err := fullSHA(i.value("sha"))
		if err != nil {
			return err
		}
		body["sourceSha"] = sha
		build = "build " + shortSHA(sha)
	}
	gateways, err := i.gateways(true)
	if err != nil {
		return err
	}
	if _, err := findGateway(gateways, id); err == nil {
		return fmt.Errorf("gateway %q already exists", id)
	}
	return i.apply(change{request: post(admin.Path("gateways"), body), done: fmt.Sprintf("shared gateway %s added on %s", id, build)})
}

func gatewayDeploy(i *invocation) error {
	sha, err := fullSHA(i.value("sha"))
	if err != nil {
		return err
	}
	gateway, err := i.gateway(i.args[0])
	if err != nil {
		return err
	}
	return i.apply(change{
		request: post(admin.Path("gateways", gateway.GatewayID, "deploy"), map[string]any{"sourceSha": sha}),
		done:    fmt.Sprintf("deploy of build %s to %s queued", shortSHA(sha), gateway.GatewayID),
	})
}

func gatewayRestart(i *invocation) error {
	gateway, err := i.gateway(i.args[0])
	if err != nil {
		return err
	}
	return i.apply(change{request: post(admin.Path("gateways", gateway.GatewayID, "restart"), nil), done: "restart of " + gateway.GatewayID + " queued"})
}

func gatewayWake(i *invocation) error {
	body := map[string]any{}
	if i.has("reason") {
		reason := strings.TrimSpace(i.value("reason"))
		if reason == "" {
			return errors.New("--reason must not be empty")
		}
		body["reason"] = reason
	}
	gateway, err := i.gateway(i.args[0])
	if err != nil {
		return err
	}
	return i.apply(change{
		request: post(admin.Path("gateways", gateway.GatewayID, "wake"), body),
		done:    "wake of " + gateway.GatewayID + " queued",
	})
}

func gatewaySleep(i *invocation) error {
	body := map[string]any{}
	if i.has("reason") {
		reason := strings.TrimSpace(i.value("reason"))
		if reason == "" {
			return errors.New("--reason must not be empty")
		}
		body["reason"] = reason
	}
	var notes []string
	if i.has("force") {
		body["force"] = true
		notes = []string{"--force bypasses active-work checks; in-flight sessions on the gateway may be interrupted"}
	}
	gateway, err := i.gateway(i.args[0])
	if err != nil {
		return err
	}
	return i.apply(change{
		request: post(admin.Path("gateways", gateway.GatewayID, "sleep"), body),
		done:    "sleep of " + gateway.GatewayID + " queued",
		notes:   notes,
	})
}

func gatewayDesiredStatus(status string) func(*invocation) error {
	return func(i *invocation) error {
		gateway, err := i.gateway(i.args[0])
		if err != nil {
			return err
		}
		return i.apply(change{
			request: admin.Request{Method: http.MethodPatch, Path: admin.Path("gateways", gateway.GatewayID), Body: map[string]any{"desiredStatus": status}},
			done:    gateway.GatewayID + " set to " + status,
		})
	}
}

func gatewayRetire(i *invocation) error {
	// Fleet marks a gateway retired before its worker has completed cleanup.
	// Only the server can verify and resume a prior failed claim.
	gateways, err := i.gateways(true)
	if err != nil {
		return err
	}
	gateway, err := findGateway(gateways, i.args[0])
	if err != nil {
		return err
	}
	var query url.Values
	if i.has("retain-data") || i.has("retain-service-account") {
		query = url.Values{}
	}
	if i.has("retain-data") {
		query.Set("retainData", "true")
	}
	if i.has("retain-service-account") {
		query.Set("retainServiceAccount", "true")
	}
	return i.apply(change{
		request: admin.Request{Method: http.MethodDelete, Path: admin.Path("gateways", gateway.GatewayID), Query: query},
		done:    "retirement of " + gateway.GatewayID + " queued",
	})
}

func gatewayReleases(i *invocation) error {
	var response struct {
		Releases []struct {
			Release   int     `json:"release"`
			ImageTag  string  `json:"imageTag"`
			CreatedAt instant `json:"createdAt"`
			CreatedBy string  `json:"createdBy"`
			Live      bool    `json:"live"`
			Desired   bool    `json:"desired"`
		} `json:"releases"`
	}
	raw, err := i.read(admin.Path("gateways", i.args[0], "releases"), nil, &response)
	if err != nil {
		return err
	}
	if i.json {
		return i.printJSON(raw)
	}
	rows := make([][]string, 0, len(response.Releases))
	for _, release := range response.Releases {
		rows = append(rows, []string{
			i.style.bold(strconv.Itoa(release.Release)), dash(release.ImageTag), i.ago(release.CreatedAt), dash(release.CreatedBy),
			i.check(release.Live), i.check(release.Desired),
		})
	}
	i.table([]string{"release", "image", "created", "by", "live", "desired"}, rows, "no releases")
	return nil
}

func gatewayRollback(i *invocation) error {
	release, err := positiveInt("release", i.value("release"))
	if err != nil {
		return err
	}
	gateway, err := i.gateway(i.args[0])
	if err != nil {
		return err
	}
	return i.apply(change{
		request: post(admin.Path("gateways", gateway.GatewayID, "releases", strconv.Itoa(release), "rollback"), nil),
		done:    fmt.Sprintf("rollback of %s to release %d queued", gateway.GatewayID, release),
	})
}

func gatewayReplaceVM(i *invocation) error {
	gateway, err := i.gateway(i.args[0])
	if err != nil {
		return err
	}
	return i.replaceVM(admin.Path("gateways", gateway.GatewayID, "vm", "replace"), "VM replacement for "+gateway.GatewayID+" queued")
}

func gatewayQuarantineOrphanedAgents(i *invocation) error {
	id := i.args[0]
	if !isolatedGatewayIDPattern.MatchString(id) {
		return fmt.Errorf("gateway id must be a lowercase DNS-safe id of 1 to 63 characters, got %q", id)
	}
	body := map[string]any{}
	if i.has("operation-id") {
		opID := strings.TrimSpace(i.value("operation-id"))
		if !quarantineOpIDPattern.MatchString(opID) {
			return fmt.Errorf("--operation-id must be 1 to 128 letters, digits, hyphens or underscores, got %q", i.value("operation-id"))
		}
		body["operationId"] = opID
	}
	if !i.has("offline") {
		gateway, err := i.gateway(id)
		if err != nil {
			return err
		}
		if !gateway.isolated() {
			return fmt.Errorf("gateway %q is not an isolated gateway", gateway.GatewayID)
		}
	}
	c := change{
		request: post(admin.Path("isolated-gateways", id, "quarantine-orphaned-agents"), body),
		done:    "orphaned agents quarantined on " + id,
	}
	request, data, applied, err := i.send(c)
	if err != nil || !applied {
		return err
	}
	if i.json {
		return i.printJSON(changeDocument{Request: describeRequest(request), Response: rawJSON(data)})
	}
	var result struct {
		Quarantined   *[]string `json:"quarantined"`
		QuarantineDir string    `json:"quarantineDir"`
	}
	if json.Unmarshal(data, &result) == nil {
		var parts []string
		if result.Quarantined != nil {
			if len(*result.Quarantined) == 0 {
				parts = append(parts, "quarantined=none")
			} else {
				parts = append(parts, "quarantined="+strings.Join(*result.Quarantined, ","))
			}
		}
		if result.QuarantineDir != "" {
			parts = append(parts, "quarantineDir="+result.QuarantineDir)
		}
		if len(parts) > 0 {
			c.done = fmt.Sprintf("orphaned agents quarantined on %s (%s)", id, strings.Join(parts, " "))
		}
	}
	i.printResult(c, data)
	return nil
}

var (
	retireOwnedReasons = []string{
		"provisioning-timeout",
		"provisioning-target-paused",
		"builder-authorization-ended",
		"activation-failed",
		"builder-returned",
		"operator-terminated",
		"parked-computer-replaced",
		"owned-gateway-not-kept",
	}
	retireOwnedDesiredStatuses   = []string{"running", "paused", "draining"}
	retireOwnedAuthorityStatuses = []string{"provisioning", "activating", "returning"}
	retireOwnedTelemetryStatuses = []string{"succeeded", "terminal-failure"}
)

func gatewayRetireOwned(i *invocation) error {
	id := i.args[0]
	if !isolatedGatewayIDPattern.MatchString(id) {
		return fmt.Errorf("gateway id must be a lowercase DNS-safe id of 1 to 63 characters, got %q", id)
	}
	reason := strings.TrimSpace(i.value("reason"))
	if !slices.Contains(retireOwnedReasons, reason) {
		return fmt.Errorf("--reason must be one of %s, got %q", strings.Join(retireOwnedReasons, ", "), i.value("reason"))
	}
	ownerUID := strings.TrimSpace(i.value("owner"))
	if i.has("owner") && ownerUID == "" {
		return errors.New("--owner must not be empty")
	}
	leaseID := strings.TrimSpace(i.value("lease-id"))
	if i.has("lease-id") && leaseID == "" {
		return errors.New("--lease-id must not be empty")
	}
	var generation int
	if i.has("generation") {
		var err error
		generation, err = positiveInt("generation", i.value("generation"))
		if err != nil {
			return err
		}
	}
	expectedDesiredStatus := strings.TrimSpace(i.value("expected-desired-status"))
	if i.has("expected-desired-status") && !slices.Contains(retireOwnedDesiredStatuses, expectedDesiredStatus) {
		return fmt.Errorf("--expected-desired-status must be one of %s, got %q", strings.Join(retireOwnedDesiredStatuses, ", "), i.value("expected-desired-status"))
	}
	var expectedUpdatedAt int64
	hasExpectedUpdatedAt := i.has("expected-updated-at")
	if hasExpectedUpdatedAt {
		var err error
		expectedUpdatedAt, err = strconv.ParseInt(strings.TrimSpace(i.value("expected-updated-at")), 10, 64)
		if err != nil || expectedUpdatedAt < 0 {
			return fmt.Errorf("--expected-updated-at must be a non-negative integer, got %q", i.value("expected-updated-at"))
		}
	}
	if reason == "owned-gateway-not-kept" && (expectedDesiredStatus == "" || !hasExpectedUpdatedAt) {
		return errors.New("--reason=owned-gateway-not-kept requires --expected-desired-status and --expected-updated-at")
	}
	authorityGateway := strings.TrimSpace(i.value("authoritative-gateway"))
	if i.has("authoritative-gateway") && authorityGateway == "" {
		return errors.New("--authoritative-gateway must not be empty")
	}
	authorityLeaseStatus := strings.TrimSpace(i.value("authoritative-lease-status"))
	if i.has("authoritative-lease-status") {
		if authorityLeaseStatus == "" {
			return errors.New("--authoritative-lease-status must not be empty")
		}
		if authorityGateway == "" {
			return errors.New("--authoritative-lease-status requires --authoritative-gateway")
		}
		if !slices.Contains(retireOwnedAuthorityStatuses, authorityLeaseStatus) {
			return fmt.Errorf("--authoritative-lease-status must be one of %s, got %q", strings.Join(retireOwnedAuthorityStatuses, ", "), i.value("authoritative-lease-status"))
		}
	}
	telemetryFenceOp := strings.TrimSpace(i.value("telemetry-fence-op"))
	if i.has("telemetry-fence-op") && telemetryFenceOp == "" {
		return errors.New("--telemetry-fence-op must not be empty")
	}
	telemetryFenceStatus := strings.TrimSpace(i.value("telemetry-fence-status"))
	if i.has("telemetry-fence-status") {
		if telemetryFenceStatus == "" {
			return errors.New("--telemetry-fence-status must not be empty")
		}
		if telemetryFenceOp == "" {
			return errors.New("--telemetry-fence-status requires --telemetry-fence-op")
		}
		if !slices.Contains(retireOwnedTelemetryStatuses, telemetryFenceStatus) {
			return fmt.Errorf("--telemetry-fence-status must be one of %s, got %q", strings.Join(retireOwnedTelemetryStatuses, ", "), i.value("telemetry-fence-status"))
		}
	}
	zeroWorkloadRecoveryOp := strings.TrimSpace(i.value("zero-workload-recovery-op"))
	if i.has("zero-workload-recovery-op") && zeroWorkloadRecoveryOp == "" {
		return errors.New("--zero-workload-recovery-op must not be empty")
	}
	if i.has("offline") {
		if ownerUID == "" || generation <= 0 {
			return errors.New("gateway retire-owned with --offline requires --owner=<uid> and --generation=<n>")
		}
	} else {
		gateways, err := i.gateways(true)
		if err != nil {
			return err
		}
		gateway, err := findGateway(gateways, id)
		if err != nil {
			return err
		}
		if !gateway.isolated() {
			return fmt.Errorf("gateway %q is not an isolated gateway", gateway.GatewayID)
		}
		dr := gateway.DisposableRuntime.value
		if ownerUID == "" {
			if dr != nil && strings.TrimSpace(dr.OwnerUID) != "" {
				ownerUID = strings.TrimSpace(dr.OwnerUID)
			} else {
				ownerUID = strings.TrimSpace(gateway.OwnerID)
			}
		}
		if generation <= 0 && dr != nil && dr.Generation > 0 {
			generation = dr.Generation
		}
		if leaseID == "" && dr != nil && strings.TrimSpace(dr.LeaseID) != "" {
			leaseID = strings.TrimSpace(dr.LeaseID)
		}
		if ownerUID == "" {
			return fmt.Errorf("gateway %q has no owner metadata; pass --owner=<uid>", gateway.GatewayID)
		}
		if generation <= 0 {
			return fmt.Errorf("gateway %q has no allocation generation metadata; pass --generation=<n>", gateway.GatewayID)
		}
	}
	body := map[string]any{
		"ownerUid":   ownerUID,
		"generation": generation,
		"reason":     reason,
	}
	if leaseID != "" {
		body["leaseId"] = leaseID
	}
	if expectedDesiredStatus != "" {
		body["expectedDesiredStatus"] = expectedDesiredStatus
	}
	if hasExpectedUpdatedAt {
		body["expectedUpdatedAt"] = expectedUpdatedAt
	}
	if authorityGateway != "" {
		body["authoritativeGatewayId"] = authorityGateway
	}
	if authorityLeaseStatus != "" {
		body["authoritativeLeaseStatus"] = authorityLeaseStatus
	}
	if telemetryFenceOp != "" {
		body["telemetryFenceOperationId"] = telemetryFenceOp
	}
	if telemetryFenceStatus != "" {
		body["telemetryFenceStatus"] = telemetryFenceStatus
	}
	if zeroWorkloadRecoveryOp != "" {
		body["zeroWorkloadRecoveryOperationId"] = zeroWorkloadRecoveryOp
	}
	c := change{
		request: post(admin.Path("isolated-gateways", id, "retire-owned"), body),
		done:    fmt.Sprintf("owned isolated gateway %s retirement queued (%s)", id, reason),
	}
	request, data, applied, err := i.send(c)
	if err != nil || !applied {
		return err
	}
	if i.json {
		return i.printJSON(changeDocument{Request: describeRequest(request), Response: rawJSON(data)})
	}
	var result struct {
		Retired *bool `json:"retired"`
	}
	if json.Unmarshal(data, &result) == nil && result.Retired != nil {
		c.done = fmt.Sprintf("owned isolated gateway %s retirement queued (%s, retired=%t)", id, reason, *result.Retired)
	}
	i.printResult(c, data)
	return nil
}
