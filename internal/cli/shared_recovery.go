package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/octogee-ai/octogee-fleet/internal/admin"
)

var recoveryOperationID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,256}$")

func gatewayRecoverSource(i *invocation) error {
	id := i.args[0]
	sha, pair, prior := i.value("sha"), i.value("paired-source-sha"), i.value("supersede-recovery")
	if !gatewayIDPattern.MatchString(id) || !fullSHAPattern.MatchString(sha) {
		return errors.New("expected a gateway ID and full lowercase --sha")
	}
	body := map[string]any{"sourceSha": sha}
	if i.has("paired-source-sha") {
		if !fullSHAPattern.MatchString(pair) || pair == sha {
			return errors.New("--paired-source-sha must be a distinct full lowercase SHA")
		}
		body["pairedSourceSha"] = pair
	}
	if i.has("supersede-recovery") {
		if !recoveryOperationID.MatchString(prior) {
			return errors.New("expected a failed operation ID for --supersede-recovery")
		}
		body["supersedeRecoveryId"] = prior
	}
	if !i.has("offline") {
		g, err := i.gateway(id)
		if err != nil {
			return recoveryError(err)
		}
		if g.GatewayClass != "shared" {
			return errors.New("source recovery requires a Shared gateway")
		}
	}
	return i.sharedRecovery(post(admin.Path("gateways", id, "recover-source"), body))
}

func opsRetrySharedRebuild(i *invocation) error {
	id, reason := i.args[0], strings.TrimSpace(i.value("reason"))
	if !recoveryOperationID.MatchString(id) || reason == "" {
		return errors.New("expected an operation ID and a nonempty --reason")
	}
	if !i.has("offline") {
		var result struct{ Operation struct{ ID, Status string } }
		if err := i.admin.Get(i.ctx, admin.Path("operations", id), nil, &result); err != nil {
			return recoveryError(err)
		}
		if result.Operation.ID != id || result.Operation.Status != "failed" {
			return errors.New("a Shared retry requires a failed operation")
		}
	}
	return i.sharedRecovery(post(admin.Path("operations", id, "retry-shared-rebuild"), map[string]any{"reason": reason}))
}

func opsRetargetSharedRebuild(i *invocation) error {
	id, to, reason := i.args[0], i.value("to"), strings.TrimSpace(i.value("reason"))
	if !recoveryOperationID.MatchString(id) || !strings.HasPrefix(to, "shared-") || !gatewayIDPattern.MatchString(to) || reason == "" {
		return errors.New("expected an operation ID, a Shared gateway for --to and a nonempty --reason")
	}
	replay := i.has("apply") && i.has("idempotency-key")
	if !i.has("offline") && !replay {
		var result struct {
			Operation struct {
				ID, Status string
				StallPark  *struct{ ParkedAt, ResumedAt int64 }
			}
		}
		if err := i.admin.Get(i.ctx, admin.Path("operations", id), nil, &result); err != nil {
			return recoveryError(err)
		}
		park := result.Operation.StallPark
		if result.Operation.ID != id || park == nil || park.ParkedAt <= 0 || park.ResumedAt != 0 {
			return errors.New("a Shared retarget requires a parked operation")
		}
	}
	return i.sharedRecovery(post(admin.Path("operations", id, "retarget-shared-rebuild"), map[string]any{"toGatewayId": to, "reason": reason}))
}

// The Fleet response includes tenant identifiers, database schemas and audit
// details. Never print the request, raw plans or server error text here.
func recoveryError(err error) error {
	var response *admin.HTTPError
	if errors.As(err, &response) {
		return fmt.Errorf("Shared recovery request failed (HTTP %d)", response.Status)
	}
	return errors.New("Shared recovery request failed. Check the operations journal before retrying")
}

type checkpointCounts struct {
	Ready              bool `json:"ready"`
	Mounted            int  `json:"mounted"`
	Assignments        int  `json:"assignments"`
	Stores             int  `json:"stores"`
	Workspaces         int  `json:"workspaces"`
	WorkspaceFailed    int  `json:"workspaceFailed"`
	Schedules          int  `json:"schedules"`
	ScheduleFailed     int  `json:"scheduleFailed"`
	RetirementReceipts int  `json:"retirementReceipts"`
}

type recoveryPlan struct {
	PreActionStatus struct{ SourceRollback string }
	Mutation        struct {
		Kind, GatewayID, OperationID, RetryOperationID string
		OldTargetGatewayID, ToGatewayID                string
		SourceRecovery                                 *struct {
			SourceSha                        string
			SchedulerStateRecovery           bool
			Assignments, PostgresAgentStores []struct{}
			CheckpointProof                  *checkpointCounts
			PairedRelease                    struct{ SourceSha string }
			Supersede                        struct{ OperationID string }
		}
	}
}

func (i *invocation) sharedRecovery(request admin.Request) error {
	if i.has("offline") {
		if i.json {
			return i.printJSON(map[string]bool{"dryRun": true, "checked": false})
		}
		i.line("offline dry run, unchecked, nothing sent")
		return nil
	}
	if i.has("apply") {
		request.IdempotencyKey = i.value("idempotency-key")
	} else {
		if !i.admin.Supports(admin.DryRun) {
			return errors.New("the Admin API did not advertise dry runs. No recovery request was sent")
		}
		request = request.AsDryRun()
	}
	data, err := i.admin.Send(i.ctx, request)
	if err != nil {
		return recoveryError(err)
	}
	var answer struct {
		DryRun                                              bool
		Plans                                               []recoveryPlan
		GatewayID, SourceSha, OperationID, RetryOperationID string
		ToGatewayID                                         string
	}
	invalid := errors.New("unexpected recovery response. Check the operations journal before retrying")
	if json.Unmarshal(data, &answer) != nil {
		return invalid
	}
	source, retarget := i.has("sha"), i.has("to")
	if i.has("apply") {
		id := answer.OperationID
		if answer.DryRun {
			return invalid
		}
		if source {
			if answer.GatewayID != i.args[0] || answer.SourceSha != i.value("sha") {
				return invalid
			}
		} else if retarget {
			if answer.OperationID != i.args[0] || answer.ToGatewayID != i.value("to") {
				return invalid
			}
		} else {
			if answer.OperationID != i.args[0] || answer.RetryOperationID == i.args[0] {
				return invalid
			}
			id = answer.RetryOperationID
		}
		if !recoveryOperationID.MatchString(id) {
			return invalid
		}
		if i.json {
			return i.printJSON(map[string]any{"dryRun": false, "operationId": id, "status": "accepted"})
		}
		i.ok("Shared recovery request accepted")
		i.next(i.command("ops inspect " + id))
		return nil
	}
	if !answer.DryRun || len(answer.Plans) != 1 {
		return invalid
	}
	plan := answer.Plans[0]
	m := plan.Mutation
	summary := map[string]any{"dryRun": true, "checked": true, "plans": 1}
	text := "dry run, source rollback complete, retry verified"
	if source {
		s := m.SourceRecovery
		if m.GatewayID != i.args[0] || s == nil || !s.SchedulerStateRecovery || s.SourceSha != i.value("sha") ||
			s.PairedRelease.SourceSha != i.value("paired-source-sha") || s.Supersede.OperationID != i.value("supersede-recovery") {
			return invalid
		}
		summary["paired"], summary["superseding"] = i.has("paired-source-sha"), i.has("supersede-recovery")
		if p := s.CheckpointProof; p != nil {
			if p.Ready && (p.Assignments <= 0 || p.Stores <= 0 || p.Mounted != p.Assignments || p.Workspaces != p.Assignments || p.Schedules != p.Assignments || p.WorkspaceFailed != 0 || p.ScheduleFailed != 0 || p.RetirementReceipts < 0 || p.RetirementReceipts > p.Assignments) {
				return invalid
			}
			summary["checkpointProof"] = p
			text = fmt.Sprintf("dry run, ready=%t, mounted=%d, assignments=%d, stores=%d, workspaces=%d, workspace failed=%d, schedules=%d, schedule failed=%d, retirement receipts=%d", p.Ready, p.Mounted, p.Assignments, p.Stores, p.Workspaces, p.WorkspaceFailed, p.Schedules, p.ScheduleFailed, p.RetirementReceipts)
			if !p.Ready {
				if i.json {
					if err := i.printJSON(summary); err != nil {
						return err
					}
				} else {
					i.banner(text)
				}
				return errors.New("Shared checkpoint coverage incomplete")
			}
		} else {
			if len(s.Assignments) == 0 || len(s.PostgresAgentStores) == 0 {
				return invalid
			}
			summary["assignments"], summary["stores"] = len(s.Assignments), len(s.PostgresAgentStores)
			text = fmt.Sprintf("dry run, %d assignments, %d agent stores", len(s.Assignments), len(s.PostgresAgentStores))
		}
		text += ". Applying briefly interrupts all tenants on the source"
	} else if retarget {
		if m.Kind != "retarget-shared-rebuild" || m.OperationID != i.args[0] || m.ToGatewayID != i.value("to") ||
			!gatewayIDPattern.MatchString(m.OldTargetGatewayID) || m.OldTargetGatewayID == m.ToGatewayID {
			return invalid
		}
		summary["oldTargetGatewayId"], summary["toGatewayId"] = m.OldTargetGatewayID, m.ToGatewayID
		text = fmt.Sprintf("dry run, parked move verified, target %s would be replaced by %s", m.OldTargetGatewayID, m.ToGatewayID)
	} else {
		if plan.PreActionStatus.SourceRollback != "complete" || m.Kind != "retry-rolled-back-shared-rebuild" ||
			m.OperationID != i.args[0] || m.RetryOperationID == i.args[0] || !recoveryOperationID.MatchString(m.RetryOperationID) {
			return invalid
		}
		summary["sourceRollback"] = "complete"
	}
	if i.json {
		return i.printJSON(summary)
	}
	i.banner(text)
	return nil
}
