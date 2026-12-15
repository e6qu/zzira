package store

import (
	"context"

	"github.com/e6qu/zzira/internal/models"
)

// FirstIssueType returns the seeded default issue type (V0 has exactly one).
// FirstIssueType is the site's default issue type for a new issue: the default
// issue type scheme's default, or its first standard type.
func (s *Store) FirstIssueType(ctx context.Context, workspaceID string) (*models.IssueType, error) {
	types, err := s.IssueTypesForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	var defaultID string
	_ = s.Pool.QueryRow(ctx, `SELECT COALESCE(default_issue_type_id,'') FROM issue_type_schemes WHERE workspace_id=$1 AND is_default`, workspaceID).Scan(&defaultID)
	for i := range types {
		if types[i].ID == defaultID {
			return &types[i], nil
		}
	}
	for i := range types {
		if !types[i].Subtask {
			return &types[i], nil
		}
	}
	return nil, ErrIssueMetadataNotFound
}

// IssueTypeByIDOrName resolves the ways a client names an issue type to the
// site's issue type.
func (s *Store) IssueTypeByIDOrName(ctx context.Context, workspaceID, idOrName string) (*models.IssueType, error) {
	t, err := s.IssueTypeInWorkspace(ctx, workspaceID, idOrName)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// PriorityByIDOrName resolves the ways a client names a priority to the
// site's priority.
func (s *Store) PriorityByIDOrName(ctx context.Context, workspaceID, idOrName string) (*models.Priority, error) {
	p, err := s.PriorityInWorkspace(ctx, workspaceID, idOrName)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// DefaultProject returns the seeded demo project (V0 has exactly one).
func (s *Store) DefaultProject(ctx context.Context) (*models.Project, error) {
	return scanProject(s.Pool.QueryRow(ctx, `SELECT `+projectSelectColumns+` FROM projects WHERE lifecycle_state='ACTIVE' ORDER BY id LIMIT 1`))
}

// DefaultProjectInWorkspace returns the workspace's first project. Web flows
// must use this scoped lookup rather than the administrative global helper.
func (s *Store) DefaultProjectInWorkspace(ctx context.Context, workspaceID string) (*models.Project, error) {
	return scanProject(s.Pool.QueryRow(ctx, `SELECT `+projectSelectColumns+` FROM projects WHERE workspace_id=$1 AND lifecycle_state='ACTIVE' ORDER BY key LIMIT 1`, workspaceID))
}

// StatusByID returns one status (transitions beans, diff display names).
func (s *Store) StatusByID(ctx context.Context, id string) (models.Status, error) {
	var st models.Status
	err := s.Pool.QueryRow(ctx, `SELECT id,name,description,category,COALESCE(project_id,''),workspace_id IS NULL,jira_id FROM statuses WHERE id=$1 OR jira_id::text=$1`, id).
		Scan(&st.ID, &st.Name, &st.Description, &st.Category, &st.ProjectID, &st.Protected, &st.JiraID)
	return st, err
}

// StatusByIDForProject resolves a status only when its ownership makes it
// available to the project.
func (s *Store) StatusByIDForProject(ctx context.Context, id, projectID string) (models.Status, error) {
	var status models.Status
	err := s.Pool.QueryRow(ctx, `
		SELECT st.id,st.name,st.description,st.category,COALESCE(st.project_id,''),st.workspace_id IS NULL,st.jira_id
		FROM statuses st JOIN projects p ON p.id=$2
		WHERE (st.id=$1 OR st.jira_id::text=$1) AND (st.workspace_id IS NULL OR st.workspace_id=p.workspace_id)
		  AND (st.project_id IS NULL OR st.project_id=p.id)`, id, projectID).
		Scan(&status.ID, &status.Name, &status.Description, &status.Category, &status.ProjectID, &status.Protected, &status.JiraID)
	return status, err
}

// IssuesByProject lists a project's issues, newest activity first (V0 navigator-lite),
// filtered to issues the user may see.
func (s *Store) IssuesByProject(ctx context.Context, workspaceID, projectID, userID string) ([]*models.Issue, error) {
	rows, err := s.Pool.Query(ctx, issueJoin+`
		WHERE i.workspace_id=$1 AND i.project_id=$2 AND `+VisibleIssuePredicate("i", "$3")+` ORDER BY i.updated_seq DESC LIMIT 200`,
		workspaceID, projectID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*models.Issue
	for rows.Next() {
		i, err := scanIssue(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// IssueCountByProject returns the complete visible count for a project. It is
// intentionally separate from IssuesByProject, whose 200-row cap is for list
// rendering and must not leak into directory totals.
func (s *Store) IssueCountByProject(ctx context.Context, workspaceID, projectID, userID string) (int, error) {
	var count int
	err := s.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM issues i
		WHERE i.workspace_id=$1 AND i.project_id=$2 AND `+VisibleIssuePredicate("i", "$3"),
		workspaceID, projectID, userID).Scan(&count)
	return count, err
}

// DirectoryIssueCounts keeps the directory's counts complete while resolving
// issue visibility once for the set of displayed projects.
func (s *Store) DirectoryIssueCounts(ctx context.Context, workspaceID, userID string, projectIDs []string) (map[string]int, error) {
	counts := make(map[string]int, len(projectIDs))
	if len(projectIDs) == 0 {
		return counts, nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT i.project_id, count(*) FROM issues i
		WHERE i.workspace_id=$1 AND i.project_id=ANY($3) AND `+VisibleIssuePredicate("i", "$2")+`
		GROUP BY i.project_id`, workspaceID, userID, projectIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, err
		}
		counts[id] = count
	}
	return counts, rows.Err()
}

// IssuesAssignedToUser and IssuesReportedByUser power workspace-scoped profile
// pages while preserving the viewer's issue-security boundary.
func (s *Store) IssuesAssignedToUser(ctx context.Context, workspaceID, targetUserID, viewerUserID string) ([]*models.Issue, error) {
	rows, err := s.Pool.Query(ctx, issueJoin+`
		WHERE i.workspace_id=$1 AND i.assignee_id=$2 AND `+VisibleIssuePredicate("i", "$3")+`
		ORDER BY i.updated_seq DESC LIMIT 50`, workspaceID, targetUserID, viewerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*models.Issue
	for rows.Next() {
		issue, err := scanIssue(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, issue)
	}
	return out, rows.Err()
}

func (s *Store) IssuesReportedByUser(ctx context.Context, workspaceID, targetUserID, viewerUserID string) ([]*models.Issue, error) {
	rows, err := s.Pool.Query(ctx, issueJoin+`
		WHERE i.workspace_id=$1 AND i.reporter_id=$2 AND `+VisibleIssuePredicate("i", "$3")+`
		ORDER BY i.updated_seq DESC LIMIT 50`, workspaceID, targetUserID, viewerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*models.Issue
	for rows.Next() {
		issue, err := scanIssue(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, issue)
	}
	return out, rows.Err()
}

// Priorities lists the site's priorities in the site's order.
func (s *Store) Priorities(ctx context.Context, workspaceID string) ([]*models.Priority, error) {
	priorities, err := s.PrioritiesForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]*models.Priority, len(priorities))
	for i := range priorities {
		out[i] = &priorities[i]
	}
	return out, nil
}

// AllStatuses lists the status registry.
func (s *Store) AllStatuses(ctx context.Context) ([]models.Status, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,name,description,category,COALESCE(project_id,''),workspace_id IS NULL,jira_id FROM statuses ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.Status
	for rows.Next() {
		var st models.Status
		if err := rows.Scan(&st.ID, &st.Name, &st.Description, &st.Category, &st.ProjectID, &st.Protected, &st.JiraID); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// StatusesForWorkspace returns built-ins and global custom statuses. Project
// statuses require an explicit project selector and never enter global editors.
func (s *Store) StatusesForWorkspace(ctx context.Context, workspaceID string) ([]models.Status, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id,name,description,category,COALESCE(project_id,''),workspace_id IS NULL,jira_id
		FROM statuses WHERE workspace_id IS NULL OR (workspace_id=$1 AND project_id IS NULL)
		ORDER BY CASE category WHEN 'new' THEN 1 WHEN 'indeterminate' THEN 2 ELSE 3 END,lower(name),id`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.Status
	for rows.Next() {
		var status models.Status
		if err := rows.Scan(&status.ID, &status.Name, &status.Description, &status.Category, &status.ProjectID, &status.Protected, &status.JiraID); err != nil {
			return nil, err
		}
		out = append(out, status)
	}
	return out, rows.Err()
}

// StatusesForProject returns statuses valid for work in one project.
func (s *Store) StatusesForProject(ctx context.Context, workspaceID, projectID string, includeGlobal bool) ([]models.Status, error) {
	globalClause := ""
	if includeGlobal {
		globalClause = " OR project_id IS NULL"
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id,name,description,category,COALESCE(project_id,''),workspace_id IS NULL,jira_id
		FROM statuses WHERE (workspace_id IS NULL OR workspace_id=$1) AND (project_id=$2`+globalClause+`)
		ORDER BY CASE category WHEN 'new' THEN 1 WHEN 'indeterminate' THEN 2 ELSE 3 END,lower(name),id`, workspaceID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.Status
	for rows.Next() {
		var status models.Status
		if err := rows.Scan(&status.ID, &status.Name, &status.Description, &status.Category, &status.ProjectID, &status.Protected, &status.JiraID); err != nil {
			return nil, err
		}
		out = append(out, status)
	}
	return out, rows.Err()
}

// StatusesForAdministration includes every status owned by one workspace.
func (s *Store) StatusesForAdministration(ctx context.Context, workspaceID string) ([]models.Status, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id,name,description,category,COALESCE(project_id,''),workspace_id IS NULL,jira_id
		FROM statuses WHERE workspace_id IS NULL OR workspace_id=$1
		ORDER BY CASE category WHEN 'new' THEN 1 WHEN 'indeterminate' THEN 2 ELSE 3 END,lower(name),id`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.Status
	for rows.Next() {
		var status models.Status
		if err := rows.Scan(&status.ID, &status.Name, &status.Description, &status.Category, &status.ProjectID, &status.Protected, &status.JiraID); err != nil {
			return nil, err
		}
		out = append(out, status)
	}
	return out, rows.Err()
}

// DashboardStats powers the home dashboard: per-status counts, the caller's
// open assigned issues, and recent activity.
type DashboardStats struct {
	StatusCounts []struct {
		Status models.Status
		Count  int
		Share  int
	}
	MyOpenIssues int
	Assigned     []DashboardIssue
	Recent       []RecentActivity
}

type DashboardIssue struct {
	Key, Summary string
	Status       models.Status
}

type RecentActivity struct {
	ActorName string
	Summary   string
	Op        string
	IssueKey  string
	Created   string
	When      string
}

func (s *Store) DashboardData(ctx context.Context, workspaceID, userID string) (*DashboardStats, error) {
	stats := &DashboardStats{}
	rows, err := s.Pool.Query(ctx, `
		SELECT st.id, st.name, st.category, count(*),
		       count(*) FILTER (WHERE i.assignee_id=$2 AND st.category <> 'done')
		FROM issues i JOIN statuses st ON st.id = i.status_id
		WHERE i.workspace_id=$1 AND `+VisibleIssuePredicate("i", "$2")+`
		GROUP BY st.id, st.name, st.category
		ORDER BY CASE st.category WHEN 'new' THEN 1 WHEN 'indeterminate' THEN 2 ELSE 3 END, lower(st.name), st.id`, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var total int
	for rows.Next() {
		var sc struct {
			Status models.Status
			Count  int
			Share  int
		}
		var assigned int
		if err := rows.Scan(&sc.Status.ID, &sc.Status.Name, &sc.Status.Category, &sc.Count, &assigned); err != nil {
			return nil, err
		}
		stats.StatusCounts = append(stats.StatusCounts, sc)
		stats.MyOpenIssues += assigned
		total += sc.Count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range stats.StatusCounts {
		stats.StatusCounts[i].Share = int(100 * float64(stats.StatusCounts[i].Count) / float64(total))
	}
	if stats.MyOpenIssues > 0 {
		assigned, err := s.Pool.Query(ctx, `
			SELECT i.key,i.summary,st.id,st.name,st.category
			FROM issues i JOIN statuses st ON st.id=i.status_id
			WHERE i.workspace_id=$1 AND i.assignee_id=$2 AND st.category <> 'done'
			  AND `+VisibleIssuePredicate("i", "$2")+`
			ORDER BY i.updated_seq DESC,i.id LIMIT 8`, workspaceID, userID)
		if err != nil {
			return nil, err
		}
		defer assigned.Close()
		for assigned.Next() {
			var issue DashboardIssue
			if err := assigned.Scan(&issue.Key, &issue.Summary, &issue.Status.ID, &issue.Status.Name, &issue.Status.Category); err != nil {
				return nil, err
			}
			stats.Assigned = append(stats.Assigned, issue)
		}
		if err := assigned.Err(); err != nil {
			return nil, err
		}
	}

	arows, err := s.Pool.Query(ctx, `
		SELECT a.op, COALESCE(u.display_name,''), i.key, i.summary,
		       to_char(a.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
		FROM actions a
		JOIN issues i ON i.id = a.entity_id AND i.workspace_id = a.workspace_id
		LEFT JOIN users u ON u.id = a.actor_id
		WHERE a.workspace_id=$1 AND a.entity_type='issue' AND a.op <> 'delete'
		  AND `+VisibleIssuePredicate("i", "$2")+`
		ORDER BY a.seq DESC LIMIT 10`, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	defer arows.Close()
	for arows.Next() {
		var ra RecentActivity
		if err := arows.Scan(&ra.Op, &ra.ActorName, &ra.IssueKey, &ra.Summary, &ra.Created); err != nil {
			return nil, err
		}
		stats.Recent = append(stats.Recent, ra)
	}
	return stats, arows.Err()
}
