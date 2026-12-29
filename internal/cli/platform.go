package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/octogee-ai/octogee-fleet/internal/admin"
)

var platformCommands = []*command{
	{
		path: words("ops ls"), usage: "[--status=<status>] [--limit=<n>]", summary: "List operations from the journal.",
		flags: []flagSpec{
			valued("status", "<status>", "Only operations with this status, such as failed, or unresolved."),
			valued("limit", "<n>", "List at most n operations."),
		},
		examples: []string{"", "--status=failed --limit=10"},
		run:      opsList,
	},
	{
		path: words("ops inspect"), usage: "<operation>", argc: 1, summary: "Show one operation's steps and outcome.",
		examples: []string{"<operation>"},
		run:      opsInspect,
	},
	{
		path: words("ops parked"), summary: "List parked operations waiting on operator resume.",
		examples: []string{"", "--format=json"},
		run:      opsParked,
	},
	{
		path: words("ops resume"), usage: "<operation> --reason=<why>", argc: 1, mutating: true,
		summary:  "Resume a parked operation after addressing its stall.",
		flags:    []flagSpec{valued("reason", "<why>", "Explain why this operation can run again. Required.")},
		examples: []string{`<operation> --reason="controller updated"`},
		run:      opsResume,
	},
	{
		path: words("ops cancel"), usage: "<operation> --reason=<why> [--allow-uncommitted-final]", argc: 1, mutating: true,
		summary: "Cancel a migrate-user operation that has not committed.",
		flags: []flagSpec{
			valued("reason", "<why>", "Explain why this move should be cancelled. Required."),
			bare("allow-uncommitted-final", "Allow cancelling a stalled move whose final sync has not committed."),
		},
		required: []string{"reason"},
		examples: []string{
			`<operation> --reason="source unhealthy"`,
			`<operation> --reason="source unhealthy" --apply`,
			`<operation> --reason="final sync stalled uncommitted" --allow-uncommitted-final --apply`,
		},
		run: opsCancel,
	},
	{
		path: words("ops recover-missing-schedules"), usage: "<operation> --reason=<why> --confirm-empty-schedules", argc: 1, mutating: true,
		summary: "Recover missing schedules for an operation after confirming they are empty.",
		flags: []flagSpec{
			valued("reason", "<why>", "Explain why missing schedules should be recovered. Required."),
			bare("confirm-empty-schedules", "Confirm that the operation's schedules are empty before recovering. Required."),
		},
		required: []string{"reason", "confirm-empty-schedules"},
		examples: []string{
			`<operation> --reason="schedules missing after restore" --confirm-empty-schedules`,
			`<operation> --reason="schedules missing after restore" --confirm-empty-schedules --apply`,
		},
		run: opsRecoverMissingSchedules,
	},
	{
		path: words("ops retry-shared-rebuild"), usage: "<operation> --reason=<why>", argc: 1, mutating: true,
		summary:  "Retry an automatic Shared rebuild after verified rollback.",
		flags:    []flagSpec{valued("reason", "<why>", "Describe the repair for the audit journal.")},
		required: []string{"reason"},
		examples: []string{`<operation> --reason="source checkpoint repaired"`},
		run:      opsRetrySharedRebuild,
	},
	{
		path: words("ops retarget-shared-rebuild"), usage: "<operation> --to=<gateway> --reason=<why>", argc: 1, mutating: true,
		summary: "Move a parked automatic Shared rebuild to another Shared gateway.",
		flags: []flagSpec{
			valued("to", "<gateway>", "The Shared gateway that takes over as the target."),
			valued("reason", "<why>", "Describe the repair for the audit journal."),
		},
		required: []string{"to", "reason"},
		examples: []string{`<operation> --to=shared-b --reason="target lost the restore"`},
		run:      opsRetargetSharedRebuild,
	},
	{
		path: words("config inspect"), summary: "Show platform fleet configuration.",
		examples: []string{""},
		run:      configInspect,
	},
	{
		path: words("builds ls"), usage: "[--service=<service>] [--limit=<n>]", summary: "List builds.",
		flags: []flagSpec{
			valued("service", "<service>", "The image whose builds to list; the Admin API names the ones it accepts."),
			valued("limit", "<n>", "List at most n builds."),
		},
		examples: []string{"", "--limit=5"},
		run:      buildsList,
	},
	{
		path: words("release status"), usage: "[--sha=<full-sha>]", summary: "Show release convergence across the fleet.",
		flags:    []flagSpec{valued("sha", "<full-sha>", "Assess every non-retired gateway against this immutable release.")},
		examples: []string{"", "--sha=<full-sha>"},
		run:      releaseStatus,
	},
	{
		path: words("logs"), usage: "[--level=<level>] [--service=<names>] [--user=<names>] [--migration=<id>] [--gateway=<gateway>] [--since=<age>] [--no-follow] [--format=text|json]", summary: "Tail shared-gateway and VM-gateway logs together.",
		flags: []flagSpec{
			valued("level", "<level>", "The lowest severity to show, such as warn or error."),
			valued("service", "<names>", "Only these services, separated by commas."),
			valued("user", "<names>", "Only these users, separated by commas."),
			valued("migration", "<id>", "Only this migration."),
			valued("gateway", "<gateway>", "Only this gateway."),
			valued("since", "<age>", "How far back to read, such as 30m or 2h. Needs --no-follow."),
			bare("no-follow", "Print what is there and stop, instead of following new lines."),
			valued("format", "text|json", "Print lines for people, or the Admin API's JSON lines."),
		},
		examples: []string{"--gateway=shared-a --level=warn", "--no-follow --since=30m --user=ada"},
		run:      logs,
	},
}

func limitedQuery(i *invocation, filter string) (url.Values, error) {
	query := url.Values{}
	if i.has(filter) {
		query.Set(filter, i.value(filter))
	}
	if i.has("limit") {
		limit, err := positiveInt("limit", i.value("limit"))
		if err != nil {
			return nil, err
		}
		query.Set("limit", strconv.Itoa(limit))
	}
	return query, nil
}

// operationView is an operation or an audit from the journal.
type operationView struct {
	ID          string         `json:"id"`
	Kind        string         `json:"kind"`
	What        string         `json:"what"`
	Status      string         `json:"status"`
	CreatedBy   string         `json:"createdBy"`
	CreatedAt   instant        `json:"createdAt"`
	CompletedAt instant        `json:"completedAt"`
	GatewayID   string         `json:"gatewayId"`
	Target      map[string]any `json:"target"`
	Error       any            `json:"error"`
	Steps       []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		Error  any    `json:"error"`
	} `json:"steps"`
}

// label is the operation's kind, or what an audit without a kind did. A
// compact label has hyphens for spaces, for piped tables.
func (o operationView) label(compact bool) string {
	switch {
	case o.Kind != "":
		return o.Kind
	case compact:
		return dash(strings.ReplaceAll(strings.TrimSpace(o.What), " ", "-"))
	}
	return dash(o.What)
}

func opsList(i *invocation) error {
	query, err := limitedQuery(i, "status")
	if err != nil {
		return err
	}
	var response struct {
		Operations []operationView `json:"operations"`
	}
	raw, err := i.read(admin.Path("operations"), query, &response)
	if err != nil {
		return err
	}
	if i.json {
		return i.printJSON(raw)
	}
	rows := make([][]string, 0, len(response.Operations))
	for _, operation := range response.Operations {
		rows = append(rows, []string{
			i.style.bold(operation.ID), operation.label(!i.style.glyphs), i.style.state(operation.Status), dash(operation.CreatedBy), i.ago(operation.CreatedAt),
		})
	}
	i.table([]string{"id", "kind", "status", "by", "created"}, rows, "no operations")
	return nil
}

func buildsList(i *invocation) error {
	query, err := limitedQuery(i, "service")
	if err != nil {
		return err
	}
	var response struct {
		Builds []struct {
			Tag      string  `json:"tag"`
			PushedAt instant `json:"pushedAt"`
			Digest   string  `json:"digest"`
		} `json:"builds"`
	}
	raw, err := i.read(admin.Path("builds"), query, &response)
	if err != nil {
		return err
	}
	if i.json {
		return i.printJSON(raw)
	}
	rows := make([][]string, 0, len(response.Builds))
	for _, build := range response.Builds {
		rows = append(rows, []string{i.style.bold(dash(build.Tag)), i.ago(build.PushedAt), i.style.dim(shortDigest(build.Digest))})
	}
	i.table([]string{"tag", "pushed", "digest"}, rows, "no builds")
	return nil
}

// shortDigest keeps an image digest's algorithm and its first 12 hex digits.
func shortDigest(digest string) string {
	algorithm, hex, found := strings.Cut(digest, ":")
	if !found {
		return dash(shortSHA(digest))
	}
	return algorithm + ":" + shortSHA(hex)
}

func opsParked(i *invocation) error {
	var response struct {
		Operations []struct {
			OperationID   string         `json:"operationId"`
			Kind          string         `json:"kind"`
			UID           *string        `json:"uid"`
			FromGatewayID *string        `json:"fromGatewayId"`
			ToGatewayID   *string        `json:"toGatewayId"`
			GatewayID     *string        `json:"gatewayId"`
			Park          map[string]any `json:"park"`
			ParkedForMs   int64          `json:"parkedForMs"`
			QueuedBehind  []struct {
				ID        string `json:"id"`
				Kind      string `json:"kind"`
				WaitingOn string `json:"waitingOn"`
			} `json:"queuedBehind"`
		} `json:"operations"`
	}
	raw, err := i.read(admin.Path("operations", "parked"), nil, &response)
	if err != nil {
		return err
	}
	if i.json {
		return i.printJSON(raw)
	}
	rows := make([][]string, 0, len(response.Operations))
	for _, op := range response.Operations {
		user := ""
		if op.UID != nil {
			user = *op.UID
		}
		target := ""
		if op.FromGatewayID != nil || op.ToGatewayID != nil {
			var from, to string
			if op.FromGatewayID != nil {
				from = *op.FromGatewayID
			}
			if op.ToGatewayID != nil {
				to = *op.ToGatewayID
			}
			target = from + "->" + to
		} else if op.GatewayID != nil {
			target = *op.GatewayID
		}
		reason := ""
		if op.Park != nil && op.Park["reason"] != nil {
			reason = fieldText(op.Park["reason"])
		}
		rows = append(rows, []string{
			i.style.bold(op.OperationID),
			dash(op.Kind),
			dash(user),
			dash(target),
			formatParkedDuration(op.ParkedForMs),
			strconv.Itoa(len(op.QueuedBehind)),
			dash(reason),
		})
	}
	i.table([]string{"id", "kind", "user", "target", "parked", "queued", "reason"}, rows, "no parked operations")
	return nil
}

func formatParkedDuration(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	d := (time.Duration(ms) * time.Millisecond).Truncate(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
	}
}

func opsResume(i *invocation) error {
	reason := strings.TrimSpace(i.value("reason"))
	if reason == "" {
		return errors.New("ops resume requires --reason=<why>")
	}
	id := i.args[0]
	if !i.has("offline") {
		var state struct {
			Operation struct {
				ID        string `json:"id"`
				StallPark *struct {
					ParkedAt  int64  `json:"parkedAt"`
					ResumedAt *int64 `json:"resumedAt"`
				} `json:"stallPark"`
			} `json:"operation"`
		}
		if _, err := i.read(admin.Path("operations", id), nil, &state); err != nil {
			return err
		}
		park := state.Operation.StallPark
		if state.Operation.ID != id || park == nil || park.ParkedAt <= 0 || park.ResumedAt != nil {
			return errors.New("operation is not parked")
		}
	}
	return i.apply(change{
		request: post(admin.Path("operations", id, "resume-parked"), map[string]any{"reason": reason}),
		done:    "resume requested for operation " + id,
	})
}

func opsCancel(i *invocation) error {
	id, reason := i.args[0], strings.TrimSpace(i.value("reason"))
	if !recoveryOperationID.MatchString(id) || reason == "" {
		return errors.New("expected an operation ID and a nonempty --reason")
	}
	if !i.has("offline") {
		var state struct {
			Operation struct {
				ID                      string `json:"id"`
				CancellationRequestedAt *int64 `json:"cancellationRequestedAt"`
			} `json:"operation"`
		}
		if _, err := i.read(admin.Path("operations", id), nil, &state); err != nil {
			return err
		}
		if state.Operation.CancellationRequestedAt != nil && *state.Operation.CancellationRequestedAt > 0 && !i.has("apply") {
			return i.unchanged("operation " + id + " is already cancelled")
		}
	}
	body := map[string]any{"reason": reason}
	if i.has("allow-uncommitted-final") {
		body["allowUncommittedFinal"] = true
	}
	c := change{
		request: post(admin.Path("operations", id, "cancel"), body),
		done:    "cancellation requested for operation " + id,
	}
	request, data, applied, err := i.send(c)
	if err != nil || !applied {
		return err
	}
	if i.json {
		return i.printJSON(changeDocument{Request: describeRequest(request), Response: rawJSON(data)})
	}
	var result struct {
		Cancelled *bool `json:"cancelled"`
	}
	if json.Unmarshal(data, &result) == nil && result.Cancelled != nil {
		c.done = fmt.Sprintf("cancellation requested for operation %s (cancelled=%t)", id, *result.Cancelled)
	}
	i.printResult(c, data)
	return nil
}

func opsRecoverMissingSchedules(i *invocation) error {
	id, reason := i.args[0], strings.TrimSpace(i.value("reason"))
	if !recoveryOperationID.MatchString(id) || reason == "" {
		return errors.New("expected an operation ID and a nonempty --reason")
	}
	if !i.has("confirm-empty-schedules") {
		return errors.New("ops recover-missing-schedules requires --confirm-empty-schedules")
	}
	if !i.has("offline") {
		var state struct {
			Operation struct {
				ID string `json:"id"`
			} `json:"operation"`
		}
		if _, err := i.read(admin.Path("operations", id), nil, &state); err != nil {
			return err
		}
	}
	c := change{
		request: post(admin.Path("operations", id, "recover-missing-schedules"), map[string]any{
			"reason":                reason,
			"confirmEmptySchedules": true,
		}),
		done: "schedule recovery requested for operation " + id,
	}
	request, data, applied, err := i.send(c)
	if err != nil || !applied {
		return err
	}
	if i.json {
		return i.printJSON(changeDocument{Request: describeRequest(request), Response: rawJSON(data)})
	}
	var result struct {
		Recovered      *bool `json:"recovered"`
		AlreadyPresent *bool `json:"alreadyPresent"`
	}
	if json.Unmarshal(data, &result) == nil {
		var parts []string
		if result.Recovered != nil {
			parts = append(parts, fmt.Sprintf("recovered=%t", *result.Recovered))
		}
		if result.AlreadyPresent != nil {
			parts = append(parts, fmt.Sprintf("alreadyPresent=%t", *result.AlreadyPresent))
		}
		if len(parts) > 0 {
			c.done = fmt.Sprintf("schedule recovery requested for operation %s (%s)", id, strings.Join(parts, " "))
		}
	}
	i.printResult(c, data)
	return nil
}

func configInspect(i *invocation) error {
	var response struct {
		Config struct {
			SharedGatewayAutoscaling json.RawMessage            `json:"sharedGatewayAutoscaling"`
			SizingProfiles           map[string]json.RawMessage `json:"sizingProfiles"`
			DefaultGatewayID         *string                    `json:"defaultGatewayId"`
			DisposableGatewayIdleMs  *int64                     `json:"disposableGatewayIdleMs"`
		} `json:"config"`
	}
	raw, err := i.read(admin.Path("fleet", "state"), url.Values{"sections": {"config"}}, &response)
	if err != nil {
		return err
	}
	if i.json {
		return i.printJSON(raw)
	}
	cfg := response.Config
	autoscaling := formatAutoscaling(cfg.SharedGatewayAutoscaling)
	defaultGateway := ""
	if cfg.DefaultGatewayID != nil {
		defaultGateway = *cfg.DefaultGatewayID
	}
	disposableIdle := "unset"
	if cfg.DisposableGatewayIdleMs != nil {
		disposableIdle = fmt.Sprintf("%dms", *cfg.DisposableGatewayIdleMs)
	}
	profileNames := make([]string, 0, len(cfg.SizingProfiles))
	for name := range cfg.SizingProfiles {
		profileNames = append(profileNames, name)
	}
	sort.Strings(profileNames)

	i.line(i.style.bold("config") + "  fleet configuration")
	i.fields([]field{
		{"sharedGatewayAutoscaling", autoscaling},
		{"defaultGatewayId", defaultGateway},
		{"disposableGatewayIdleMs", disposableIdle},
		{"sizingProfiles", strings.Join(profileNames, ", ")},
	})
	return nil
}

func formatAutoscaling(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "unset"
	}
	var parsed struct {
		Enabled            *bool `json:"enabled"`
		BuildersPerGateway *int  `json:"buildersPerGateway"`
	}
	if json.Unmarshal(raw, &parsed) != nil || (parsed.Enabled == nil && parsed.BuildersPerGateway == nil) {
		return compactJSON(raw)
	}
	var parts []string
	if parsed.Enabled != nil {
		parts = append(parts, fmt.Sprintf("enabled=%t", *parsed.Enabled))
	}
	if parsed.BuildersPerGateway != nil {
		parts = append(parts, fmt.Sprintf("buildersPerGateway=%d", *parsed.BuildersPerGateway))
	}
	return strings.Join(parts, " ")
}

func opsInspect(i *invocation) error {
	var response struct {
		Operation operationView `json:"operation"`
	}
	raw, err := i.read(admin.Path("operations", i.args[0]), nil, &response)
	if err != nil {
		return err
	}
	if i.json {
		return i.printJSON(raw)
	}
	operation := response.Operation
	i.line(i.style.bold(operation.ID) + "  " + operation.label(false))
	what := ""
	if operation.Kind != "" {
		what = operation.What
	}
	failure := ""
	if operation.Error != nil {
		failure = i.style.red(fieldText(operation.Error))
	}
	i.fields([]field{
		{"status", i.style.dot(operation.Status)},
		{"what", what},
		{"by", operation.CreatedBy},
		{"created", i.stamp(operation.CreatedAt)},
		{"completed", i.stamp(operation.CompletedAt)},
		{"gateway", operation.GatewayID},
		{"target", fieldList(operation.Target)},
		{"error", failure},
	})
	if len(operation.Steps) > 0 {
		i.line("")
		rows := make([][]string, 0, len(operation.Steps))
		for _, step := range operation.Steps {
			problem := ""
			if step.Error != nil {
				problem = i.style.red(fieldText(step.Error))
			}
			rows = append(rows, []string{step.Name, i.style.state(step.Status), problem})
		}
		i.table([]string{"step", "status", "error"}, rows, "")
	}
	return nil
}

func targetReleaseStatus(i *invocation) error {
	target, err := fullSHA(i.value("sha"))
	if err != nil {
		return err
	}
	var response struct {
		Assessment struct {
			SourceSHA   string `json:"sourceSha"`
			PayloadHash string `json:"payloadHash"`
			Gateways    map[string]struct {
				State  string `json:"state"`
				Action string `json:"action"`
				Reason string `json:"reason"`
			} `json:"gateways"`
		} `json:"gatewayReleaseAssessment"`
	}
	raw, err := i.read(admin.Path("release-status"), url.Values{"targetSourceSha": {target}}, &response)
	if err != nil {
		return err
	}
	result := response.Assessment
	if result.SourceSHA != target || result.Gateways == nil || result.PayloadHash == "" {
		return fmt.Errorf("fleet controller returned no assessment for %s", target)
	}
	if i.json {
		return i.printJSON(raw)
	}
	ids := make([]string, 0, len(result.Gateways))
	for id := range result.Gateways {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	rows := make([][]string, 0, len(ids))
	for _, id := range ids {
		gateway := result.Gateways[id]
		rows = append(rows, []string{i.style.bold(id), i.style.state(gateway.State), gateway.Action, gateway.Reason})
	}
	i.line("Gateway target " + target)
	i.table([]string{"gateway", "state", "action", "reason"}, rows, "no gateways")
	return nil
}

func releaseStatus(i *invocation) error {
	if i.has("sha") {
		return targetReleaseStatus(i)
	}
	var response struct {
		Summary struct {
			Status    string   `json:"status"`
			Converged int      `json:"converged"`
			Serving   int      `json:"serving"`
			Blockers  []string `json:"blockers"`
		} `json:"summary"`
		Gateways []struct {
			GatewayID string `json:"gatewayId"`
			Desired   *int   `json:"desiredRelease"`
			Live      *int   `json:"liveRelease"`
			Runtime   *int   `json:"runtimeRelease"`
			Status    string `json:"observation"`
		} `json:"gateways"`
	}
	raw, err := i.read(admin.Path("release-status"), nil, &response)
	if err != nil {
		return err
	}
	if i.json {
		return i.printJSON(raw)
	}
	i.line(fmt.Sprintf("%s: %d of %d serving gateways converged", i.style.dot(response.Summary.Status), response.Summary.Converged, response.Summary.Serving))
	if len(response.Summary.Blockers) > 0 {
		i.warn("outstanding: " + strings.Join(response.Summary.Blockers, "; "))
	}
	rows := make([][]string, 0, len(response.Gateways))
	for _, gateway := range response.Gateways {
		rows = append(rows, []string{i.style.bold(gateway.GatewayID), release(gateway.Desired), release(gateway.Live), release(gateway.Runtime), i.style.state(gateway.Status)})
	}
	i.table([]string{"gateway", "desired", "live", "runtime", "status"}, rows, "no gateways")
	return nil
}

func release(value *int) string {
	if value == nil {
		return "-"
	}
	return strconv.Itoa(*value)
}

// historyLimit is how long logs --no-follow waits for the Admin API to read
// the history before it stops.
const historyLimit = 2 * time.Minute

func logs(i *invocation) error {
	query := url.Values{}
	for _, name := range []string{"level", "service", "user", "migration", "gateway", "since"} {
		if i.has(name) {
			query.Set(name, i.value(name))
		}
	}
	ctx, limit := i.ctx, time.Duration(0)
	if i.has("no-follow") {
		query.Set("follow", "false")
		limit = i.runtime.historyLimit
		if limit == 0 {
			limit = historyLimit
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	err := i.admin.Stream(ctx, admin.Request{Method: http.MethodGet, Path: admin.Path("logs"), Query: query}, func(line []byte) error {
		i.logLine(line)
		return nil
	})
	if errors.Is(err, context.DeadlineExceeded) && i.ctx.Err() == nil {
		return advise(fmt.Errorf("stopped after %s: the Admin API had not finished reading the history, so older entries may not have been read", limit), "shorten --since or add a filter such as --gateway, --service or --level")
	}
	return err
}

type logEntry struct {
	Timestamp string `json:"timestamp"`
	Severity  string `json:"severity"`
	Service   string `json:"service"`
	Message   string `json:"message"`
	Details   struct {
		Truncated bool `json:"truncated"`
	} `json:"details"`
}

// logLine prints one line of the log stream. The Admin API marks a history it
// did not read to the end with a truncated entry; that becomes a warning.
func (i *invocation) logLine(line []byte) {
	var entry logEntry
	parsed := json.Unmarshal(line, &entry) == nil
	if parsed && entry.Details.Truncated {
		i.notice("older entries in this window were not read; shorten --since or add a filter")
	}
	switch {
	case i.json:
		i.raw(string(line))
	case !parsed:
		i.line(string(line))
	case !entry.Details.Truncated:
		i.line(fmt.Sprintf("%s %s %s %s", i.style.dim(entry.Timestamp), i.style.toned(toneOf(entry.Severity), entry.Severity), i.style.cyan(entry.Service), entry.Message))
	}
}
