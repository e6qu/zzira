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
	if kind != "edit" && kind != "transition" {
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
	if kind == "transition" {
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
		return
	}
	options, err := h.loadBulkEditOptions(r, workspaceID, user.ID, project, issues)
	if err != nil {
		log.Printf("load bulk edit options: %v", err)
		http.Error(w, "Could not load edit fields.", http.StatusInternalServerError)
		return
	}
	writeFragment(w, "bulk_edit_options", options)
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
