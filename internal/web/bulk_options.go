package web

import (
	"log"
	"net/http"

	"github.com/e6qu/zzira/internal/models"
)

type bulkEditOptions struct {
	Project    *models.Project
	Members    []*models.User
	Reporter   *models.CreateFieldMeta
	Priorities []models.Priority
	Components []*models.ProjectComponent
	Versions   []*models.Version
	Fields     []bulkCustomField
}

// BulkIssueOptions loads controls for the selected work. Opening the issue
// list no longer evaluates edit screens or transitions on every result.
func (h *Handler) BulkIssueOptions(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if kind != "edit" && kind != "transition" && kind != "move" && kind != "automation" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	user, workspaceID, ok := h.requireBulkChange(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	ctx := r.Context()
	project, err := h.Store.ProjectByKey(ctx, workspaceID, r.PathValue("key"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	issues, ok := h.bulkSelection(w, r, user, workspaceID, project.ID)
	if !ok {
		return
	}
	switch kind {
	case "move":
		projects, err := h.Store.ProjectsWithPermissions(ctx, workspaceID, user.ID, []string{"BROWSE_PROJECTS", "CREATE_ISSUES"})
		if err != nil {
			log.Printf("load bulk destinations: %v", err)
			http.Error(w, "Could not load destinations.", http.StatusInternalServerError)
			return
		}
		// Changing a work type within the source project needs no create grant.
		destinations := []*models.Project{project}
		destination := project
		for _, option := range projects {
			if option.ID != project.ID {
				destinations = append(destinations, option)
			}
			if option.Key == r.PostFormValue("destination") {
				destination = option
			}
		}
		types, err := h.Store.ProjectIssueTypes(ctx, workspaceID, destination.ID, nil)
		if err != nil {
			log.Printf("load bulk destination work types: %v", err)
			http.Error(w, "Could not load work types.", http.StatusInternalServerError)
			return
		}
		writeFragment(w, "bulk_move_options", struct {
			Project, Destination *models.Project
			Destinations         []*models.Project
			Types                []models.IssueType
		}{project, destination, destinations, types})
	case "automation":
		rules, err := h.manualRulesFor(r, workspaceID, project.ID)
		if err != nil {
			log.Printf("load bulk automation rules: %v", err)
			http.Error(w, "Could not load automation rules.", http.StatusInternalServerError)
			return
		}
		writeFragment(w, "bulk_automation_options", struct {
			Project *models.Project
			Rules   []manualRuleView
		}{project, rules})
	case "transition":
		transitions, err := h.commonBulkTransitions(ctx, workspaceID, user.ID, issues)
		if err != nil {
			log.Printf("load bulk transitions: %v", err)
			http.Error(w, "Could not load transitions.", http.StatusInternalServerError)
			return
		}
		writeFragment(w, "bulk_transition_options", struct {
			Project     *models.Project
			Transitions []models.WorkflowTransition
		}{project, transitions})
	default:
		options, err := h.loadBulkEditOptions(r, workspaceID, user.ID, project, issues)
		if err != nil {
			log.Printf("load bulk edit options: %v", err)
			http.Error(w, "Could not load edit fields.", http.StatusInternalServerError)
			return
		}
		writeFragment(w, "bulk_edit_options", options)
	}
}

func (h *Handler) loadBulkEditOptions(r *http.Request, workspaceID, userID string, project *models.Project, issues []*models.Issue) (bulkEditOptions, error) {
	ctx := r.Context()
	options := bulkEditOptions{Project: project}
	var err error
	if options.Members, err = h.Store.MembersByWorkspace(ctx, workspaceID); err != nil {
		return options, err
	}
	if options.Reporter, err = h.Commands.BulkReporterField(ctx, workspaceID, userID, issues); err != nil {
		return options, err
	}
	if options.Priorities, err = h.Store.PrioritiesForProject(ctx, workspaceID, project.ID); err != nil {
		return options, err
	}
	if options.Components, err = h.Store.Components(ctx, workspaceID, project.ID, "", "name"); err != nil {
		return options, err
	}
	if options.Versions, err = h.Store.ProjectVersions(ctx, project.ID); err != nil {
		return options, err
	}
	options.Fields, err = h.bulkCustomFields(ctx, workspaceID, userID, project.ID)
	return options, err
}
