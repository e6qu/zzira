package commands

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/e6qu/zzira/internal/models"
	"github.com/e6qu/zzira/internal/store"
)

// Every work item command checks the project permission Jira checks for it.
// The project's scheme starts with Browse projects only; each step shows the
// command refused, grants the permission, and shows it allowed.
func TestWorkItemCommandsCheckProjectPermissions(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := store.Migrate(ctx, st.Pool); err != nil {
		t.Fatal(err)
	}
	actor, bystander := store.NewID("usr"), store.NewID("usr")
	ensureCommandTestActor(t, ctx, st, actor)
	ensureCommandTestActor(t, ctx, st, bystander)
	var admin string
	if err := st.Pool.QueryRow(ctx, `SELECT user_id FROM memberships WHERE workspace_id='ws_default' AND role='admin' ORDER BY user_id LIMIT 1`).Scan(&admin); err != nil {
		t.Skip("no workspace administrator to assign a scheme")
	}

	projectID := store.NewID("prj")
	key := "PE" + strings.ToUpper(projectID[len(projectID)-5:])
	if _, err := st.Pool.Exec(ctx, `INSERT INTO projects(id,workspace_id,key,name,workflow_id,lead_account_id) VALUES($1,'ws_default',$2,'Permission gate','wf_default',$3)`, projectID, key, admin); err != nil {
		t.Fatal(err)
	}
	scheme, err := st.CreatePermissionScheme(ctx, "ws_default", admin, "Permission gate "+key, "Browse only",
		[]store.PermissionGrantInput{{Permission: "BROWSE_PROJECTS", HolderType: "anyone"}})
	if err != nil {
		t.Fatal(err)
	}
	board, err := st.CreateBoard(ctx, admin, "ws_default", store.BoardCreate{Name: "Gate board", Type: "scrum", ProjectID: projectID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, statement := range []string{
			`DELETE FROM issue_links WHERE inward_id IN (SELECT id FROM issues WHERE project_id=$1) OR outward_id IN (SELECT id FROM issues WHERE project_id=$1)`,
			`DELETE FROM sprints WHERE board_id IN (SELECT id FROM boards WHERE project_id=$1)`,
			`DELETE FROM boards WHERE project_id=$1`,
			`DELETE FROM issues WHERE project_id=$1`,
			`DELETE FROM project_permission_schemes WHERE project_id=$1`,
			`DELETE FROM projects WHERE id=$1`,
		} {
			_, _ = st.Pool.Exec(ctx, statement, projectID)
		}
		_, _ = st.Pool.Exec(ctx, `DELETE FROM permission_scheme_grants WHERE scheme_id=$1`, scheme.ID)
		_, _ = st.Pool.Exec(ctx, `DELETE FROM permission_schemes WHERE id=$1`, scheme.ID)
		_, _ = st.Pool.Exec(ctx, `DELETE FROM memberships WHERE user_id = ANY($1)`, []string{actor, bystander})
		_, _ = st.Pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1)`, []string{actor, bystander})
	})
	if _, _, err := st.AssignPermissionScheme(ctx, "ws_default", admin, projectID, scheme.ID); err != nil {
		t.Fatal(err)
	}
	grant := func(permission, holderType, holder string) {
		t.Helper()
		if _, err := st.CreatePermissionGrant(ctx, "ws_default", admin, scheme.ID, store.PermissionGrantInput{Permission: permission, HolderType: holderType, HolderValue: holder}); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(err error, permission string) {
		t.Helper()
		var refusal *PermissionError
		if !errors.As(err, &refusal) || refusal.Permission != permission {
			t.Fatalf("got %v, want a %s refusal", err, permission)
		}
	}
	allowed := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	svc := &Service{Store: st}
	create := CreateIssueInput{ActorID: actor, WorkspaceID: "ws_default", ProjectIDOrKey: projectID, Summary: "gated", IssueTypeID: "it_task"}

	// Create issues, then Schedule issues for a due date.
	_, _, err = svc.CreateIssue(ctx, create)
	refused(err, "CREATE_ISSUES")
	// A portal customer raises a request without any project permission.
	customer := create
	customer.customerRequest = true
	_, _, err = svc.CreateIssue(ctx, customer)
	allowed(err)
	grant("CREATE_ISSUES", "anyone", "")
	dated := create
	dated.DueDate = "2030-01-01"
	_, _, err = svc.CreateIssue(ctx, dated)
	refused(err, "SCHEDULE_ISSUES")
	issue, _, err := svc.CreateIssue(ctx, create)
	allowed(err)
	other, _, err := svc.CreateIssue(ctx, create)
	allowed(err)

	// Edit issues.
	summary := "edited"
	edit := UpdateIssueInput{ActorID: actor, WorkspaceID: "ws_default", IssueIDOrKey: issue.ID, Summary: &summary}
	_, _, err = svc.UpdateIssue(ctx, edit)
	refused(err, "EDIT_ISSUES")
	grant("EDIT_ISSUES", "anyone", "")
	_, _, err = svc.UpdateIssue(ctx, edit)
	allowed(err)

	// Assign issues, and the assignee must be assignable.
	assign := UpdateIssueInput{ActorID: actor, WorkspaceID: "ws_default", IssueIDOrKey: issue.ID, AssigneeID: &bystander}
	_, _, err = svc.UpdateIssue(ctx, assign)
	refused(err, "ASSIGN_ISSUES")
	grant("ASSIGN_ISSUES", "anyone", "")
	_, _, err = svc.UpdateIssue(ctx, assign)
	if !errors.Is(err, ErrNotAssignable) {
		t.Fatalf("assigning someone who is not assignable = %v", err)
	}
	grant("ASSIGNABLE_USER", "user", bystander)
	_, _, err = svc.UpdateIssue(ctx, assign)
	allowed(err)

	// Transition issues, also when a board drag asks for a new column.
	_, _, err = svc.TransitionIssue(ctx, actor, "ws_default", issue.ID, "21")
	refused(err, "TRANSITION_ISSUES")
	grant("SCHEDULE_ISSUES", "anyone", "")
	refused(svc.MoveBoardIssue(ctx, actor, board, issue.ID, "", "", "st_inprogress"), "TRANSITION_ISSUES")
	grant("TRANSITION_ISSUES", "anyone", "")
	allowed(svc.MoveBoardIssue(ctx, actor, board, issue.ID, "", "", "st_inprogress"))
	moved, err := st.IssueByIDOrKey(ctx, "ws_default", issue.ID)
	allowed(err)
	if moved.Status.ID != "st_inprogress" {
		t.Fatalf("the drag left the status at %s", moved.Status.ID)
	}
	if err := svc.MoveBoardIssue(ctx, actor, board, issue.ID, other.ID, "", "st_done"); !errors.Is(err, store.ErrIssueConcurrentUpdate) {
		t.Fatalf("a drag with a neighbor in the wrong column = %v", err)
	}
	afterRefusal, err := st.IssueByIDOrKey(ctx, "ws_default", issue.ID)
	allowed(err)
	if afterRefusal.Status.ID != moved.Status.ID || afterRefusal.Rank != moved.Rank {
		t.Fatal("a refused rank move changed the issue")
	}
	// A move no transition makes is refused rather than written directly.
	board.Columns = append(board.Columns, models.BoardColumn{Name: "Unavailable", StatusIDs: []string{"st_missing"}})
	if err := svc.MoveBoardIssue(ctx, actor, board, issue.ID, "", "", "st_missing"); !errors.Is(err, ErrNoTransitionToStatus) {
		t.Fatalf("a drag to a status no transition reaches = %v", err)
	}
	// Older work items can have the same default rank. Their previous order
	// must survive when a card is dropped between them.
	last, _, err := svc.CreateIssue(ctx, create)
	allowed(err)
	_, err = st.Pool.Exec(ctx, `UPDATE issues SET rank='u' WHERE id=ANY($1)`, []string{other.ID, last.ID})
	allowed(err)
	allowed(svc.MoveBoardIssue(ctx, actor, board, issue.ID, last.ID, other.ID, "st_todo"))
	between, err := st.IssueByIDOrKey(ctx, "ws_default", issue.ID)
	allowed(err)
	first, err := st.IssueByIDOrKey(ctx, "ws_default", other.ID)
	allowed(err)
	if between.Status.ID != "st_todo" || !(first.Rank < between.Rank && between.Rank < "u") {
		t.Fatalf("split tied ranks yielded %q, %q, u with status %s", first.Rank, between.Rank, between.Status.ID)
	}
	doneColumn := board.ColumnOfStatus("st_done")
	board.Columns[doneColumn].StatusIDs = []string{"st_missing", "st_done"}
	allowed(svc.MoveBoardIssue(ctx, actor, board, last.ID, "", "", "st_done"))
	grouped, err := st.IssueByIDOrKey(ctx, "ws_default", last.ID)
	allowed(err)
	if grouped.Status.ID != "st_done" {
		t.Fatalf("a grouped column with an unavailable first status left the issue at %s", grouped.Status.ID)
	}

	// Link issues.
	_, _, err = svc.LinkIssue(ctx, actor, "ws_default", issue.ID, blocksLinkTypeID(t, svc), other.ID)
	refused(err, "LINK_ISSUES")
	grant("LINK_ISSUES", "anyone", "")
	_, _, err = svc.LinkIssue(ctx, actor, "ws_default", issue.ID, blocksLinkTypeID(t, svc), other.ID)
	allowed(err)

	// Manage watchers, for anyone but oneself.
	_, err = svc.SetWatcher(ctx, actor, "ws_default", issue.ID, bystander, true)
	refused(err, "MANAGE_WATCHERS")
	grant("MANAGE_WATCHERS", "anyone", "")
	_, err = svc.SetWatcher(ctx, actor, "ws_default", issue.ID, bystander, true)
	allowed(err)

	// Manage sprints, then planning needs Edit and Schedule issues (both held).
	_, err = svc.CreateSprint(ctx, actor, "ws_default", board.ID, "Gate sprint", "")
	refused(err, "MANAGE_SPRINTS_PERMISSION")
	grant("MANAGE_SPRINTS_PERMISSION", "anyone", "")
	sprint, err := svc.CreateSprint(ctx, actor, "ws_default", board.ID, "Gate sprint", "")
	allowed(err)
	allowed(svc.PlanIssue(ctx, actor, "ws_default", board.ID, issue.ID, sprint.ID, "", ""))
	if err := svc.PlanIssue(ctx, actor, "ws_default", board.ID, issue.ID, "", "missing", ""); !errors.Is(err, store.ErrIssueConcurrentUpdate) {
		t.Fatalf("moving to backlog with a missing neighbor = %v", err)
	}
	var stillInSprint bool
	allowed(st.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sprint_issues WHERE sprint_id=$1 AND issue_id=$2)`, sprint.ID, issue.ID).Scan(&stillInSprint))
	if !stillInSprint {
		t.Fatal("the rejected move removed the issue from its sprint")
	}
	_, err = st.Pool.Exec(ctx, `UPDATE issues SET rank='u' WHERE id=ANY($1)`, []string{other.ID, last.ID})
	allowed(err)
	allowed(svc.PlanIssue(ctx, actor, "ws_default", board.ID, issue.ID, "", last.ID, other.ID))
	backlog, err := st.BacklogIssues(ctx, board.ID, actor)
	allowed(err)
	lastIndex := -1
	for index, card := range backlog {
		if card.ID == last.ID {
			lastIndex = index
		}
	}
	if lastIndex < 2 || backlog[lastIndex-1].ID != issue.ID || backlog[lastIndex-2].ID != other.ID {
		t.Fatal("the backlog move did not retain the neighboring cards' order")
	}
	allowed(svc.PlanIssue(ctx, actor, "ws_default", board.ID, other.ID, sprint.ID, "", ""))
	allowed(svc.PlanIssue(ctx, actor, "ws_default", board.ID, last.ID, sprint.ID, "", ""))
	_, err = st.Pool.Exec(ctx, `UPDATE sprint_issues SET rank='u' WHERE sprint_id=$1`, sprint.ID)
	allowed(err)
	allowed(svc.PlanIssue(ctx, actor, "ws_default", board.ID, issue.ID, sprint.ID, last.ID, other.ID))
	var sprintOrder []string
	allowed(st.Pool.QueryRow(ctx, `SELECT array_agg(issue_id ORDER BY rank COLLATE "C") FROM sprint_issues WHERE sprint_id=$1`, sprint.ID).Scan(&sprintOrder))
	if !slices.Equal(sprintOrder, []string{other.ID, issue.ID, last.ID}) {
		t.Fatalf("sprint order after inserting between tied cards = %v", sprintOrder)
	}

	// Modify reporter guards reporting work for someone else.
	reporter := create
	reporter.ReporterID = bystander
	_, _, err = svc.CreateIssue(ctx, reporter)
	refused(err, "MODIFY_REPORTER")
}
