package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/octogee-ai/octogee-fleet/internal/admin"
	"github.com/octogee-ai/octogee-fleet/internal/terminal"
)

const provisioningComplete = "complete"

var userCommands = []*command{
	{
		path: words("user ls"), usage: "[--gateway=<gateway>]", summary: "List users and their placement, and report drift in both directions.",
		flags:    []flagSpec{valued("gateway", "<gateway>", "Only users placed on or mounted on this gateway.")},
		examples: []string{"", "--gateway=shared-a"},
		run:      userList,
	},
	{
		path: words("user inspect"), usage: "<user>", argc: 1, summary: "Show the full diagnostic for one user.",
		examples: []string{"ada"},
		run:      userInspect,
	},
	{
		path: words("user add"), usage: "<name> --email=<address>", argc: 1, summary: "Create and admit a user.",
		flags:    []flagSpec{valued("email", "<address>", "The user's email address.")},
		required: []string{"email"}, mutating: true,
		examples: []string{"lin --email=lin@example.com", "lin --email=lin@example.com --apply"},
		run:      userAdd,
	},
	{
		path: words("user issue-passwords"), usage: "<user>", argc: 1, summary: "Set new chat and git passwords and print them once.", mutating: true,
		examples: []string{"lin --apply"},
		run:      userIssuePasswords,
	},
	{
		path: words("user assign"), usage: "<user> --to=<gateway>", argc: 1, summary: "Place a user who has no gateway.",
		flags:    []flagSpec{valued("to", "<gateway>", "The gateway to place the user on.")},
		required: []string{"to"}, mutating: true,
		examples: []string{"lin --to=shared-a", "lin --to=shared-a --apply"},
		run:      userAssign,
	},
	{
		path: words("user migrate"), usage: "<user> (--to=<gateway> [--source-transfer=retained-pod] | --to-isolated=<sizing profile> [--sha=<full-sha>])", argc: 1, summary: "Move a placed user to another gateway, or to a new isolated gateway.",
		flags: []flagSpec{
			valued("to", "<gateway>", "The gateway to move the user to."),
			valued("source-transfer", "retained-pod", "Carry the user's state over from their retained pod."),
			valued("to-isolated", "<sizing profile>", "Create an isolated gateway of this sizing profile and move the user to it."),
			valued("sha", "<full-sha>", "Boot the new isolated gateway on this published build."),
		},
		mutating: true,
		examples: []string{"ada --to=shared-b", "ada --to-isolated=standard --apply"},
		run:      userMigrate,
	},
	{
		path: words("user restore-serving"), usage: "<user>", argc: 1, summary: "Return a user to serving after a failed move left them quiescing.", mutating: true,
		examples: []string{"ada", "ada --apply"},
		run:      userRestoreServing,
	},
	{
		path: words("user unassign"), usage: "<user>", argc: 1, summary: "Remove a user's placement.", mutating: true,
		examples: []string{"ada"},
		run:      userUnassign,
	},
	{
		path: words("user release"), usage: "<user> [--expected-gateway=<gateway>]", argc: 1,
		summary: "Release an operator-managed user back to automatic fleet placement (cowboy).",
		flags: []flagSpec{
			valued("expected-gateway", "<gateway>", "Only release if the user is serving on this shared gateway with no operation in flight."),
		},
		mutating: true,
		examples: []string{"ada", "ada --apply", "ada --expected-gateway=shared-a --apply"},
		run:      userRelease,
	},
	{
		path: words("user archive-home"), usage: "<user>", argc: 1, summary: "Archive an eligible parked computer's home and release its provisioned disks.", mutating: true,
		examples: []string{"ada", "ada --apply"},
		run:      userArchiveHome,
	},
	{
		path: words("user replace-vm"), usage: "<user> [--force --accept-boot-data-loss]", argc: 1, summary: "Replace the VM of the user's isolated gateway.",
		flags:    breakGlassFlags,
		mutating: true,
		examples: []string{"ada"},
		run:      userReplaceVM,
	},
	{
		path: words("user delete"), usage: "<user> [--erase-now]", argc: 1, summary: "Schedule a user's deletion; --erase-now erases at once.",
		flags:    []flagSpec{bare("erase-now", "Erase the user at once instead of after the waiting period.")},
		mutating: true,
		examples: []string{"lin", "lin --erase-now --apply"},
		run:      userDelete,
	},
	{
		path: words("user broker"), usage: "<user>", argc: 1, summary: "Show the user's model broker diagnostics.",
		examples: []string{"ada"},
		run:      userBroker,
	},
}

func userList(i *invocation) error {
	filter := i.value("gateway")
	if filter != "" {
		if _, err := i.gateway(filter); err != nil {
			return err
		}
	}
	directory, err := i.placement()
	if err != nil {
		return err
	}
	var listed []placedUser
	for _, user := range directory.Users {
		if filter == "" || user.AssignedGatewayID == filter || user.MountedGatewayID == filter {
			listed = append(listed, user)
		}
	}
	if i.json {
		return i.printJSON(map[string]any{"users": recordsOf(listed, func(u placedUser) json.RawMessage { return u.record })})
	}
	var rows [][]string
	var drift []string
	for _, user := range listed {
		rows = append(rows, []string{i.style.bold(user.displayName()), i.style.dim(user.ID), dash(user.AssignedGatewayID), dash(user.MountedGatewayID), i.style.state(user.ProvisioningStatus)})
		if line := user.drift(); line != "" {
			drift = append(drift, line)
		}
	}
	i.table([]string{"name", "id", "gateway", "mounted", "status"}, rows, "no users")
	for _, line := range drift {
		i.warn(line)
	}
	return nil
}

func userInspect(i *invocation) error {
	user, err := i.namedUser()
	if err != nil {
		return err
	}
	gateways, err := i.gateways(false)
	if err != nil {
		return err
	}
	var owned []gatewaySummary
	for _, gateway := range gateways {
		if gateway.isolated() && gateway.OwnerID == user.ID {
			owned = append(owned, gateway)
		}
	}
	reads, err := i.readVMs(owned)
	if err != nil {
		return err
	}
	if i.json {
		isolated := make([]map[string]any, 0, len(owned))
		failures := make([]map[string]any, 0)
		for index, gateway := range owned {
			entry := map[string]any{"gateway": gateway.record, "vm": reads.details[index].vmRecord}
			if failure := reads.failures[index]; failure != nil {
				entry["vm"] = nil
				failures = append(failures, map[string]any{"gatewayId": gateway.GatewayID, "error": failure.Error()})
			}
			isolated = append(isolated, entry)
		}
		if err := i.printJSON(map[string]any{"user": user.record, "isolatedGateways": isolated, "errors": failures}); err != nil {
			return err
		}
		return reads.failed()
	}
	i.line(i.style.bold(user.displayName()) + "  " + i.style.dim(user.ID))
	target := ""
	if string(user.TargetGatewayID) != user.AssignedGatewayID {
		target = dash(string(user.TargetGatewayID))
	}
	userFields := []field{
		{"email", string(user.Email)},
		{"gateway", dash(user.AssignedGatewayID)},
		{"placement target", target},
		{"mounted on", dash(user.MountedGatewayID)},
		{"provisioning", i.style.dot(user.ProvisioningStatus)},
		{"placement", i.style.state(user.DriftState)},
	}
	for index, gateway := range owned {
		vm := reads.cell(i.style, index)
		userFields = append(userFields, field{"isolated gateway", fmt.Sprintf("%s %s, VM %s", i.style.bold(gateway.GatewayID), i.style.state(gateway.DesiredStatus), vm)})
	}
	if text := user.LatestOperation.unreadable(); text != "" {
		userFields = append(userFields, field{"latest operation", text})
	} else if operation := user.LatestOperation.value; operation != nil {
		userFields = append(userFields, field{"latest operation", fmt.Sprintf("%s %s %s", i.style.bold(string(operation.ID)), operation.Kind, i.style.state(string(operation.Status)))})
	}
	i.fields(userFields)
	if line := user.drift(); line != "" {
		i.warn(line)
	}
	return reads.failed()
}

func userAdd(i *invocation) error {
	name := i.args[0]
	directory, err := i.placement()
	if err != nil {
		return err
	}
	if _, err := directory.user(name); err == nil {
		return fmt.Errorf("the name %q is already taken", name)
	}
	return i.apply(change{
		request: post(admin.Path("users"), map[string]any{"name": name, "email": i.value("email")}),
		done:    "user " + name + " created",
		next: []string{
			"place them on a gateway: " + i.command("user assign "+name+" --to=<gateway> --apply"),
			"once user inspect shows provisioning complete: " + i.command("user issue-passwords "+name+" --apply"),
		},
	})
}

type signIn struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type oneTimePasswords struct {
	OperationID string `json:"operationId"`
	Chat        signIn `json:"chat"`
	Git         signIn `json:"git"`
}

func userIssuePasswords(i *invocation) error {
	user, err := i.namedUser()
	if err != nil {
		return err
	}
	if user.ProvisioningStatus != provisioningComplete {
		return fmt.Errorf("%s has not finished provisioning (status %s)", user.displayName(), dash(user.ProvisioningStatus))
	}
	request, data, applied, err := i.send(change{request: post(admin.Path("users", user.ID, "one-time-passwords"), nil)})
	if err != nil || !applied {
		return err
	}
	return i.printOneTimePasswords(request, data)
}

// passwordLine writes a line of the password table without escaping it, so
// that the operator sees the passwords exactly as the Admin API set them. The
// rest of the row is escaped before it gets here.
func (u ui) passwordLine(text string) { fmt.Fprintln(u.out, coloured(text)) }

const passwordsShownOnce = "These passwords are shown once and are not stored. Git asks for a new one at first sign-in; ask the user to change the chat password too."

func (i *invocation) printOneTimePasswords(request admin.Request, data []byte) error {
	var issued oneTimePasswords
	if err := json.Unmarshal(data, &issued); err != nil || issued.Chat.Password == "" || issued.Git.Password == "" {
		return errors.New("the server returned no passwords; run this command again to issue new ones")
	}
	if i.json {
		i.notice(passwordsShownOnce)
		return i.printJSON(changeDocument{Request: describeRequest(request), Response: rawJSON(data)})
	}
	if i.style.glyphs {
		i.ok("new passwords issued")
	} else {
		i.line("applied: new passwords issued")
	}
	i.detail("operation " + i.style.bold(issued.OperationID))
	i.writeTable(i.passwordLine, []string{"system", "username", "password"}, [][]string{
		{"chat", terminal.Escape(issued.Chat.Username), i.style.bold(issued.Chat.Password)},
		{"git", terminal.Escape(issued.Git.Username), i.style.bold(issued.Git.Password)},
	}, "")
	i.warn(passwordsShownOnce)
	return nil
}

func userAssign(i *invocation) error {
	user, target, err := i.userAndTarget()
	if err != nil {
		return err
	}
	if user.AssignedGatewayID == target.GatewayID {
		return i.unchanged(fmt.Sprintf("%s is already on %s", user.displayName(), target.GatewayID))
	}
	if user.AssignedGatewayID != "" {
		return fmt.Errorf("%s is already on %s; use `octogee-fleet user migrate` to move them", user.displayName(), user.AssignedGatewayID)
	}
	if target.GatewayClass == classIsolated && target.OwnerID != user.ID {
		return fmt.Errorf("gateway %q is isolated for another user", target.GatewayID)
	}
	return i.apply(change{
		request: post(admin.Path("users", user.ID, "assign"), map[string]any{"gatewayId": target.GatewayID}),
		done:    user.displayName() + " assigned to " + target.GatewayID,
	})
}

func userMigrate(i *invocation) error {
	if i.has("to") == i.has("to-isolated") {
		return errors.New("user migrate takes exactly one of --to=<gateway> and --to-isolated=<sizing profile>")
	}
	if i.has("to-isolated") {
		return userMigrateToIsolated(i)
	}
	if i.has("sha") {
		return errors.New("--sha applies only to a move with --to-isolated=<sizing profile>")
	}
	transfer := i.value("source-transfer")
	if i.has("source-transfer") && transfer != "retained-pod" {
		return fmt.Errorf("--source-transfer must be retained-pod, got %q", transfer)
	}
	user, target, err := i.userAndTarget()
	if err != nil {
		return err
	}
	if user.AssignedGatewayID == "" {
		return fmt.Errorf("%s has no gateway to move from; use `octogee-fleet user assign` to place them", user.displayName())
	}
	if user.AssignedGatewayID == target.GatewayID {
		return i.unchanged(fmt.Sprintf("%s is already on %s", user.displayName(), target.GatewayID))
	}
	body := map[string]any{"to": target.GatewayID}
	if transfer != "" {
		body["sourceTransfer"] = transfer
	}
	return i.apply(change{
		request: post(admin.Path("users", user.ID, "migrate"), body),
		done:    fmt.Sprintf("migration of %s from %s to %s queued", user.displayName(), user.AssignedGatewayID, target.GatewayID),
	})
}

func userMigrateToIsolated(i *invocation) error {
	if i.has("source-transfer") {
		return errors.New("--source-transfer applies only to a move with --to=<gateway>")
	}
	profile := i.value("to-isolated")
	body := map[string]any{"sizingProfile": profile}
	if i.has("sha") {
		sha, err := fullSHA(i.value("sha"))
		if err != nil {
			return err
		}
		body["sourceSha"] = sha
	}
	user, err := i.namedUser()
	if err != nil {
		return err
	}
	if user.AssignedGatewayID == "" {
		return fmt.Errorf("%s has no gateway to move from; use `octogee-fleet user assign` to place them", user.displayName())
	}
	return i.apply(change{
		request: post(admin.Path("users", user.ID, "isolated-gateway"), body),
		done:    fmt.Sprintf("isolated gateway (%s) requested for %s, and their migration queued", profile, user.displayName()),
	})
}

func (i *invocation) userAndTarget() (placedUser, gatewaySummary, error) {
	user, err := i.namedUser()
	if err != nil {
		return placedUser{}, gatewaySummary{}, err
	}
	target, err := i.gateway(i.value("to"))
	if err != nil {
		return placedUser{}, gatewaySummary{}, err
	}
	if user.AssignedGatewayID != target.GatewayID && target.DesiredStatus != statusRunning {
		return placedUser{}, gatewaySummary{}, fmt.Errorf("gateway %q is %s, not running", target.GatewayID, target.DesiredStatus)
	}
	return user, target, nil
}

const sourceResumeFailed = "source-resume-failed"

// restoreServingTimeout outlasts the Admin API, which waits up to a minute on
// the gateway twice before it answers.
const restoreServingTimeout = 3 * time.Minute

func userRestoreServing(i *invocation) error {
	user, err := i.namedUser()
	if err != nil {
		return err
	}
	restored := change{request: post(admin.Path("users", user.ID, "restore-serving"), nil), done: user.displayName() + " returned to serving"}
	restored.request.Timeout = restoreServingTimeout
	if user.AssignedGatewayID != "" {
		restored.done += " on " + user.AssignedGatewayID
	}
	request, data, applied, err := i.send(restored)
	if err != nil {
		return i.sourceNotResumed(user, err)
	}
	if !applied {
		return nil
	}
	// An answer that cannot be read does not say what became of the scheduled
	// work, and is warned about as such.
	var answer map[string]any
	if json.Unmarshal(data, &answer) != nil {
		answer = nil
	}
	move := "move them to a gateway you choose: " + i.command("user migrate "+i.args[0]+" --to=<gateway>")
	if warning := scheduledWorkWarning(user.displayName(), answer["schedulesRestored"]); warning != "" {
		restored.warnings = append(restored.warnings, warning)
	}
	if answer["sourceDraining"] == true {
		gateway, _ := answer["gatewayId"].(string)
		restored.warnings = append(restored.warnings, cmp.Or(gateway, "the source gateway")+" is draining, and nothing will move "+user.displayName()+" off it automatically")
		restored.next = []string{move, i.journalCommand(operationIDs(data))}
	}
	if i.json {
		for _, warning := range restored.warnings {
			i.notice(warning)
		}
		if len(restored.next) > 0 {
			i.notice(move)
		}
		return i.printJSON(changeDocument{Request: describeRequest(request), Response: rawJSON(data)})
	}
	i.printResult(restored, data)
	return nil
}

// scheduledWorkWarning says what a repair left to see to in the user's
// scheduled work, from the schedulesRestored of the Admin API's answer.
func scheduledWorkWarning(name string, restored any) string {
	switch restored {
	case true, "none":
		return ""
	case false:
		return name + " is serving again, but their scheduled work was not restored and needs attention"
	case "unknown":
		return name + " is serving again, but their scheduled work may have been left disabled and needs checking"
	}
	return fmt.Sprintf("%s is serving again, but their scheduled work needs checking: the Admin API answered schedulesRestored=%s, which octogee-fleet does not know", name, fieldText(restored))
}

// sourceNotResumed says that the source gateway did not resume the user, when
// that is why the Admin API failed.
func (i *invocation) sourceNotResumed(user placedUser, err error) error {
	var failed *admin.HTTPError
	if !errors.As(err, &failed) || failed.Code != sourceResumeFailed {
		return err
	}
	cause := "the gateway answered the resume with an error"
	if failed.Status == http.StatusServiceUnavailable {
		cause = "the gateway could not be reached"
	}
	hints := []string{
		cause + "; nothing was changed",
		"once the gateway answers, run this again: " + i.command("user restore-serving "+i.args[0]+" --apply"),
	}
	if i.has("idempotency-key") {
		hints = append(hints, "leave out --idempotency-key or pass a new key: the Admin API answers a repeat of a used key with a 409 and does not ask the gateway again")
	}
	return advise(fmt.Errorf("the source gateway could not resume %s (%s): %s", user.displayName(), failed.Label(), failed.Message), hints...)
}

func userUnassign(i *invocation) error {
	user, err := i.namedUser()
	if err != nil {
		return err
	}
	done := user.displayName() + " unassigned"
	if user.AssignedGatewayID != "" {
		done += " from " + user.AssignedGatewayID
	}
	return i.apply(change{request: post(admin.Path("users", user.ID, "unassign"), nil), done: done})
}

func userRelease(i *invocation) error {
	expected := strings.TrimSpace(i.value("expected-gateway"))
	if i.has("expected-gateway") && expected == "" {
		return errors.New("--expected-gateway must not be empty")
	}
	user, err := i.namedUser()
	if err != nil {
		return err
	}
	body := map[string]any{"managedBy": "cowboy"}
	done := user.displayName() + " released to automatic fleet placement"
	if expected != "" {
		gateway, err := i.gateway(expected)
		if err != nil {
			return err
		}
		if gateway.isolated() {
			return fmt.Errorf("gateway %q is isolated; --expected-gateway must be a shared gateway", gateway.GatewayID)
		}
		body["expectedGatewayId"] = gateway.GatewayID
		done += " on " + gateway.GatewayID
	}
	return i.apply(change{
		request: admin.Request{Method: http.MethodPatch, Path: admin.Path("users", user.ID, "placement"), Body: body},
		done:    done,
	})
}

func userArchiveHome(i *invocation) error {
	user, err := i.namedUser()
	if err != nil {
		return err
	}
	return i.apply(change{
		request: post(admin.Path("users", user.ID, "vm", "archive"), map[string]any{}),
		done:    "home archive queued for " + user.displayName(),
	})
}

func userReplaceVM(i *invocation) error {
	user, err := i.namedUser()
	if err != nil {
		return err
	}
	return i.replaceVM(admin.Path("users", user.ID, "vm", "replace"), "VM replacement for "+user.displayName()+"'s isolated gateway queued")
}

func userDelete(i *invocation) error {
	user, err := i.namedUser()
	if err != nil {
		return err
	}
	done := user.displayName() + " scheduled for deletion"
	if i.has("erase-now") {
		done = user.displayName() + " scheduled for erasure now"
	}
	return i.apply(change{request: post(admin.Path("users", user.ID, "delete"), map[string]any{"eraseNow": i.has("erase-now")}), done: done})
}

func userBroker(i *invocation) error {
	user, err := i.namedUser()
	if err != nil {
		return err
	}
	var response struct {
		Windows []struct {
			Start    instant `json:"windowStartMs"`
			Tokens   int64   `json:"totalTokens"`
			Requests int64   `json:"requestCount"`
			Cost     float64 `json:"costUsd"`
		} `json:"windows"`
	}
	diagnostics, err := i.read(admin.Path("users", user.ID, "broker-diagnostics"), nil, &response)
	if err != nil {
		return err
	}
	if i.json {
		return i.printJSON(diagnostics)
	}
	rows := make([][]string, 0, len(response.Windows))
	for _, window := range response.Windows {
		rows = append(rows, []string{i.stampShort(window.Start), strconv.FormatInt(window.Requests, 10), strconv.FormatInt(window.Tokens, 10), fmt.Sprintf("$%.2f", window.Cost)})
	}
	i.line(i.style.bold(user.displayName()) + "  " + i.style.dim("model broker usage by window"))
	i.table([]string{"window", "requests", "tokens", "cost"}, rows, "no usage in the recent windows")
	i.line(i.style.dim("--format=json adds daily usage by model, the token breakdown and recent calls"))
	return nil
}
