package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/e6qu/zzira/internal/adf"
	"github.com/e6qu/zzira/internal/models"
)

// ---- shared tx helpers ----

func nextSeq(ctx context.Context, tx pgx.Tx, workspaceID string) (int64, error) {
	var seq int64
	err := tx.QueryRow(ctx, `UPDATE workspaces SET seq = seq + 1 WHERE id=$1 RETURNING seq`, workspaceID).Scan(&seq)
	return seq, err
}

type automationRuleKey struct{}

// WithAutomationRule marks the changes made under ctx as an automation rule's
// actions, so the action log records the rule that caused them.
func WithAutomationRule(ctx context.Context, ruleUUID string) context.Context {
	return context.WithValue(ctx, automationRuleKey{}, ruleUUID)
}

type actionTimeKey struct{}

// WithActionTime records what a write did at the given time rather than now.
// Building a site with years of history behind it is the reason this exists:
// the alternative is to write everything at today's date and rewrite the log
// afterwards, which cannot be done while several writes are in flight. It is
// internal to the server -- nothing a request carries reaches it.
func WithActionTime(ctx context.Context, at time.Time) context.Context {
	return context.WithValue(ctx, actionTimeKey{}, at)
}

// ActionTimeOr is when a write is happening: the time the context carries, or
// the given fallback. Clocks a write starts or stops -- an SLA among them --
// read it, so a site built with history behind it puts them where the history
// says rather than where the wall clock is.
func ActionTimeOr(ctx context.Context, fallback time.Time) time.Time {
	if at := actionTimeFrom(ctx); at != nil {
		return *at
	}
	return fallback
}

func actionTimeFrom(ctx context.Context) *time.Time {
	if at, ok := ctx.Value(actionTimeKey{}).(time.Time); ok && !at.IsZero() {
		return &at
	}
	return nil
}

func automationRuleFrom(ctx context.Context) *string {
	if uuid, ok := ctx.Value(automationRuleKey{}).(string); ok && uuid != "" {
		return &uuid
	}
	return nil
}

func appendAction(ctx context.Context, tx pgx.Tx, a *models.Action) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO actions (workspace_id, seq, entity_type, entity_id, op, schema_v, payload, actor_id, automation_rule_uuid, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,COALESCE($10,now()))`,
		a.WorkspaceID, a.Seq, a.EntityType, a.EntityID, a.Op, a.SchemaV, a.Payload, a.ActorID, automationRuleFrom(ctx), actionTimeFrom(ctx))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `SELECT pg_notify('zzira_actions', $1 || '|' || $2)`, a.WorkspaceID, fmt.Sprintf("%d", a.Seq))
	return err
}

// ErrIssueConcurrentUpdate refuses a write computed from a work item that
// somebody else changed in the meantime. Jira publishes the same refusal on
// editing and transitioning a work item, where the update it was given no
// longer applies to the work item as it now stands.
var ErrIssueConcurrentUpdate = errors.New("the work item was updated by somebody else")

// ---- Issue update / delete (V1) ----

type IssueUpdate struct {
	VersionOperations   map[string][]map[string]json.RawMessage
	ExpectedUpdatedSeq  *int64
	Summary             *string
	Description         json.RawMessage // non-nil = replace
	PriorityID          *string         // "" = clear, nil = unchanged
	ReporterID          *string         // "" = clear, nil = unchanged
	AssigneeID          *string         // "" = unassign, nil = unchanged
	ParentID            *string         // "" = clear, nil = unchanged
	StatusID            *string         // transitions only; "" invalid
	BoardPosition       *BoardPosition  // board commands only; nil leaves rank unchanged
	ResolutionID        *string         // "" = clear, nil = leave to the status
	SecurityLevelID     *string         // "" = public, nil = unchanged
	Labels              *[]string       // empty = clear, nil = unchanged
	DueDate             *string         // yyyy-MM-dd; "" = clear, nil = unchanged
	Fields              map[string]json.RawMessage
	TriggeredWebhookIDs []string
	// TriggeredAgents are agent runs the transition's post functions request.
	TriggeredAgents   []models.WorkflowAgentTrigger
	SuppressChangelog bool
	SuppressEvents    bool
	TaskID            string
	// OriginalEstimate and RemainingEstimate change a work item's estimates in
	// seconds; nil leaves one unchanged and ClearEstimate marks a value to clear.
	OriginalEstimate  *int64
	RemainingEstimate *int64
}

// dueDateChange is Jira's changelog item for a due date: the day as the value
// and as a timestamp in its text.
func dueDateChange(from, to string) models.ChangeItem {
	text := func(day string) string {
		if day == "" {
			return ""
		}
		return day + " 00:00:00.0"
	}
	return models.ChangeItem{Field: "duedate", FieldType: "jira", From: from, FromString: text(from), To: to, ToString: text(to)}
}

// ClearEstimate is the estimate value that removes an estimate.
const ClearEstimate int64 = -1

// estimateChange is Jira's changelog item for a time estimate, carrying the
// seconds as both the value and its text.
func estimateChange(field string, from, to *int64) models.ChangeItem {
	text := func(seconds *int64) string {
		if seconds == nil {
			return ""
		}
		return strconv.FormatInt(*seconds, 10)
	}
	return models.ChangeItem{Field: field, FieldType: "jira", From: text(from), FromString: text(from), To: text(to), ToString: text(to)}
}

func diffItem(field, from, fromString, to, toString string) models.ChangeItem {
	return models.ChangeItem{Field: field, FieldType: "std", From: from, FromString: fromString, To: to, ToString: toString}
}

func (s *Store) UpdateIssue(ctx context.Context, actorID, workspaceID, issueID string, up IssueUpdate) (*models.Issue, *models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	projectID, err := lockIssueProject(ctx, tx, workspaceID, issueID)
	if err != nil {
		return nil, nil, err
	}
	current, err := scanIssue(tx.QueryRow(ctx, issueJoin+`WHERE i.workspace_id=$1 AND i.id=$2 FOR UPDATE OF i`, workspaceID, issueID))
	if err != nil {
		return nil, nil, err
	}
	// The update was computed from the work item as the caller read it. If it
	// has moved since, applying the update would overwrite the change nobody
	// involved has seen, so the write is refused instead.
	if up.ExpectedUpdatedSeq != nil && current.UpdatedSeq != *up.ExpectedUpdatedSeq {
		return nil, nil, ErrIssueConcurrentUpdate
	}
	for _, agent := range up.TriggeredAgents {
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM memberships m JOIN users u ON u.id=m.user_id WHERE m.workspace_id=$1 AND m.user_id=$2 AND u.active AND u.id LIKE 'app!_%' ESCAPE '!')`, workspaceID, agent.AgentID).Scan(&active); err != nil {
			return nil, nil, err
		}
		if !active {
			return nil, nil, fmt.Errorf("workflow agent %q is not an active agent account", agent.AgentID)
		}
	}
	for _, webhookID := range up.TriggeredWebhookIDs {
		var lockedID string
		if err := tx.QueryRow(ctx, `SELECT id FROM webhooks WHERE id=$1 AND workspace_id=$2 AND active FOR KEY SHARE`, webhookID, workspaceID).Scan(&lockedID); err != nil {
			if err == pgx.ErrNoRows {
				return nil, nil, fmt.Errorf("workflow webhook %q is not an active registration", webhookID)
			}
			return nil, nil, err
		}
	}
	if len(up.VersionOperations) > 0 {
		up.Fields, err = applyVersionOperations(ctx, tx, projectID, current.Fields, up.Fields, up.VersionOperations)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := normalizeVersionFields(ctx, tx, projectID, up.Fields); err != nil {
		return nil, nil, err
	}
	if err := normalizeComponentFields(ctx, tx, projectID, up.Fields); err != nil {
		return nil, nil, err
	}
	diff := map[string]models.ChangeItem{}

	sets := []string{}
	args := []any{}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }

	if up.Summary != nil && *up.Summary != current.Summary {
		diff["summary"] = diffItem("summary", "", current.Summary, "", *up.Summary)
		sets = append(sets, "summary = "+arg(*up.Summary))
	}
	if up.Description != nil && !adf.Equal(up.Description, current.Description) {
		diff["description"] = diffItem("description", "", adf.PlainText(current.Description), "", adf.PlainText(up.Description))
		sets = append(sets, "description = "+arg(string(up.Description))+"::jsonb")
	}
	if up.SecurityLevelID != nil && *up.SecurityLevelID != current.SecurityLevelID {
		diff["security"] = diffItem("security", current.SecurityLevelID, securityDisplayName(ctx, tx, current.ProjectID, current.SecurityLevelID), *up.SecurityLevelID, securityDisplayName(ctx, tx, current.ProjectID, *up.SecurityLevelID))
		sets = append(sets, "security_level_id = "+arg(nilIfEmpty(*up.SecurityLevelID)))
	}
	if up.Labels != nil && !slices.Equal(*up.Labels, current.Labels) {
		diff["labels"] = diffItem("labels", "", strings.Join(current.Labels, ", "), "", strings.Join(*up.Labels, ", "))
		sets = append(sets, "labels = "+arg(*up.Labels))
	}
	if up.DueDate != nil && *up.DueDate != current.DueDate {
		diff["duedate"] = dueDateChange(current.DueDate, *up.DueDate)
		sets = append(sets, "due_date = "+arg(nilIfEmpty(*up.DueDate))+"::date")
	}
	if up.Fields != nil {
		if value, provided := up.Fields["environment"]; provided && !adf.Equal(value, current.Fields["environment"]) {
			diff["environment"] = diffItem("environment", "", adf.PlainText(current.Fields["environment"]), "", adf.PlainText(value))
		}
		for _, field := range []string{"fixVersions", "versions", "components"} {
			if value, ok := up.Fields[field]; ok && string(value) != string(current.Fields[field]) {
				diff[field] = versionChange(field, current.Fields[field], value)
			}
		}
		for field, value := range up.Fields {
			if !strings.HasPrefix(field, "customfield_") || jsonValuesEqual(value, current.Fields[field]) {
				continue
			}
			item, err := customFieldChange(ctx, tx, field, current.Fields[field], value)
			if err != nil {
				return nil, nil, err
			}
			diff[field] = item
		}
		merged, err := mergeFields(current.Fields, up.Fields)
		if err != nil {
			return nil, nil, err
		}
		fieldsJSON, err := json.Marshal(merged)
		if err != nil {
			return nil, nil, err
		}
		currentFieldsJSON, err := json.Marshal(current.Fields)
		if err != nil {
			return nil, nil, err
		}
		if !bytes.Equal(fieldsJSON, currentFieldsJSON) {
			sets = append(sets, "fields = "+arg(fieldsJSON)+"::jsonb")
		}
	}
	if up.StatusID != nil && *up.StatusID != current.Status.ID {
		var newName, newCategory string
		if err := tx.QueryRow(ctx, `SELECT name, category FROM statuses WHERE id=$1 AND (workspace_id IS NULL OR workspace_id=$2) AND (project_id IS NULL OR project_id=$3)`, *up.StatusID, current.WorkspaceID, current.ProjectID).Scan(&newName, &newCategory); err != nil {
			return nil, nil, fmt.Errorf("unknown status %q", *up.StatusID)
		}
		diff["status"] = diffItem("status", current.Status.ID, current.Status.Name, *up.StatusID, newName)
		// The date of the category change is the database's to keep, so
		// every path that moves a status agrees (migration 252).
		sets = append(sets, "status_id = "+arg(*up.StatusID))
		// An issue is resolved when it reaches a done status and unresolved when
		// it leaves one, which is what Jira's default workflows do; the site's
		// default resolution records how it was finished.
		switch {
		// An explicit resolution, from a transition screen or an edit, decides
		// for itself.
		case up.ResolutionID != nil:
		case newCategory == "done" && current.Resolution == nil:
			var resolutionID, resolutionName string
			err := tx.QueryRow(ctx, `SELECT r.id, COALESCE(o.name, r.name) FROM workspace_issue_defaults d
				JOIN resolutions r ON r.id = d.default_resolution_id
				LEFT JOIN issue_metadata_overrides o ON o.workspace_id = d.workspace_id AND o.entity_type = 'resolution' AND o.entity_id = r.id
				WHERE d.workspace_id = $1 AND NOT COALESCE(o.deleted, FALSE)`, current.WorkspaceID).Scan(&resolutionID, &resolutionName)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, nil, err
			}
			if resolutionID != "" {
				diff["resolution"] = diffItem("resolution", "", "", resolutionID, resolutionName)
				sets = append(sets, "resolution_id = "+arg(resolutionID), "resolved_at = now()")
			}
		case newCategory != "done" && current.Resolution != nil:
			diff["resolution"] = diffItem("resolution", current.Resolution.ID, current.Resolution.Name, "", "")
			sets = append(sets, "resolution_id = NULL", "resolved_at = NULL")
		}
	}
	if up.ResolutionID != nil {
		newID := *up.ResolutionID
		oldID, oldName := "", ""
		if current.Resolution != nil {
			oldID, oldName = current.Resolution.ID, current.Resolution.Name
		}
		if newID != oldID {
			newName := ""
			if newID != "" {
				if err := tx.QueryRow(ctx, `SELECT COALESCE(o.name,r.name) FROM resolutions r
					LEFT JOIN issue_metadata_overrides o ON o.workspace_id=$2 AND o.entity_type='resolution' AND o.entity_id=r.id
					WHERE r.id=$1 AND (r.workspace_id IS NULL OR r.workspace_id=$2) AND NOT COALESCE(o.deleted,FALSE)`,
					newID, current.WorkspaceID).Scan(&newName); err != nil {
					return nil, nil, fmt.Errorf("unknown resolution %q", newID)
				}
			}
			diff["resolution"] = diffItem("resolution", oldID, oldName, newID, newName)
			if newID == "" {
				sets = append(sets, "resolution_id = NULL", "resolved_at = NULL")
			} else {
				sets = append(sets, "resolution_id = "+arg(newID), "resolved_at = COALESCE(resolved_at, now())")
			}
		}
	}
	if up.PriorityID != nil {
		newID := *up.PriorityID
		if newID != currentPriorityID(current) {
			newName := ""
			if newID != "" {
				if err := tx.QueryRow(ctx, `SELECT name FROM priorities WHERE id=$1`, newID).Scan(&newName); err != nil {
					return nil, nil, fmt.Errorf("unknown priority %q", newID)
				}
			}
			oldID, oldName := "", ""
			if current.Priority != nil {
				oldID, oldName = current.Priority.ID, current.Priority.Name
			}
			diff["priority"] = diffItem("priority", oldID, oldName, newID, newName)
			sets = append(sets, "priority_id = "+arg(nilIfEmpty(newID)))
		}
	}
	if up.AssigneeID != nil {
		newID := *up.AssigneeID
		if newID != currentUserID(current.Assignee) {
			newName := ""
			if newID != "" {
				if err := tx.QueryRow(ctx, `SELECT display_name FROM users WHERE id=$1`, newID).Scan(&newName); err != nil {
					return nil, nil, fmt.Errorf("unknown assignee %q", newID)
				}
			}
			oldID, oldName := "", ""
			if current.Assignee != nil {
				oldID, oldName = current.Assignee.ID, current.Assignee.DisplayName
			}
			diff["assignee"] = diffItem("assignee", oldID, oldName, newID, newName)
			sets = append(sets, "assignee_id = "+arg(nilIfEmpty(newID)))
		}
	}
	if up.ReporterID != nil && *up.ReporterID != currentUserID(current.Reporter) {
		newID, newName := *up.ReporterID, ""
		if newID != "" {
			if err := tx.QueryRow(ctx, `SELECT u.display_name FROM memberships m JOIN users u ON u.id=m.user_id
 WHERE m.workspace_id=$1 AND u.id=$2 AND u.active
 AND EXISTS(SELECT 1 FROM sites si JOIN directories d ON d.organization_id=si.organization_id JOIN directory_users du ON du.directory_id=d.id AND du.user_id=u.id WHERE si.workspace_id=m.workspace_id AND d.active AND du.active)`, workspaceID, newID).Scan(&newName); err != nil {
				return nil, nil, fmt.Errorf("reporter is not an active workspace member")
			}
		}
		oldName := ""
		if current.Reporter != nil {
			oldName = current.Reporter.DisplayName
		}
		diff["reporter"] = diffItem("reporter", currentUserID(current.Reporter), oldName, newID, newName)
		sets = append(sets, "reporter_id = "+arg(nilIfEmpty(newID)))
	}
	if up.ParentID != nil {
		newID := *up.ParentID
		oldID, oldKey := "", ""
		if current.Parent != nil {
			oldID, oldKey = current.Parent.ID, current.Parent.Key
		}
		if newID != oldID {
			newKey := ""
			if newID != "" {
				// Sub-task parents share the project; an epic may be in any project.
				if err := tx.QueryRow(ctx, `SELECT parent.key FROM issues parent JOIN issue_types parent_type ON parent_type.id=parent.issuetype_id
					WHERE parent.id=$1 AND parent.workspace_id=$2 AND (parent.project_id=$3 OR parent_type.hierarchy_level=1)`, newID, workspaceID, current.ProjectID).Scan(&newKey); err != nil {
					return nil, nil, fmt.Errorf("unknown parent %q", newID)
				}
			}
			diff["parent"] = diffItem("parent", oldID, oldKey, newID, newKey)
			sets = append(sets, "parent_id = "+arg(nilIfEmpty(newID)))
		}
	}

	estimate := func(field, column string, change *int64, current *int64) {
		if change == nil {
			return
		}
		var next *int64
		if *change != ClearEstimate {
			next = change
		}
		if (next == nil) == (current == nil) && (next == nil || *next == *current) {
			return
		}
		diff[field] = estimateChange(field, current, next)
		sets = append(sets, column+" = "+arg(next))
	}
	estimate("timeoriginalestimate", "original_estimate_seconds", up.OriginalEstimate, current.OriginalEstimateSeconds)
	estimate("timeestimate", "remaining_estimate_seconds", up.RemainingEstimate, current.RemainingEstimateSeconds)

	rankOnly := false
	if up.BoardPosition != nil {
		rank, err := issuePositionRank(ctx, tx, actorID, current, *up.BoardPosition)
		if err != nil {
			return nil, nil, err
		}
		if rank != current.Rank {
			rankOnly = len(sets) == 0
			sets = append(sets, "rank = "+arg(rank))
		}
	}
	if len(sets) == 0 && len(up.TriggeredWebhookIDs) == 0 && len(up.TriggeredAgents) == 0 {
		return current, nil, nil // nothing to do: no action
	}

	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	if !rankOnly {
		sets = append(sets, "updated_seq = "+arg(seq), "updated_at = now()")
	}
	whereID := arg(issueID)
	whereWS := arg(workspaceID)
	if _, err := tx.Exec(ctx, `UPDATE issues SET `+joinSets(sets)+` WHERE id=`+whereID+` AND workspace_id=`+whereWS,
		args...); err != nil {
		return nil, nil, err
	}

	updated, err := scanIssue(tx.QueryRow(ctx, issueJoin+`WHERE i.workspace_id=$1 AND i.id=$2`, workspaceID, issueID))
	if err != nil {
		return nil, nil, err
	}
	payload, err := json.Marshal(models.IssueUpdatePayload{Diff: diff, Issue: *updated, TriggeredWebhookIDs: up.TriggeredWebhookIDs, SuppressChangelog: up.SuppressChangelog, SuppressEvents: up.SuppressEvents})
	if err != nil {
		return nil, nil, err
	}
	for _, agent := range up.TriggeredAgents {
		if _, err := tx.Exec(ctx, `INSERT INTO workflow_agent_runs(workspace_id,issue_id,action_seq,agent_id,prompt,requested_by) VALUES($1,$2,$3,$4,$5,NULLIF($6,''))`, workspaceID, issueID, seq, agent.AgentID, agent.Prompt, actorID); err != nil {
			return nil, nil, err
		}
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityIssue, EntityID: issueID,
		Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, nil, err
	}
	// Reporter-based browse and security grants are evaluated against the new
	// row. Revoke the former reporter's replica in the same transaction.
	if _, changed := diff["reporter"]; changed && current.Reporter != nil {
		oldReporter := current.Reporter.ID
		var visible bool
		if err := tx.QueryRow(ctx, `SELECT jira_has_project_permission($1,$2,$3,$4,'BROWSE_PROJECTS') AND (COALESCE($5,'')='' OR jira_issue_security_visible($1,$2,$4,$3,$5))`, workspaceID, updated.ProjectID, oldReporter, issueID, updated.SecurityLevelID).Scan(&visible); err != nil {
			return nil, nil, err
		}
		if !visible {
			revokeSeq, err := nextSeq(ctx, tx, workspaceID)
			if err != nil {
				return nil, nil, err
			}
			payload, err := json.Marshal(models.TombstonePayload{IssueID: issueID, UserID: oldReporter, Reason: "reporter changed"})
			if err != nil {
				return nil, nil, err
			}
			if err = appendAction(ctx, tx, &models.Action{WorkspaceID: workspaceID, Seq: revokeSeq, EntityType: models.EntityTombstone, EntityID: issueID, Op: models.OpDelete, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID}); err != nil {
				return nil, nil, err
			}
		}
	}
	if up.TaskID != "" {
		result, _ := json.Marshal(map[string]any{"jiraId": updated.JiraID, "key": updated.Key})
		if _, err := tx.Exec(ctx, `INSERT INTO bulk_issue_task_items(task_id,issue_id,result) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, up.TaskID, issueID, result); err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return updated, action, nil
}

func (s *Store) DeleteIssue(ctx context.Context, actorID, workspaceID, issueID, reason string) (*models.Action, []string, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var projectID, issueKey, issueSummary string
	var securityLevelID *string
	if err := tx.QueryRow(ctx,
		`SELECT project_id, key, summary, security_level_id FROM issues WHERE id=$1 AND workspace_id=$2 FOR UPDATE`,
		issueID, workspaceID).Scan(&projectID, &issueKey, &issueSummary, &securityLevelID); err != nil {
		return nil, nil, err
	}
	rows, err := tx.Query(ctx, `SELECT blob_ref FROM attachments WHERE issue_id=$1 ORDER BY id`, issueID)
	if err != nil {
		return nil, nil, err
	}
	var blobRefs []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			rows.Close()
			return nil, nil, err
		}
		blobRefs = append(blobRefs, ref)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	for _, ref := range blobRefs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO attachment_blob_deletions(blob_ref,workspace_id,issue_id)
			VALUES($1,$2,$3) ON CONFLICT (blob_ref) DO NOTHING`, ref, workspaceID, issueID); err != nil {
			return nil, nil, err
		}
	}
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	payload, err := json.Marshal(models.DeletePayload{
		Reason: reason, Key: issueKey, Summary: issueSummary, ProjectID: projectID,
	})
	if err != nil {
		return nil, nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityIssue, EntityID: issueID,
		Op: models.OpDelete, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	// The Issue deleted event resolves its recipients while the work item,
	// its watchers and its security level still exist.
	if err := deliverIssueNotificationTx(ctx, tx, workspaceID, actorID, issueID, seq, 8, "issue_deleted", "deleted "+issueKey); err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deleted_issue_visibility (workspace_id, issue_id, project_id, security_level_id)
		VALUES ($1,$2,$3,$4)
		ON CONFLICT (workspace_id, issue_id) DO UPDATE
		SET project_id=EXCLUDED.project_id, security_level_id=EXCLUDED.security_level_id`,
		workspaceID, issueID, projectID, securityLevelID); err != nil {
		return nil, nil, err
	}
	// Deleting an epic keeps its issues; they lose their parent.
	if err := unlinkEpicChildren(ctx, tx, actorID, workspaceID, issueID); err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM issues WHERE id=$1 AND workspace_id=$2`, issueID, workspaceID); err != nil {
		return nil, nil, err
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return action, blobRefs, nil
}

// IssueDeletedByBulkTask lets a recovered bulk worker reconstruct a successful
// per-item result after the issue row has already been removed. The delete
// action and issue deletion commit together, so this is an exact idempotency
// marker rather than a best-effort inference.
func (s *Store) IssueDeletedByBulkTask(ctx context.Context, workspaceID, actorID, issueID, taskID string) (bool, error) {
	var deleted bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM actions
		WHERE workspace_id=$1 AND actor_id=$2 AND entity_type=$3 AND entity_id=$4
		  AND op=$5 AND payload->>'reason'=$6
	)`, workspaceID, actorID, models.EntityIssue, issueID, models.OpDelete, "bulk delete task "+taskID).Scan(&deleted)
	return deleted, err
}

// ---- Comments (V1) ----

const commentJoin = `
SELECT c.id, c.issue_id, c.author_id, COALESCE(u.display_name,''), c.body,
       to_char(c.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
       c.jira_id, c.workspace_id,
       to_char(c.updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
       COALESCE(c.update_author_id, c.author_id), COALESCE(uu.display_name, u.display_name, ''),
       COALESCE(c.visibility_type,''), COALESCE(c.visibility_value,'')
FROM comments c LEFT JOIN users u ON u.id = c.author_id LEFT JOIN users uu ON uu.id = c.update_author_id
`

func scanComment(row pgx.Row) (*models.Comment, error) {
	c := &models.Comment{}
	err := row.Scan(&c.ID, &c.IssueID, &c.AuthorID, &c.AuthorName, &c.Body, &c.Created,
		&c.JiraID, &c.WorkspaceID, &c.Updated, &c.UpdateAuthorID, &c.UpdateAuthorName, &c.VisibilityType, &c.VisibilityValue)
	return c, err
}

func (s *Store) CreateComment(ctx context.Context, actorID, workspaceID, issueID string, body json.RawMessage) (*models.Comment, *models.Action, error) {
	return s.CreateCommentWithVisibility(ctx, actorID, workspaceID, issueID, body, CommentVisibility{})
}

// CreateCommentWithVisibility adds a comment, restricted to a group or project
// role when visibility names one.
func (s *Store) CreateCommentWithVisibility(ctx context.Context, actorID, workspaceID, issueID string, body json.RawMessage, visibility CommentVisibility) (*models.Comment, *models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	commentID := NewID("cmt")
	if _, err := tx.Exec(ctx,
		`INSERT INTO comments (id, issue_id, workspace_id, author_id, body, visibility_type, visibility_value) VALUES ($1,$2,$3,$4,$5,NULLIF($6,''),NULLIF($7,''))`,
		commentID, issueID, workspaceID, actorID, body, visibility.Type, visibility.Value); err != nil {
		return nil, nil, err
	}
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE comments SET updated_seq=$2 WHERE id=$1`, commentID, seq); err != nil {
		return nil, nil, err
	}
	comment, err := scanComment(tx.QueryRow(ctx, commentJoin+`WHERE c.id=$1`, commentID))
	if err != nil {
		return nil, nil, err
	}
	payload, err := json.Marshal(models.CommentUpsertPayload{Comment: *comment})
	if err != nil {
		return nil, nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityComment, EntityID: commentID,
		Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return comment, action, nil
}

func (s *Store) CommentsByIssue(ctx context.Context, issueID string) ([]*models.Comment, error) {
	rows, err := s.Pool.Query(ctx, commentJoin+`WHERE c.issue_id=$1 ORDER BY c.created_at, c.id`, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*models.Comment
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CommentByID(ctx context.Context, workspaceID, commentID string) (*models.Comment, error) {
	return scanComment(s.Pool.QueryRow(ctx, commentJoin+`WHERE c.id=$1 AND c.workspace_id=$2`, commentID, workspaceID))
}

func (s *Store) DeleteComment(ctx context.Context, actorID, workspaceID, commentID string) (*models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	comment, err := scanComment(tx.QueryRow(ctx, commentJoin+`WHERE c.id=$1 AND c.workspace_id=$2`, commentID, workspaceID))
	if err != nil {
		return nil, err
	}
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(models.CommentDeletePayload{CommentID: commentID, IssueID: comment.IssueID})
	if err != nil {
		return nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityComment, EntityID: commentID,
		Op: models.OpDelete, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	if _, err := tx.Exec(ctx, `DELETE FROM comments WHERE id=$1 AND workspace_id=$2`, commentID, workspaceID); err != nil {
		return nil, err
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return action, nil
}

// ---- Changelog (derived from the log) ----

func (s *Store) IssueChangelog(ctx context.Context, workspaceID, issueID string) ([]models.ChangelogEntry, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT a.seq, a.actor_id, COALESCE(u.display_name,''),
		       to_char(a.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), a.payload
		FROM actions a LEFT JOIN users u ON u.id = a.actor_id
		WHERE a.workspace_id=$1 AND a.entity_type='issue' AND a.entity_id=$2
		  AND a.op='upsert' AND a.payload ? 'diff' AND a.schema_v >= 2
		  AND NOT COALESCE((a.payload->>'suppressChangelog')::boolean, false)
		ORDER BY a.seq`, workspaceID, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.ChangelogEntry
	for rows.Next() {
		var (
			e         models.ChangelogEntry
			actorID   string
			actorName string
			payload   json.RawMessage
		)
		if err := rows.Scan(&e.Seq, &actorID, &actorName, &e.Created, &payload); err != nil {
			return nil, err
		}
		var p models.IssueUpdatePayload
		if err := json.Unmarshal(payload, &p); err != nil {
			continue
		}
		e.AuthorID = actorID
		e.Author = &models.User{ID: actorID, DisplayName: actorName, Active: true, AccountType: "atlassian"}
		e.Items = models.SortedDiffItems(p.Diff)
		out = append(out, e)
	}
	return out, rows.Err()
}

func currentPriorityID(i *models.Issue) string {
	if i.Priority != nil {
		return i.Priority.ID
	}
	return ""
}

func currentUserID(u *models.User) string {
	if u != nil {
		return u.ID
	}
	return ""
}

func joinSets(sets []string) string {
	out := ""
	for i, s := range sets {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// securityDisplayName resolves a level's display name from the project scheme.
func securityDisplayName(ctx context.Context, tx pgx.Tx, projectID, levelID string) string {
	if levelID == "" {
		return ""
	}
	var name string
	err := tx.QueryRow(ctx, `
		SELECT lvl->>'name'
		FROM projects p
		JOIN security_schemes ss ON ss.id = p.security_scheme_id
		, jsonb_array_elements(ss.levels) lvl
		WHERE p.id = $2 AND lvl->>'id' = $1`, levelID, projectID).Scan(&name)
	if err != nil {
		return levelID
	}
	return name
}

// mergeFields overlays custom-field values onto the issue's current fields.
func mergeFields(current map[string]json.RawMessage, updates map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	// Size from the trusted current map only. Adding two attacker-influenced
	// lengths can overflow the capacity hint; maps grow safely as updates land.
	out := make(map[string]json.RawMessage, len(current))
	for k, v := range current {
		out[k] = v
	}
	for k, v := range updates {
		if !isCustomFieldKey(k) && k != "fixVersions" && k != "versions" && k != "components" && k != "environment" {
			return nil, fmt.Errorf("field key %q is not a custom field", k)
		}
		if len(v) == 0 || string(v) == "null" {
			delete(out, k)
			continue
		}
		out[k] = v
	}
	return out, nil
}

func isCustomFieldKey(k string) bool {
	if len(k) <= len("customfield_") {
		return false
	}
	prefix := k[:len("customfield_")]
	digits := k[len("customfield_"):]
	if prefix != "customfield_" {
		return false
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// EmitTombstone appends a per-user tombstone telling that user's replica to
// drop the issue. Excluded users receive these; members never do.
func (s *Store) EmitTombstone(ctx context.Context, workspaceID, issueID, userID, reason string) (*models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(models.TombstonePayload{IssueID: issueID, UserID: userID, Reason: reason})
	if err != nil {
		return nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityTombstone, EntityID: issueID,
		Op: models.OpDelete, SchemaV: models.SchemaVersion, Payload: payload, ActorID: userID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return action, nil
}

// CreateCustomField registers a custom field.
func (s *Store) CreateCustomField(ctx context.Context, id, name, fieldType, description string) (*models.CustomField, error) {
	_, err := s.Pool.Exec(ctx,
		`INSERT INTO custom_fields (id, name, type, description) VALUES ($1,$2,$3,$4)`,
		id, name, fieldType, description)
	if err != nil {
		return nil, err
	}
	return &models.CustomField{ID: id, Name: name, Type: fieldType, Description: description}, nil
}

// CreateWorkspaceCustomField registers an administrator-created field for one
// workspace. Legacy fields with no workspace remain available to every site.
func (s *Store) CreateWorkspaceCustomField(ctx context.Context, workspaceID, id, name, fieldType, description string) (*models.CustomField, error) {
	return s.CreateWorkspaceCustomFieldOfKind(ctx, workspaceID, id, name, fieldType, models.CustomFieldTypeKeys[fieldType], description)
}

// CreateWorkspaceCustomFieldOfKind registers a field with the Jira type key a
// client created it with.
func (s *Store) CreateWorkspaceCustomFieldOfKind(ctx context.Context, workspaceID, id, name, fieldType, typeKey, description string) (*models.CustomField, error) {
	_, err := s.Pool.Exec(ctx,
		`INSERT INTO custom_fields (id,name,type,description,workspace_id,type_key) VALUES ($1,$2,$3,$4,$5,$6)`,
		id, name, fieldType, description, workspaceID, typeKey)
	if err != nil {
		return nil, err
	}
	return &models.CustomField{ID: id, Name: name, Type: fieldType, Description: description, WorkspaceID: workspaceID, Active: true, TypeKey: typeKey}, nil
}

const customFieldSelect = `SELECT cf.id,cf.name,cf.type,COALESCE(cf.description,''),COALESCE(cf.workspace_id,''),COALESCE(cf.app_installation_id,''),COALESCE(ai.app_key,''),cf.app_module_key,cf.dynamic,cf.active,cf.searcher_key,cf.trashed_at IS NOT NULL,cf.type_key FROM custom_fields cf LEFT JOIN app_installations ai ON ai.id=cf.app_installation_id `

func scanCustomFields(rows pgx.Rows) ([]*models.CustomField, error) {
	var out []*models.CustomField
	for rows.Next() {
		f := &models.CustomField{}
		if err := rows.Scan(&f.ID, &f.Name, &f.Type, &f.Description, &f.WorkspaceID, &f.AppInstallationID, &f.AppKey, &f.AppModuleKey, &f.Dynamic, &f.Active, &f.SearcherKey, &f.Trashed, &f.TypeKey); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) CustomFields(ctx context.Context) ([]*models.CustomField, error) {
	rows, err := s.Pool.Query(ctx, customFieldSelect+`WHERE cf.active AND cf.trashed_at IS NULL AND (cf.app_installation_id IS NULL OR ai.status='active') ORDER BY cf.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCustomFields(rows)
}

func (s *Store) CustomFieldsForWorkspace(ctx context.Context, workspaceID string) ([]*models.CustomField, error) {
	rows, err := s.Pool.Query(ctx, customFieldSelect+`WHERE cf.active AND cf.trashed_at IS NULL AND (cf.workspace_id IS NULL OR cf.workspace_id=$1) AND (cf.app_installation_id IS NULL OR ai.status='active') ORDER BY cf.id`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCustomFields(rows)
}

// CustomFieldsForProject returns fields with a global or project-scoped context.
func (s *Store) CustomFieldsForProject(ctx context.Context, projectID string) ([]*models.CustomField, error) {
	rows, err := s.Pool.Query(ctx, customFieldSelect+`
		JOIN projects p ON p.id=$1
		WHERE cf.active AND cf.trashed_at IS NULL
		  AND (cf.workspace_id IS NULL OR cf.workspace_id=p.workspace_id)
		  AND (cf.app_installation_id IS NULL OR ai.status='active')
		  AND jira_custom_field_context(cf.id,$1,NULL) IS NOT NULL
		ORDER BY cf.id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCustomFields(rows)
}

// CustomFieldsForIssue resolves the work item's type as well as its project.
// Project-only catalogs are unsuitable for issue controls with type-scoped contexts.
func (s *Store) CustomFieldsForIssue(ctx context.Context, workspaceID, projectID, issueTypeID string) ([]*models.CustomField, error) {
	rows, err := s.Pool.Query(ctx, customFieldSelect+`
 JOIN projects p ON p.id=$2 AND p.workspace_id=$1
 WHERE cf.active AND cf.trashed_at IS NULL
 AND (cf.workspace_id IS NULL OR cf.workspace_id=$1)
 AND (cf.app_installation_id IS NULL OR ai.status='active')
 AND jira_custom_field_context(cf.id,$2,$3) IS NOT NULL
 ORDER BY cf.id`, workspaceID, projectID, issueTypeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCustomFields(rows)
}

// ---- webhooks ----

// CreateWebhook registers the hook with a watermark at the workspace's
// current head: only actions committed after registration are delivered.
func (s *Store) CreateWebhook(ctx context.Context, workspaceID, url string, events []string, jql string) (*models.Webhook, error) {
	parsed, err := neturl.ParseRequestURI(url)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return nil, fmt.Errorf("webhook URL must be an absolute HTTP(S) URL without user information")
	}
	head, err := s.Head(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	id := NewID("wh")
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO webhooks (id, workspace_id, url, events, jql, start_seq) VALUES ($1,$2,$3,$4,$5,$6)`,
		id, workspaceID, url, events, jql, head); err != nil {
		return nil, err
	}
	return &models.Webhook{ID: id, URL: url, Events: events, JQL: jql, Active: true}, nil
}

func (s *Store) Webhooks(ctx context.Context, workspaceID string) ([]*models.Webhook, error) {
	return s.queryWebhooks(ctx, `w.workspace_id=$1 ORDER BY w.created_at, w.id`, workspaceID)
}

func (s *Store) DeleteWebhook(ctx context.Context, workspaceID, id string) error {
	result, err := s.Pool.Exec(ctx, `DELETE FROM webhooks WHERE id=$1 AND workspace_id=$2`, id, workspaceID)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// ClaimNewWebhookSeqs registers (webhook, seq) pairs for delivery; idempotent.
func (s *Store) ClaimNewWebhookSeqs(ctx context.Context, workspaceID string, upto int64) error {
	webhooks, err := s.Webhooks(ctx, workspaceID)
	if err != nil {
		return err
	}
	for _, w := range webhooks {
		if !w.Active || (w.ExpiresAt != nil && !w.ExpiresAt.After(time.Now())) {
			continue
		}
		if _, err := s.Pool.Exec(ctx, `
			INSERT INTO webhook_deliveries (webhook_id, seq, state)
			SELECT $1, seq, 'pending' FROM generate_series($2 + 1, $3) seq
			ON CONFLICT (webhook_id, seq) DO NOTHING`, w.ID, w.StartSeq, upto); err != nil {
			return err
		}
	}
	return nil
}

// ClaimPendingWebhookBatch atomically claims one active webhook's pending
// deliveries (FOR UPDATE SKIP LOCKED keeps replicas out of each other's way).
// Returns ok=false when there is no claimable work.
func (s *Store) ClaimPendingWebhookBatch(ctx context.Context, workspaceID string, n int) (*models.Webhook, []int64, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	w := &models.Webhook{}
	err = tx.QueryRow(ctx, `
		SELECT w.id, w.url, w.events, w.jql, w.jira_id, COALESCE(w.installation_id,''), COALESCE(w.field_ids_filter,'{}'), COALESCE(w.issue_property_keys_filter,'{}'), w.exclude_body
		FROM webhooks w
		WHERE w.workspace_id=$1 AND w.active AND (w.expires_at IS NULL OR w.expires_at > now())
		  AND EXISTS (
			SELECT 1 FROM webhook_deliveries d
			WHERE d.webhook_id = w.id
				  AND (d.state = 'pending'
				    OR (d.state = 'failed' AND d.next_attempt_at <= now())
				    OR (d.state = 'delivering' AND d.claimed_at <= now() - interval '2 minutes'))
		  )
		ORDER BY (
			SELECT MIN(seq) FROM webhook_deliveries d
			WHERE d.webhook_id = w.id
				  AND (d.state = 'pending'
				    OR (d.state = 'failed' AND d.next_attempt_at <= now())
				    OR (d.state = 'delivering' AND d.claimed_at <= now() - interval '2 minutes'))
		)
		LIMIT 1
		FOR UPDATE OF w SKIP LOCKED`, workspaceID).Scan(&w.ID, &w.URL, &w.Events, &w.JQL, &w.JiraID, &w.InstallationID, &w.FieldIDs, &w.PropertyKeys, &w.ExcludeBody)
	if err == pgx.ErrNoRows {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	seqRows, err := tx.Query(ctx, `
		WITH due AS (
			SELECT webhook_id, seq FROM webhook_deliveries
			WHERE webhook_id=$1
				  AND (state='pending'
				    OR (state='failed' AND next_attempt_at <= now())
				    OR (state='delivering' AND claimed_at <= now() - interval '2 minutes'))
			ORDER BY seq
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		), claimed AS (
			UPDATE webhook_deliveries d
			SET state='delivering', claimed_at=now(), next_attempt_at=NULL
			FROM due
			WHERE d.webhook_id=due.webhook_id AND d.seq=due.seq
			RETURNING d.seq
		)
		SELECT seq FROM claimed ORDER BY seq`, w.ID, n)
	if err != nil {
		return nil, nil, false, err
	}
	var seqs []int64
	for seqRows.Next() {
		var seq int64
		if err := seqRows.Scan(&seq); err != nil {
			seqRows.Close()
			return nil, nil, false, err
		}
		seqs = append(seqs, seq)
	}
	seqRows.Close()
	if err := seqRows.Err(); err != nil {
		return nil, nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, false, err
	}
	return w, seqs, true, nil
}

// ActionBySeq loads one action (webhook payloads).
func (s *Store) ActionBySeq(ctx context.Context, workspaceID string, seq int64) (*models.Action, error) {
	a := &models.Action{}
	err := s.Pool.QueryRow(ctx, `
		SELECT workspace_id, seq, entity_type, entity_id, op, schema_v, payload, actor_id,
		       to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
		FROM actions WHERE workspace_id=$1 AND seq=$2`, workspaceID, seq).
		Scan(&a.WorkspaceID, &a.Seq, &a.EntityType, &a.EntityID, &a.Op, &a.SchemaV, &a.Payload, &a.ActorID, &a.CreatedAt)
	if err != nil {
		return nil, err
	}
	return a, nil
}

// maxWebhookAttempts is how many times a delivery is tried before it is
// abandoned and reported as a failed webhook.
const maxWebhookAttempts = 5

// MarkWebhookDelivery records a delivery attempt result. A delivery failing its
// last attempt is abandoned, keeping the body it would have sent.
func (s *Store) MarkWebhookDelivery(ctx context.Context, webhookID string, seq int64, delivered bool, lastErr, body string) error {
	if delivered {
		_, err := s.Pool.Exec(ctx, `
			UPDATE webhook_deliveries
			SET state='delivered', attempts=attempts+1, last_error=$3, next_attempt_at=NULL
			WHERE webhook_id=$1 AND seq=$2`, webhookID, seq, lastErr)
		return err
	}
	_, err := s.Pool.Exec(ctx, `
		UPDATE webhook_deliveries
		SET attempts=attempts+1, last_error=$3,
		    state=CASE WHEN attempts+1 >= $4 THEN 'abandoned' ELSE 'failed' END,
		    failed_at=CASE WHEN attempts+1 >= $4 THEN now() ELSE NULL END,
		    body=CASE WHEN attempts+1 >= $4 THEN $5 ELSE body END,
		    next_attempt_at=CASE WHEN attempts+1 >= $4 THEN NULL ELSE now() + make_interval(
		      secs => LEAST(POWER(2, LEAST(attempts, 9))::int, 300)
		    ) END
		WHERE webhook_id=$1 AND seq=$2`, webhookID, seq, lastErr, maxWebhookAttempts, body)
	return err
}

// NextCustomFieldNumber returns the next suffix for customfield_NNNNN ids,
// from the sequence app-provided fields also draw on, so the two never share
// an id.
func (s *Store) NextCustomFieldNumber(ctx context.Context) (int, error) {
	var suffix int
	err := s.Pool.QueryRow(ctx, `SELECT nextval('jira_app_custom_field_id')::INT`).Scan(&suffix)
	return suffix, err
}

// jsonValuesEqual compares two stored field values, treating a missing value
// as null.
func jsonValuesEqual(left, right json.RawMessage) bool {
	normalize := func(raw json.RawMessage) string {
		if len(raw) == 0 {
			return "null"
		}
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return string(raw)
		}
		encoded, _ := json.Marshal(value)
		return string(encoded)
	}
	return normalize(left) == normalize(right)
}

// customFieldChange is Jira's changelog item for a custom field: named by the
// field, with its id, and the values as a person reads them. A select change
// also carries the option ids.
func customFieldChange(ctx context.Context, tx pgx.Tx, fieldID string, from, to json.RawMessage) (models.ChangeItem, error) {
	var name, fieldType string
	if err := tx.QueryRow(ctx, `SELECT name,type FROM custom_fields WHERE id=$1`, fieldID).Scan(&name, &fieldType); err != nil {
		return models.ChangeItem{}, err
	}
	item := models.ChangeItem{Field: name, FieldID: fieldID, FieldType: "custom"}
	display := func(raw json.RawMessage) (string, string) {
		if len(raw) == 0 || string(raw) == "null" {
			return "", ""
		}
		lookup := func(query, id string) string {
			var name string
			if err := tx.QueryRow(ctx, query, id).Scan(&name); err != nil {
				return id
			}
			return name
		}
		switch fieldType {
		case models.CustomFieldUser, models.CustomFieldGroup, models.CustomFieldMultiUser, models.CustomFieldMultiGroup, models.CustomFieldLabels,
			models.CustomFieldProject, models.CustomFieldVersion, models.CustomFieldMultiVersion, models.CustomFieldTeam:
			var ids []string
			var single string
			if json.Unmarshal(raw, &single) == nil {
				ids = []string{single}
			} else if json.Unmarshal(raw, &ids) != nil {
				return "", string(raw)
			}
			if fieldType == models.CustomFieldLabels {
				return "", strings.Join(ids, " ")
			}
			query := `SELECT display_name FROM users WHERE id=$1`
			switch fieldType {
			case models.CustomFieldGroup, models.CustomFieldMultiGroup:
				query = `SELECT name FROM groups WHERE id::text=$1`
			case models.CustomFieldProject:
				query = `SELECT name FROM projects WHERE id=$1`
			case models.CustomFieldVersion, models.CustomFieldMultiVersion:
				query = `SELECT name FROM project_versions WHERE id=$1`
			case models.CustomFieldTeam:
				query = `SELECT name FROM atlassian_teams WHERE id::text=$1`
			}
			names := make([]string, 0, len(ids))
			for _, id := range ids {
				names = append(names, lookup(query, id))
			}
			return strings.Join(ids, ", "), strings.Join(names, ", ")
		case models.CustomFieldCascadingSelect:
			var cascade struct {
				Parent string `json:"parent"`
				Child  string `json:"child"`
			}
			if json.Unmarshal(raw, &cascade) != nil {
				return "", string(raw)
			}
			optionQuery := `SELECT value FROM custom_field_options WHERE id::text=$1`
			ids, names := cascade.Parent, lookup(optionQuery, cascade.Parent)
			if cascade.Child != "" {
				ids += "," + cascade.Child
				names += " - " + lookup(optionQuery, cascade.Child)
			}
			return ids, names
		}
		if fieldType == models.CustomFieldMultiSelect {
			var ids []string
			if json.Unmarshal(raw, &ids) != nil {
				return "", string(raw)
			}
			names := make([]string, 0, len(ids))
			for _, id := range ids {
				var option string
				if err := tx.QueryRow(ctx, `SELECT value FROM custom_field_options WHERE id::text=$1`, id).Scan(&option); err != nil {
					option = id
				}
				names = append(names, option)
			}
			return strings.Join(ids, ", "), strings.Join(names, ", ")
		}
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return "", string(raw)
		}
		text := ""
		switch typed := value.(type) {
		case string:
			text = typed
		case float64:
			text = strconv.FormatFloat(typed, 'f', -1, 64)
		default:
			encoded, _ := json.Marshal(typed)
			text = string(encoded)
		}
		if fieldType != models.CustomFieldSelect {
			return "", text
		}
		var option string
		if err := tx.QueryRow(ctx, `SELECT value FROM custom_field_options WHERE id::text=$1`, text).Scan(&option); err != nil {
			return text, text
		}
		return text, option
	}
	item.From, item.FromString = display(from)
	item.To, item.ToString = display(to)
	return item, nil
}
