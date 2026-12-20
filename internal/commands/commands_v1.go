package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/e6qu/zzira/internal/adf"
	"github.com/e6qu/zzira/internal/authz"
	"github.com/e6qu/zzira/internal/models"
	"github.com/e6qu/zzira/internal/store"
	"github.com/e6qu/zzira/internal/workflow"
)

// UpdateIssue applies a partial update. nil pointers = unchanged.
type UpdateIssueInput struct {
	VersionOperations map[string][]map[string]json.RawMessage
	// ExpectedUpdatedSeq is the work item as the caller saw it. Set it to
	// refuse the write when somebody else has changed the work item since,
	// which is how a client that read the work item before asking for an edit
	// learns its edit no longer applies. Left nil, the write is applied to
	// the work item as it now stands.
	ExpectedUpdatedSeq *int64
	ActorID            string
	WorkspaceID        string
	IssueIDOrKey       string
	Summary            *string
	Description        json.RawMessage // ADF; nil = unchanged
	PriorityID         *string
	ReporterID         *string
	AssigneeID         *string
	ParentIDOrKey      *string
	StatusID           *string // transitions only

	SecurityLevelID *string                    // "" = public, nil = unchanged
	Labels          *[]string                  // empty = clear, nil = unchanged
	DueDate         *string                    // yyyy-MM-dd; "" = clear, nil = unchanged
	Fields          map[string]json.RawMessage // custom fields

	// SuppressChangelog and SuppressEvents carry an app's generateChangelog
	// and generateAppEvents choices.
	SuppressChangelog bool
	SuppressEvents    bool
	// SuppressNotifications leaves out the notifications the update would
	// send, as Jira's notifyUsers=false does.
	SuppressNotifications bool

	// ResolutionID sets or clears the resolution: "" clears it, nil leaves the
	// status to decide.
	ResolutionID *string

	// OriginalEstimate and RemainingEstimate change time tracking estimates in
	// seconds: nil leaves one unchanged and store.ClearEstimate removes it.
	OriginalEstimate  *int64
	RemainingEstimate *int64
}

func (s *Service) visibleIssue(ctx context.Context, actorID, workspaceID, issueIDOrKey string) (*models.Issue, error) {
	issue, err := s.Store.IssueByIDOrKey(ctx, workspaceID, issueIDOrKey)
	if err != nil {
		return nil, fmt.Errorf("issue %q not found", issueIDOrKey)
	}
	visible, err := authz.CanSeeIssue(ctx, s.Store, workspaceID, issue.ProjectID, actorID, issue.ID, issue.SecurityLevelID)
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, fmt.Errorf("issue %q not found", issueIDOrKey)
	}
	if issue.ArchivedAt != "" {
		return nil, ErrIssueArchived
	}
	return issue, nil
}

// requireUpdatePermissions checks what Jira checks on an edit: Edit issues for
// field changes, Assign issues for a new assignee (who must be assignable),
// and the permission behind each field that needs its own.
func (s *Service) requireUpdatePermissions(ctx context.Context, in UpdateIssueInput, issue *models.Issue) error {
	currentAssigneeID := ""
	if issue.Assignee != nil {
		currentAssigneeID = issue.Assignee.ID
	}
	_, fixVersionFields := in.Fields["fixVersions"]
	_, fixVersionOperations := in.VersionOperations["fixVersions"]
	securityChanged := in.SecurityLevelID != nil && *in.SecurityLevelID != issue.SecurityLevelID
	edits := in.Summary != nil || in.Description != nil || in.PriorityID != nil || in.ParentIDOrKey != nil || in.ReporterID != nil ||
		in.Labels != nil || in.DueDate != nil || len(in.Fields) > 0 || len(in.VersionOperations) > 0 ||
		in.OriginalEstimate != nil || in.RemainingEstimate != nil || securityChanged || in.ResolutionID != nil
	var permissions []string
	if edits {
		permissions = append(permissions, "EDIT_ISSUES")
	}
	assigneeChanged := in.AssigneeID != nil && *in.AssigneeID != currentAssigneeID
	if assigneeChanged {
		permissions = append(permissions, "ASSIGN_ISSUES")
	}
	if in.ReporterID != nil && *in.ReporterID != reporterID(issue) {
		permissions = append(permissions, "MODIFY_REPORTER")
	}
	if securityChanged {
		permissions = append(permissions, "SET_ISSUE_SECURITY")
	}
	if in.DueDate != nil {
		permissions = append(permissions, "SCHEDULE_ISSUES")
	}
	if fixVersionFields || fixVersionOperations || in.ResolutionID != nil {
		permissions = append(permissions, "RESOLVE_ISSUES")
	}
	if in.StatusID != nil && *in.StatusID != issue.Status.ID {
		permissions = append(permissions, "TRANSITION_ISSUES")
	}
	if err := s.requirePermissions(ctx, in.WorkspaceID, in.ActorID, issue.ProjectID, issue.ID, permissions...); err != nil {
		return err
	}
	if assigneeChanged {
		return s.requireAssignable(ctx, in.WorkspaceID, issue.ProjectID, issue.ID, *in.AssigneeID)
	}
	return nil
}

func (s *Service) UpdateIssue(ctx context.Context, in UpdateIssueInput) (*models.Issue, *models.Action, error) {
	issue, err := s.visibleIssue(ctx, in.ActorID, in.WorkspaceID, in.IssueIDOrKey)
	if err != nil {
		return nil, nil, err
	}
	if err = s.requireEditable(ctx, issue); err != nil {
		return nil, nil, err
	}
	if err = s.requireUpdatePermissions(ctx, in, issue); err != nil {
		return nil, nil, err
	}
	configuration, err := s.jiraSiteConfiguration(ctx, in.WorkspaceID)
	if err != nil {
		return nil, nil, err
	}
	_, environmentProvided := in.Fields["environment"]
	screenFieldsProvided := []string{}
	for field := range in.Fields {
		if strings.HasPrefix(field, "customfield_") || field == "components" || field == "fixVersions" || field == "versions" {
			screenFieldsProvided = append(screenFieldsProvided, field)
		}
	}
	for field := range in.VersionOperations {
		screenFieldsProvided = append(screenFieldsProvided, field)
	}
	for field, provided := range map[string]bool{
		"description": in.Description != nil, "priority": in.PriorityID != nil, "assignee": in.AssigneeID != nil, "labels": in.Labels != nil, "duedate": in.DueDate != nil, "resolution": in.ResolutionID != nil, "security": in.SecurityLevelID != nil, "parent": in.ParentIDOrKey != nil, "timetracking": in.OriginalEstimate != nil || in.RemainingEstimate != nil,
	} {
		if provided {
			screenFieldsProvided = append(screenFieldsProvided, field)
		}
	}
	slices.Sort(screenFieldsProvided)
	if (in.ReporterID != nil || environmentProvided || len(screenFieldsProvided) > 0) && !OverridesFromContext(ctx).ScreenSecurity {
		fields, err := s.Store.ResolveScreenFields(ctx, in.WorkspaceID, issue.ProjectID, issue.IssueType.ID, "edit")
		if err != nil {
			return nil, nil, err
		}
		if environmentProvided && fields != nil && !slices.Contains(fields, "environment") {
			return nil, nil, fmt.Errorf("environment is not available on this work item's edit screen")
		}
		if in.ReporterID != nil && fields != nil && !slices.Contains(fields, "reporter") {
			return nil, nil, fmt.Errorf("reporter is not available on this work item's edit screen")
		}
		for _, field := range screenFieldsProvided {
			if fields != nil && !slices.Contains(fields, field) {
				return nil, nil, fmt.Errorf("%s is not available on this work item's edit screen", field)
			}
		}
	}
	if in.Summary != nil {
		sum := *in.Summary
		if strings.TrimSpace(sum) == "" || len(sum) > 255 {
			return nil, nil, fmt.Errorf("summary is required (max 255 chars)")
		}
	}
	if err := s.validateReporterChange(ctx, in.WorkspaceID, in.ReporterID, issue); err != nil {
		return nil, nil, err
	}
	if in.AssigneeID != nil && *in.AssigneeID != "" {
		if _, err := s.Store.MemberByID(ctx, in.WorkspaceID, *in.AssigneeID); err != nil {
			return nil, nil, fmt.Errorf("assignee is not an active workspace member")
		}
	}
	if in.AssigneeID != nil && *in.AssigneeID == "" && !configuration.UnassignedIssuesAllowed {
		return nil, nil, fmt.Errorf("unassigned work items are disabled for this site")
	}
	var parentID *string
	if in.ParentIDOrKey != nil {
		if issue.IssueType.Subtask && !configuration.SubTasksEnabled {
			return nil, nil, fmt.Errorf("subtasks are disabled for this site")
		}
		resolved := ""
		if issue.IssueType.Subtask {
			if strings.TrimSpace(*in.ParentIDOrKey) == "" {
				return nil, nil, fmt.Errorf("parent is required for a sub-task")
			}
			parent, err := s.visibleIssue(ctx, in.ActorID, in.WorkspaceID, *in.ParentIDOrKey)
			if err != nil || parent.ProjectID != issue.ProjectID || parent.ID == issue.ID || parent.IssueType.Subtask {
				return nil, nil, fmt.Errorf("parent must be a visible non-sub-task in this project")
			}
			resolved = parent.ID
		} else if strings.TrimSpace(*in.ParentIDOrKey) != "" {
			parent, err := s.hierarchyParent(ctx, in.ActorID, in.WorkspaceID, issue.IssueType.HierarchyLevel, *in.ParentIDOrKey)
			if err != nil {
				return nil, nil, err
			}
			if parent.ID == issue.ID {
				return nil, nil, fmt.Errorf("an issue cannot be its own parent")
			}
			resolved = parent.ID
		}
		parentID = &resolved
	}
	if in.SecurityLevelID != nil && *in.SecurityLevelID != "" {
		scheme, err := s.Store.SecuritySchemeForProject(ctx, issue.ProjectID)
		if err != nil {
			return nil, nil, err
		}
		valid := false
		if scheme != nil {
			for _, level := range scheme.Levels {
				if level.ID == *in.SecurityLevelID {
					valid = true
					break
				}
			}
		}
		if !valid {
			return nil, nil, fmt.Errorf("security level is not available for this project")
		}
		visible, err := authz.CanSeeIssue(ctx, s.Store, in.WorkspaceID, issue.ProjectID, in.ActorID, issue.ID, *in.SecurityLevelID)
		if err != nil {
			return nil, nil, err
		}
		if !visible {
			return nil, nil, fmt.Errorf("security level would hide this issue from you")
		}
	}
	if err := s.normalizeOptionFields(ctx, in.WorkspaceID, issue.ProjectID, issue.IssueType.ID, in.Fields, nil); err != nil {
		return nil, nil, err
	}
	if err := s.validateCustomFields(ctx, issue.ProjectID, in.Fields); err != nil {
		return nil, nil, err
	}
	if in.Labels != nil {
		labels, err := normalizeLabels(*in.Labels)
		if err != nil {
			return nil, nil, err
		}
		in.Labels = &labels
	}
	if in.DueDate != nil {
		dueDate, err := normalizeDueDate(*in.DueDate)
		if err != nil {
			return nil, nil, err
		}
		in.DueDate = &dueDate
	}
	currentAssigneeID := ""
	if issue.Assignee != nil {
		currentAssigneeID = issue.Assignee.ID
	}
	assigneeChanged := in.AssigneeID != nil && *in.AssigneeID != currentAssigneeID
	securityChanged := in.SecurityLevelID != nil && *in.SecurityLevelID != issue.SecurityLevelID
	// The edit path passed the priority straight through, so an unknown value
	// was stored rather than rejected. Resolve it the way CreateIssue does.
	if in.PriorityID != nil && *in.PriorityID != "" {
		priority, priorityErr := s.Store.PriorityByIDOrName(ctx, in.WorkspaceID, *in.PriorityID)
		if priorityErr != nil {
			return nil, nil, fmt.Errorf("priority %q not found", *in.PriorityID)
		}
		offered, offerErr := s.Store.ProjectOffersPriority(ctx, in.WorkspaceID, issue.ProjectID, priority.ID)
		if offerErr != nil {
			return nil, nil, offerErr
		}
		if !offered {
			return nil, nil, fmt.Errorf("priority %q is not in the priority scheme of this project", priority.Name)
		}
		in.PriorityID = &priority.ID
	}
	// Jira takes a resolution by id or by name; the store keeps its own id.
	if in.ResolutionID != nil && *in.ResolutionID != "" {
		resolution, resolutionErr := s.Store.ResolutionInWorkspace(ctx, in.WorkspaceID, *in.ResolutionID)
		if resolutionErr != nil {
			return nil, nil, fmt.Errorf("resolution %q not found", *in.ResolutionID)
		}
		in.ResolutionID = &resolution.ID
	}
	if in.OriginalEstimate != nil || in.RemainingEstimate != nil {
		timeTracking, err := s.jiraSiteConfiguration(ctx, in.WorkspaceID)
		if err != nil {
			return nil, nil, err
		}
		if !timeTracking.TimeTrackingEnabled {
			return nil, nil, fmt.Errorf("time tracking is disabled for this site")
		}
	}
	update := store.IssueUpdate{
		OriginalEstimate: in.OriginalEstimate, RemainingEstimate: in.RemainingEstimate,
		ResolutionID:      in.ResolutionID,
		Summary:           in.Summary,
		Description:       in.Description,
		PriorityID:        in.PriorityID,
		AssigneeID:        in.AssigneeID,
		ReporterID:        in.ReporterID,
		ParentID:          parentID,
		StatusID:          in.StatusID,
		SecurityLevelID:   in.SecurityLevelID,
		Labels:            in.Labels,
		DueDate:           in.DueDate,
		Fields:            in.Fields,
		VersionOperations: in.VersionOperations,
		SuppressChangelog: in.SuppressChangelog,
		SuppressEvents:    in.SuppressEvents,
	}
	if err = s.enforceFieldConfigurationWrite(ctx, in.WorkspaceID, issue, update); err != nil {
		return nil, nil, err
	}
	if err = s.enforceCustomFieldContexts(ctx, in.WorkspaceID, issue.ProjectID, issue.IssueType.ID, in.Fields); err != nil {
		return nil, nil, err
	}
	previous, previousDescription := *issue, issue.Description
	update.ExpectedUpdatedSeq = in.ExpectedUpdatedSeq
	issue, action, err := s.Store.UpdateIssue(ctx, in.ActorID, in.WorkspaceID, issue.ID, update)
	if err != nil {
		return nil, nil, err
	}
	if securityChanged {
		excluded, err := authz.ExcludedMembersForLevel(ctx, s.Store, in.WorkspaceID, issue.ProjectID, *in.SecurityLevelID)
		if err != nil {
			return nil, nil, err
		}
		for _, userID := range excluded {
			if _, err := s.Store.EmitTombstone(ctx, in.WorkspaceID, issue.ID, userID, "security level applied"); err != nil {
				return nil, nil, err
			}
		}
	}
	eventID, notificationKind, notificationVerb := int64(2), "issue_updated", "updated"
	if assigneeChanged {
		eventID, notificationKind, notificationVerb = 3, "assigned", "assigned"
	}
	if !in.SuppressNotifications {
		if err := s.deliverIssueEvent(ctx, in.WorkspaceID, in.ActorID, issue, action, eventID, notificationKind, notificationVerb); err != nil {
			return issue, action, err
		}
		if in.Description != nil {
			if err := s.deliverMentions(ctx, in.WorkspaceID, in.ActorID, issue.ID, action, previousDescription, issue.Description, nil); err != nil {
				return issue, action, err
			}
		}
	}
	if err := s.syncServiceSLAsAfterIssueChange(ctx, in.ActorID, in.WorkspaceID, &previous, issue, store.ActionTimeOr(ctx, time.Now().UTC())); err != nil {
		return nil, nil, err
	}
	return issue, action, nil
}

func (s *Service) validateCustomFields(ctx context.Context, projectID string, values map[string]json.RawMessage) error {
	if values == nil {
		return nil
	}
	fields, err := s.Store.CustomFieldsForProject(ctx, projectID)
	if err != nil {
		return err
	}
	valid := make(map[string]*models.CustomField, len(fields))
	for _, field := range fields {
		valid[field.ID] = field
	}
	for id, raw := range values {
		if id == "environment" {
			if len(raw) > 1<<20 {
				return fmt.Errorf("environment must be at most 1 MiB")
			}
			if string(raw) != "null" {
				var doc struct {
					Type    string            `json:"type"`
					Version int               `json:"version"`
					Content []json.RawMessage `json:"content"`
				}
				if json.Unmarshal(raw, &doc) != nil || doc.Type != "doc" || doc.Version != 1 || doc.Content == nil {
					return fmt.Errorf("environment must be an ADF document with type doc, version 1 and content, or null")
				}
			}
			continue
		}
		if id == "fixVersions" || id == "versions" || id == "components" {
			continue
		} // Validated transactionally by the store.
		field, ok := valid[id]
		if !ok {
			return fmt.Errorf("custom field %q is not available for this project", id)
		}
		if len(raw) > 64<<10 {
			return fmt.Errorf("custom field %q exceeds 64 KiB", id)
		}
		if string(raw) == "null" {
			continue
		}
		switch field.Type {
		case models.CustomFieldText:
			var value string
			if err := json.Unmarshal(raw, &value); err != nil {
				return fmt.Errorf("custom field %q must be text", id)
			}
		case models.CustomFieldNumber:
			var number json.Number
			if err := json.Unmarshal(raw, &number); err != nil {
				return fmt.Errorf("custom field %q must be a number", id)
			}
			value, err := strconv.ParseFloat(number.String(), 64)
			if err != nil || math.IsInf(value, 0) || math.IsNaN(value) {
				return fmt.Errorf("custom field %q must be a finite number", id)
			}
		case models.CustomFieldDatetime:
			var value string
			if err := json.Unmarshal(raw, &value); err != nil || !validCreateDatetime(value) {
				return fmt.Errorf("custom field %q must be an RFC 3339 or local date-time", id)
			}
		case models.CustomFieldSelect:
			// The value is an option ID; that it belongs to the applicable
			// context is checked where the work type is known.
			var value string
			if err := json.Unmarshal(raw, &value); err != nil {
				return fmt.Errorf("custom field %q must be an option id", id)
			}
		case models.CustomFieldMultiSelect:
			var values []string
			if err := json.Unmarshal(raw, &values); err != nil {
				return fmt.Errorf("custom field %q must be a list of option ids", id)
			}
			seen := map[string]bool{}
			for _, value := range values {
				if value == "" || seen[value] {
					return fmt.Errorf("custom field %q must list each option once", id)
				}
				seen[value] = true
			}
		case models.CustomFieldMultiUser, models.CustomFieldMultiGroup, models.CustomFieldMultiVersion:
			var values []string
			if err := json.Unmarshal(raw, &values); err != nil {
				return fmt.Errorf("custom field %q must be a list of ids", id)
			}
			seen := map[string]bool{}
			for _, value := range values {
				if value == "" || seen[value] {
					return fmt.Errorf("custom field %q must list each value once", id)
				}
				seen[value] = true
			}
		case models.CustomFieldUser, models.CustomFieldGroup, models.CustomFieldProject, models.CustomFieldVersion, models.CustomFieldTeam:
			var value string
			if err := json.Unmarshal(raw, &value); err != nil || value == "" {
				return fmt.Errorf("custom field %q must be an id", id)
			}
		case models.CustomFieldAsset:
			// An Assets object field holds one object, or several when its
			// context is configured for them.
			var value string
			if json.Unmarshal(raw, &value) == nil {
				if value == "" {
					return fmt.Errorf("custom field %q must be an id", id)
				}
				break
			}
			var values []string
			if err := json.Unmarshal(raw, &values); err != nil || len(values) == 0 {
				return fmt.Errorf("custom field %q must be an id, or a list of them", id)
			}
			seen := map[string]bool{}
			for _, value := range values {
				if value == "" || seen[value] {
					return fmt.Errorf("custom field %q must list each Assets object once", id)
				}
				seen[value] = true
			}
		case models.CustomFieldCascadingSelect:
			var value struct {
				Parent string `json:"parent"`
				Child  string `json:"child"`
			}
			if err := json.Unmarshal(raw, &value); err != nil || value.Parent == "" {
				return fmt.Errorf("custom field %q must be an option with an optional child option", id)
			}
		case models.CustomFieldLabels:
			var labels []string
			if err := json.Unmarshal(raw, &labels); err != nil {
				return fmt.Errorf("custom field %q must be a list of labels", id)
			}
			for _, label := range labels {
				if label == "" || len(label) > 255 || strings.ContainsAny(label, " \t\n") {
					return fmt.Errorf("custom field %q labels must be 1 to 255 characters without spaces", id)
				}
			}
		case models.CustomFieldDate:
			var value string
			if err := json.Unmarshal(raw, &value); err != nil {
				return fmt.Errorf("custom field %q must be a date", id)
			}
			if _, err := time.Parse("2006-01-02", value); err != nil {
				return fmt.Errorf("custom field %q must be a date in yyyy-MM-dd form", id)
			}
		case models.CustomFieldURL:
			var value string
			if err := json.Unmarshal(raw, &value); err != nil {
				return fmt.Errorf("custom field %q must be a URL", id)
			}
			parsed, err := url.Parse(value)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || len(value) > 2048 {
				return fmt.Errorf("custom field %q must be an absolute http or https URL", id)
			}
		default:
			return fmt.Errorf("custom field %q has unsupported type %q", id, field.Type)
		}
	}
	return nil
}

func validCreateDatetime(value string) bool {
	if value == "" {
		return true
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02T15:04:05"} {
		if _, err := time.Parse(layout, value); err == nil {
			return true
		}
	}
	return false
}

func normalizeLabels(values []string) ([]string, error) {
	labels := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		label := strings.TrimSpace(value)
		if label == "" {
			continue
		}
		if len(label) > 255 || strings.IndexFunc(label, unicode.IsSpace) >= 0 {
			return nil, fmt.Errorf("labels must be at most 255 characters and contain no spaces")
		}
		if _, ok := seen[label]; ok {
			continue
		}
		seen[label] = struct{}{}
		labels = append(labels, label)
	}
	slices.Sort(labels)
	return labels, nil
}

// TransitionIssue validates and applies a workflow transition using the
// issue's project workflow (Default when unassigned).
func (s *Service) TransitionIssue(ctx context.Context, actorID, workspaceID, issueIDOrKey, transitionID string) (*models.Issue, *models.Action, error) {
	return s.transitionIssueWithUpdate(ctx, actorID, workspaceID, issueIDOrKey, transitionID, store.IssueUpdate{}, false, false)
}

// transitionForCustomer applies a transition a service portal customer asked
// for. Jira lets customers move their own requests without Transition issues;
// the service layer has already decided the customer may.
func (s *Service) transitionForCustomer(ctx context.Context, actorID, workspaceID, issueIDOrKey, transitionID string) (*models.Issue, *models.Action, error) {
	return s.transitionIssueWithUpdate(ctx, actorID, workspaceID, issueIDOrKey, transitionID, store.IssueUpdate{}, false, true)
}

func (s *Service) TransitionIssueWithUpdate(ctx context.Context, actorID, workspaceID, issueIDOrKey, transitionID string, update store.IssueUpdate) (*models.Issue, *models.Action, error) {
	return s.transitionIssueWithUpdate(ctx, actorID, workspaceID, issueIDOrKey, transitionID, update, false, false)
}

// TransitionIssueWithUpdateFromAPI preserves Jira's distinction between rules
// that block people in the UI and rules that also block REST transitions.
func (s *Service) TransitionIssueWithUpdateFromAPI(ctx context.Context, actorID, workspaceID, issueIDOrKey, transitionID string, update store.IssueUpdate) (*models.Issue, *models.Action, error) {
	return s.transitionIssueWithUpdate(ctx, actorID, workspaceID, issueIDOrKey, transitionID, update, true, false)
}

func (s *Service) transitionIssueWithUpdate(ctx context.Context, actorID, workspaceID, issueIDOrKey, transitionID string, update store.IssueUpdate, isAPI, customer bool) (*models.Issue, *models.Action, error) {
	issue, err := s.visibleIssue(ctx, actorID, workspaceID, issueIDOrKey)
	if err != nil {
		return nil, nil, fmt.Errorf("issue %q not found", issueIDOrKey)
	}
	if update.ExpectedUpdatedSeq != nil && *update.ExpectedUpdatedSeq != issue.UpdatedSeq {
		return nil, nil, store.ErrIssueConcurrentUpdate
	}
	if !customer {
		if err := s.requirePermission(ctx, workspaceID, actorID, issue.ProjectID, issue.ID, "TRANSITION_ISSUES"); err != nil {
			return nil, nil, err
		}
		if update.ResolutionID != nil {
			if err := s.requirePermission(ctx, workspaceID, actorID, issue.ProjectID, issue.ID, "RESOLVE_ISSUES"); err != nil {
				return nil, nil, err
			}
		}
		if update.AssigneeID != nil && (issue.Assignee == nil || issue.Assignee.ID != *update.AssigneeID) {
			if err := s.requirePermission(ctx, workspaceID, actorID, issue.ProjectID, issue.ID, "ASSIGN_ISSUES"); err != nil {
				return nil, nil, err
			}
			if err := s.requireAssignable(ctx, workspaceID, issue.ProjectID, issue.ID, *update.AssigneeID); err != nil {
				return nil, nil, err
			}
		}
	}
	if update.ReporterID != nil && *update.ReporterID != reporterID(issue) {
		if err := s.requirePermission(ctx, workspaceID, actorID, issue.ProjectID, issue.ID, "MODIFY_REPORTER"); err != nil {
			return nil, nil, err
		}
	}
	if err := s.validateReporterChange(ctx, workspaceID, update.ReporterID, issue); err != nil {
		return nil, nil, err
	}
	if update.Summary != nil && (strings.TrimSpace(*update.Summary) == "" || len(*update.Summary) > 255) {
		return nil, nil, fmt.Errorf("summary is required (max 255 chars)")
	}
	if len(update.Description) > 1<<20 {
		return nil, nil, fmt.Errorf("description must be at most 1 MiB")
	}
	if err := s.normalizeOptionFields(ctx, workspaceID, issue.ProjectID, issue.IssueType.ID, update.Fields, nil); err != nil {
		return nil, nil, err
	}
	if err := s.validateCustomFields(ctx, issue.ProjectID, update.Fields); err != nil {
		return nil, nil, err
	}
	if err := s.enforceFieldConfigurationWrite(ctx, workspaceID, issue, update); err != nil {
		return nil, nil, err
	}
	if err := s.enforceCustomFieldContexts(ctx, workspaceID, issue.ProjectID, issue.IssueType.ID, update.Fields); err != nil {
		return nil, nil, err
	}
	if update.Labels != nil {
		labels, err := normalizeLabels(*update.Labels)
		if err != nil {
			return nil, nil, err
		}
		update.Labels = &labels
	}
	if update.ResolutionID != nil && *update.ResolutionID != "" {
		resolution, resolutionErr := s.Store.ResolutionInWorkspace(ctx, workspaceID, *update.ResolutionID)
		if resolutionErr != nil {
			return nil, nil, fmt.Errorf("resolution %q not found", *update.ResolutionID)
		}
		update.ResolutionID = &resolution.ID
	}
	wf, err := s.Store.WorkflowForProjectAndIssueType(ctx, issue.ProjectID, issue.IssueType.ID)
	if err != nil {
		return nil, nil, err
	}
	t, ok := wf.Validate(transitionID, issue.Status.ID)
	if !ok {
		return nil, nil, fmt.Errorf("transition %q is not valid from status %q", transitionID, issue.Status.Name)
	}
	context := workflow.ContextForIssue(actorID, issue)
	context.IsAPI = isAPI
	context.StatusHistory, err = s.Store.IssueStatusHistory(ctx, workspaceID, issue.ID)
	if err != nil {
		return nil, nil, err
	}
	context.Approvals, err = s.Store.IssueApprovalDecisions(ctx, issue.ID)
	if err != nil {
		return nil, nil, err
	}
	context.Transitions, err = s.Store.IssueTransitionHistory(ctx, workspaceID, issue.ID)
	if err != nil {
		return nil, nil, err
	}
	context.ParentStatus, context.ChildStatuses, err = s.Store.IssueHierarchyStatuses(ctx, workspaceID, issue.ID)
	if err != nil {
		return nil, nil, err
	}
	context.FormsAttached, context.FormsSubmitted, err = s.Store.IssueFormState(ctx, workspaceID, issue.ID)
	if err != nil {
		return nil, nil, err
	}
	if !t.ConditionsAllow(context) {
		return nil, nil, fmt.Errorf("transition %q is not available to this user", transitionID)
	}
	requestedFields := make(map[string]bool)
	for field, changed := range map[string]bool{
		"summary": update.Summary != nil, "description": update.Description != nil,
		"priority": update.PriorityID != nil, "assignee": update.AssigneeID != nil, "reporter": update.ReporterID != nil,
		"labels": update.Labels != nil, "resolution": update.ResolutionID != nil,
	} {
		if changed {
			requestedFields[field] = true
		}
	}
	for field := range update.Fields {
		requestedFields[field] = true
	}
	context.ChangedFields = changedTransitionFields(issue, update)
	allowed := make(map[string]bool)
	for _, field := range t.ScreenFields() {
		allowed[field] = true
	}
	for field := range requestedFields {
		if !allowed[field] {
			return nil, nil, fmt.Errorf("field %q is not available on transition %q", field, transitionID)
		}
	}
	if update.Summary != nil {
		context.FieldPresent["summary"] = strings.TrimSpace(*update.Summary) != ""
	}
	if update.Description != nil {
		context.FieldPresent["description"] = strings.TrimSpace(adf.PlainText(update.Description)) != ""
	}
	if update.PriorityID != nil {
		context.FieldPresent["priority"] = *update.PriorityID != ""
	}
	if update.ReporterID != nil {
		context.FieldPresent["reporter"] = *update.ReporterID != ""
	}
	if update.AssigneeID != nil {
		context.FieldPresent["assignee"] = *update.AssigneeID != ""
		if *update.AssigneeID != "" {
			if _, err := s.Store.MemberByID(ctx, workspaceID, *update.AssigneeID); err != nil {
				return nil, nil, fmt.Errorf("assignee is not an active workspace member")
			}
		}
	}
	if update.Labels != nil {
		context.FieldPresent["labels"] = len(*update.Labels) > 0
	}
	if update.ResolutionID != nil {
		context.FieldPresent["resolution"] = *update.ResolutionID != ""
	}
	for field, value := range update.Fields {
		context.FieldPresent[field] = workflow.FieldValuePresent(value)
	}
	for field := range requestedFields {
		context.FieldValues[field] = workflowFieldRaw(issue, &update, field)
	}
	context.Permissions, err = authz.JiraPermissions(ctx, s.Store, workspaceID, actorID, issue.ProjectID, issue.ID, t.PermissionKeys())
	if err == nil {
		context.ActorGroups, err = workflowActorGroups(ctx, s.Store, workspaceID, actorID)
	}
	if err != nil {
		return nil, nil, err
	}
	if err := t.ValidateRules(context); err != nil {
		return nil, nil, err
	}
	assigneeID, changeAssignee, err := t.AssigneeEffect(context)
	if err != nil {
		return nil, nil, err
	}
	if changeAssignee && assigneeID != "" {
		if _, err := s.Store.MemberByID(ctx, workspaceID, assigneeID); err != nil {
			return nil, nil, fmt.Errorf("workflow assignee is not an active workspace member")
		}
	}
	newStatus := t.To
	update.StatusID = &newStatus
	update.ExpectedUpdatedSeq = &issue.UpdatedSeq
	if changeAssignee {
		update.AssigneeID = &assigneeID
	}
	fieldEffects, err := t.FieldUpdateEffects()
	if err != nil {
		return nil, nil, err
	}
	for _, effect := range fieldEffects {
		var err error
		if effect.SourceField != "" {
			sourceIssue := issue
			sourceUpdate := &update
			if effect.IssueSource == "PARENT" {
				if issue.Parent == nil {
					return nil, nil, fmt.Errorf("copy-field parent source requires a parent issue")
				}
				sourceIssue, err = s.Store.IssueByIDOrKey(ctx, workspaceID, issue.Parent.ID)
				sourceUpdate = &store.IssueUpdate{}
				if err != nil {
					return nil, nil, fmt.Errorf("copy-field parent source is unavailable")
				}
			}
			err = applyWorkflowFieldCopyFrom(sourceIssue, sourceUpdate, &update, effect.SourceField, effect.Field)
		} else {
			err = applyWorkflowFieldUpdate(issue, &update, effect)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	triggeredWebhookIDs, err := t.TriggerWebhookIDs()
	if err != nil {
		return nil, nil, err
	}
	if len(triggeredWebhookIDs) > 0 {
		update.TriggeredWebhookIDs = triggeredWebhookIDs
	}
	for _, agent := range t.AgentTriggers() {
		update.TriggeredAgents = append(update.TriggeredAgents, models.WorkflowAgentTrigger{AgentID: agent.AgentID, Prompt: agent.Prompt})
	}
	if update.Summary != nil && (len(*update.Summary) == 0 || len(*update.Summary) > 255) {
		return nil, nil, fmt.Errorf("workflow summary update must be between 1 and 255 characters")
	}
	if update.AssigneeID != nil && *update.AssigneeID != "" {
		if _, err := s.Store.MemberByID(ctx, workspaceID, *update.AssigneeID); err != nil {
			return nil, nil, fmt.Errorf("workflow assignee is not an active workspace member")
		}
	}
	if err := s.normalizeOptionFields(ctx, workspaceID, issue.ProjectID, issue.IssueType.ID, update.Fields, nil); err != nil {
		return nil, nil, err
	}
	if err := s.validateCustomFields(ctx, issue.ProjectID, update.Fields); err != nil {
		return nil, nil, err
	}
	updated, action, err := s.Store.UpdateIssue(ctx, actorID, workspaceID, issue.ID, update)
	if err != nil {
		return nil, nil, err
	}
	eventID, notificationKind, notificationVerb := int64(13), "issue_transitioned", "transitioned"
	if strings.EqualFold(updated.Status.Category, "done") && !strings.EqualFold(issue.Status.Category, "done") {
		eventID, notificationKind, notificationVerb = 4, "issue_resolved", "resolved"
		if strings.Contains(strings.ToLower(updated.Status.Name), "closed") {
			eventID, notificationKind, notificationVerb = 5, "issue_closed", "closed"
		}
	} else if !strings.EqualFold(updated.Status.Category, "done") && strings.EqualFold(issue.Status.Category, "done") {
		eventID, notificationKind, notificationVerb = 7, "issue_reopened", "reopened"
	}
	// A transition configured with an event fires that event instead.
	if custom, parseErr := strconv.ParseInt(t.CustomIssueEventID, 10, 64); parseErr == nil && custom > 0 {
		eventID, notificationKind = custom, "issue_event"
	}
	if err = s.deliverIssueEvent(ctx, workspaceID, actorID, updated, action, eventID, notificationKind, notificationVerb); err != nil {
		return updated, action, err
	}
	if err := s.syncServiceSLAsAfterIssueChange(ctx, actorID, workspaceID, issue, updated, store.ActionTimeOr(ctx, time.Now().UTC())); err != nil {
		return nil, nil, err
	}
	if updated.Status.ID != issue.Status.ID {
		if err := s.startStatusApproval(ctx, actorID, workspaceID, updated); err != nil {
			return nil, nil, err
		}
	}
	return updated, action, nil
}

func changedTransitionFields(issue *models.Issue, update store.IssueUpdate) map[string]bool {
	changed := make(map[string]bool)
	if update.Summary != nil && *update.Summary != issue.Summary {
		changed["summary"] = true
	}
	if update.Description != nil && !adf.Equal(update.Description, issue.Description) {
		changed["description"] = true
	}
	priorityID := ""
	if issue.Priority != nil {
		priorityID = issue.Priority.ID
	}
	if update.PriorityID != nil && *update.PriorityID != priorityID {
		changed["priority"] = true
	}
	assigneeID := ""
	if issue.Assignee != nil {
		assigneeID = issue.Assignee.ID
	}
	if update.AssigneeID != nil && *update.AssigneeID != assigneeID {
		changed["assignee"] = true
	}
	if update.ReporterID != nil && *update.ReporterID != reporterID(issue) {
		changed["reporter"] = true
	}
	if update.Labels != nil && !slices.Equal(*update.Labels, issue.Labels) {
		changed["labels"] = true
	}
	for field, value := range update.Fields {
		var submitted, current any
		currentValid := true
		if raw := issue.Fields[field]; len(raw) > 0 {
			currentValid = json.Unmarshal(raw, &current) == nil
		}
		if json.Unmarshal(value, &submitted) != nil || !currentValid || !reflect.DeepEqual(submitted, current) {
			changed[field] = true
		}
	}
	return changed
}

// normalizeDueDate checks a due date is a yyyy-MM-dd day; empty clears it.
func normalizeDueDate(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", value); err != nil {
		return "", fmt.Errorf("due date must be a date in yyyy-MM-dd form")
	}
	return value, nil
}

func workflowFieldRaw(issue *models.Issue, update *store.IssueUpdate, field string) json.RawMessage {
	encode := func(value any) json.RawMessage {
		encoded, _ := json.Marshal(value)
		return encoded
	}
	switch field {
	case "summary":
		if update.Summary != nil {
			return encode(*update.Summary)
		}
		return encode(issue.Summary)
	case "environment":
		if raw, provided := update.Fields[field]; provided {
			return encode(adf.PlainText(raw))
		}
		return encode(adf.PlainText(issue.Fields[field]))
	case "description":
		if update.Description != nil {
			return encode(adf.PlainText(update.Description))
		}
		return encode(adf.PlainText(issue.Description))
	case "labels":
		if update.Labels != nil {
			return encode(*update.Labels)
		}
		return encode(issue.Labels)
	case "duedate":
		if update.DueDate != nil {
			return encode(*update.DueDate)
		}
		return encode(issue.DueDate)
	case "assignee":
		if update.AssigneeID != nil {
			return encode(*update.AssigneeID)
		}
		if issue.Assignee != nil {
			return encode(issue.Assignee.ID)
		}
	case "reporter":
		if update.ReporterID != nil {
			return encode(*update.ReporterID)
		}
		if issue.Reporter != nil {
			return encode(issue.Reporter.ID)
		}
	case "priority":
		if update.PriorityID != nil {
			return encode(*update.PriorityID)
		}
		if issue.Priority != nil {
			return encode(issue.Priority.ID)
		}
	case "status":
		return encode(issue.Status.ID)
	default:
		if update.Fields != nil {
			if value, exists := update.Fields[field]; exists {
				return value
			}
		}
		return issue.Fields[field]
	}
	return json.RawMessage("null")
}

func applyWorkflowFieldCopy(issue *models.Issue, update *store.IssueUpdate, source, target string) error {
	return applyWorkflowFieldCopyFrom(issue, update, update, source, target)
}

func applyWorkflowFieldCopyFrom(sourceIssue *models.Issue, sourceUpdate, targetUpdate *store.IssueUpdate, source, target string) error {
	raw := workflowFieldRaw(sourceIssue, sourceUpdate, source)
	if target == "labels" {
		var labels []string
		if json.Unmarshal(raw, &labels) != nil {
			var value string
			if json.Unmarshal(raw, &value) != nil {
				return fmt.Errorf("workflow field %q cannot be copied to labels", source)
			}
			labels = strings.Split(value, ",")
		}
		normalized, err := normalizeLabels(labels)
		if err != nil {
			return fmt.Errorf("workflow field copy: %w", err)
		}
		targetUpdate.Labels = &normalized
		return nil
	}
	if target == "summary" || target == "description" || target == "environment" || target == "priority" {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return fmt.Errorf("workflow field %q cannot be copied to %s", source, target)
		}
		switch target {
		case "summary":
			targetUpdate.Summary = &value
		case "description":
			targetUpdate.Description = adf.ParagraphDoc(value)
		case "environment":
			if targetUpdate.Fields == nil {
				targetUpdate.Fields = map[string]json.RawMessage{}
			}
			targetUpdate.Fields[target] = adf.ParagraphDoc(value)
		case "priority":
			targetUpdate.PriorityID = &value
		}
		return nil
	}
	if targetUpdate.Fields == nil {
		targetUpdate.Fields = make(map[string]json.RawMessage)
	}
	targetUpdate.Fields[target] = append(json.RawMessage(nil), raw...)
	return nil
}

func applyWorkflowFieldUpdate(issue *models.Issue, update *store.IssueUpdate, effect workflow.FieldUpdateEffect) error {
	appendText := func(current string) string {
		if effect.Mode == "replace" {
			return effect.Value
		}
		return current + effect.Value
	}
	switch effect.Field {
	case "summary":
		current := issue.Summary
		if update.Summary != nil {
			current = *update.Summary
		}
		value := appendText(current)
		update.Summary = &value
	case "description":
		current := adf.PlainText(issue.Description)
		if update.Description != nil {
			current = adf.PlainText(update.Description)
		}
		update.Description = adf.ParagraphDoc(appendText(current))
	case "environment":
		current := issue.Fields["environment"]
		if raw, provided := update.Fields["environment"]; provided {
			current = raw
		}
		value := appendText(adf.PlainText(current))
		if update.Fields == nil {
			update.Fields = map[string]json.RawMessage{}
		}
		update.Fields["environment"] = adf.ParagraphDoc(value)
		if strings.TrimSpace(value) == "" {
			update.Fields["environment"] = json.RawMessage("null")
		}
	case "labels":
		labels := append([]string(nil), issue.Labels...)
		if update.Labels != nil {
			labels = append([]string(nil), (*update.Labels)...)
		}
		values := strings.Split(effect.Value, ",")
		if strings.TrimSpace(effect.Value) == "" {
			values = []string{}
		}
		if effect.Mode == "replace" {
			labels = values
		} else {
			labels = append(labels, values...)
		}
		normalized, err := normalizeLabels(labels)
		if err != nil {
			return fmt.Errorf("workflow label update: %w", err)
		}
		update.Labels = &normalized
	case "priority":
		value := effect.Value
		update.PriorityID = &value
	default:
		if update.Fields == nil {
			update.Fields = make(map[string]json.RawMessage)
		}
		incoming := json.RawMessage(effect.Value)
		if !json.Valid(incoming) {
			incoming, _ = json.Marshal(effect.Value)
		}
		if effect.Mode == "replace" {
			update.Fields[effect.Field] = incoming
			break
		}
		current := issue.Fields[effect.Field]
		if changed, ok := update.Fields[effect.Field]; ok {
			current = changed
		}
		var currentText, incomingText string
		if json.Unmarshal(current, &currentText) != nil || json.Unmarshal(incoming, &incomingText) != nil {
			return fmt.Errorf("workflow field %q only supports append for text values", effect.Field)
		}
		update.Fields[effect.Field], _ = json.Marshal(currentText + incomingText)
	}
	return nil
}

type AddCommentInput struct {
	ActorID      string
	WorkspaceID  string
	IssueIDOrKey string
	Body         json.RawMessage // ADF; empty → empty paragraph
	PlainText    string          // form path: wrapped into an ADF paragraph
	// Visibility restricts the comment to a group or project role.
	Visibility store.CommentVisibility
}

func (s *Service) AddComment(ctx context.Context, in AddCommentInput) (*models.Comment, *models.Action, error) {
	issue, err := s.visibleIssue(ctx, in.ActorID, in.WorkspaceID, in.IssueIDOrKey)
	if err != nil {
		return nil, nil, err
	}
	if err := s.requirePermission(ctx, in.WorkspaceID, in.ActorID, issue.ProjectID, issue.ID, "ADD_COMMENTS"); err != nil {
		return nil, nil, err
	}
	body := in.Body
	if len(body) == 0 && in.PlainText != "" {
		body = adf.ParagraphDoc(in.PlainText)
	}
	if len(body) == 0 {
		body = adf.Doc(adf.Paragraph())
	}
	comment, action, err := s.Store.CreateCommentWithVisibility(ctx, in.ActorID, in.WorkspaceID, issue.ID, body, in.Visibility)
	if err != nil {
		return nil, nil, err
	}
	if err = s.deliverIssueEvent(ctx, in.WorkspaceID, in.ActorID, issue, action, 6, "issue_commented", "commented on"); err != nil {
		return comment, action, err
	}
	if err = s.deliverMentions(ctx, in.WorkspaceID, in.ActorID, issue.ID, action, nil, comment.Body, comment); err != nil {
		return comment, action, err
	}
	if err = s.Store.AutowatchIssue(ctx, in.WorkspaceID, in.ActorID, issue.ID); err != nil {
		return comment, action, err
	}
	return comment, action, nil
}

// DeleteComment removes a comment for someone with Delete all comments, or
// Delete own comments on their own comment, as Jira's permission scheme decides.
func (s *Service) DeleteComment(ctx context.Context, actorID, workspaceID, commentID string) (*models.Action, error) {
	c, err := s.Store.CommentByRef(ctx, workspaceID, commentID)
	if err != nil {
		return nil, fmt.Errorf("comment %q not found", commentID)
	}
	issue, err := s.visibleIssue(ctx, actorID, workspaceID, c.IssueID)
	if err != nil {
		return nil, err
	}
	allowed, err := s.commentPermission(ctx, actorID, workspaceID, issue, c, "DELETE_ALL_COMMENTS", "DELETE_OWN_COMMENTS")
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrCommentPermission
	}
	action, err := s.Store.DeleteComment(ctx, actorID, workspaceID, c.ID)
	if err != nil {
		return nil, err
	}
	if err = s.deliverIssueEvent(ctx, workspaceID, actorID, issue, action, 17, "issue_comment_deleted", "deleted a comment on"); err != nil {
		return action, err
	}
	return action, nil
}

// ErrParentHierarchy is Jira's refusal of a parent from the wrong level of the
// work type hierarchy.
var ErrParentHierarchy = fmt.Errorf("Given parent work item does not belong to appropriate hierarchy.")

// hierarchyParent resolves the parent of a work item that is not a sub-task:
// Jira puts it under a work item one level above its own in the site's work
// type hierarchy, which may belong to any project.
func (s *Service) hierarchyParent(ctx context.Context, actorID, workspaceID string, childLevel int, parentIDOrKey string) (*models.Issue, error) {
	if childLevel < store.BaseHierarchyLevel {
		return nil, ErrParentHierarchy
	}
	parent, err := s.visibleIssue(ctx, actorID, workspaceID, parentIDOrKey)
	if err != nil {
		name, nameErr := s.Store.HierarchyLevelName(ctx, workspaceID, childLevel+1)
		if nameErr != nil {
			return nil, nameErr
		}
		return nil, fmt.Errorf("parent must be a visible work item of the %s level", name)
	}
	if parent.IssueType.HierarchyLevel != childLevel+1 {
		return nil, ErrParentHierarchy
	}
	return parent, nil
}

func reporterID(issue *models.Issue) string {
	if issue.Reporter != nil {
		return issue.Reporter.ID
	}
	return ""
}

func (s *Service) validateReporterChange(ctx context.Context, workspaceID string, value *string, issue *models.Issue) error {
	if value == nil || *value == "" || *value == reporterID(issue) {
		return nil
	}
	if _, err := s.Store.MemberByID(ctx, workspaceID, *value); err != nil {
		return fmt.Errorf("reporter is not an active workspace member")
	}
	return nil
}
