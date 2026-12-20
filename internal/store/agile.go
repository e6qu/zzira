package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/e6qu/zzira/internal/jql"
	"github.com/e6qu/zzira/internal/lexorank"
	"github.com/e6qu/zzira/internal/models"
	"github.com/e6qu/zzira/internal/workflow"
)

var (
	ErrSprintValidation = errors.New("invalid sprint")
	ErrSprintConflict   = errors.New("sprint conflict")
	ErrBoardValidation  = errors.New("invalid board configuration")
)

type SprintUpdate struct {
	Name      string
	Goal      string
	State     string
	StartDate *time.Time
	EndDate   *time.Time
}

type BoardConfigurationUpdate struct {
	QuickFilters     []models.BoardQuickFilter
	SwimlaneStrategy string
	CardFields       []string
	// Columns are the board's columns in order, with the statuses each one
	// gathers and its work-in-progress limit.
	Columns []models.BoardColumn
	// Swimlanes are the named queries a board that groups by query uses, in
	// order. They are kept whichever strategy is chosen, so switching away
	// from queries and back does not lose them.
	Swimlanes []models.BoardSwimlane
	// FilterJQL and EstimationFieldID are the board's scope and its estimate,
	// both of which Jira lets a board administrator change after the board
	// exists. An empty EstimationFieldID means work items are counted.
	FilterJQL         string
	EstimationFieldID string
}

// SetIssueRank repositions a work item; status changes go through a workflow
// transition instead.
// Rank changes materialize but stay out of the changelog.
func (s *Store) SetIssueRank(ctx context.Context, actorID, workspaceID, issueID, rank string) (*models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := lockIssueProject(ctx, tx, workspaceID, issueID); err != nil {
		return nil, err
	}
	action, err := updateIssueRank(ctx, tx, actorID, workspaceID, issueID, rank)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return action, nil
}

func lockIssueProject(ctx context.Context, tx pgx.Tx, workspaceID, issueID string) (string, error) {
	var projectID string
	err := tx.QueryRow(ctx, `SELECT p.id FROM projects p JOIN issues i ON i.project_id=p.id WHERE i.workspace_id=$1 AND i.id=$2 FOR UPDATE OF p`, workspaceID, issueID).Scan(&projectID)
	return projectID, err
}

func updateIssueRank(ctx context.Context, tx pgx.Tx, actorID, workspaceID, issueID, rank string) (*models.Action, error) {
	if _, err := tx.Exec(ctx, `UPDATE issues SET rank=$3 WHERE id=$1 AND workspace_id=$2`, issueID, workspaceID, rank); err != nil {
		return nil, err
	}
	return appendIssueRank(ctx, tx, actorID, workspaceID, issueID)
}

func appendIssueRank(ctx context.Context, tx pgx.Tx, actorID, workspaceID, issueID string) (*models.Action, error) {
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, err
	}
	issue, err := scanIssue(tx.QueryRow(ctx, issueJoin+`WHERE i.workspace_id=$1 AND i.id=$2`, workspaceID, issueID))
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(models.IssueUpdatePayload{Issue: *issue})
	if err != nil {
		return nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityIssue, EntityID: issueID,
		Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, err
	}
	return action, nil
}

// BoardPosition places a card in a board column, or in backlog when StatusIDs
// is nil. BeforeID is the card after the drop and AfterID precedes the drop.
type BoardPosition struct {
	StatusIDs         []string
	BeforeID, AfterID string
}

// issuePositionRank runs while the project row is locked, so rank and status
// changes use the same ordering as the final write.
func issuePositionRank(ctx context.Context, tx pgx.Tx, actor string, issue *models.Issue, move BoardPosition) (string, error) {
	fetch := func(id string) (string, string, error) {
		var rank, key string
		err := tx.QueryRow(ctx, `SELECT i.rank,i.key FROM issues i WHERE i.project_id=$1 AND i.id=$3
			AND `+VisibleIssuePredicate("i", "$4")+`
			AND CASE WHEN $2::text[] IS NOT NULL THEN i.status_id=ANY($2) ELSE NOT EXISTS (
				SELECT 1 FROM sprint_issues si JOIN sprints s ON s.id=si.sprint_id
				WHERE si.issue_id=i.id AND s.state IN ('future','active')
			) END`, issue.ProjectID, move.StatusIDs, id, actor).Scan(&rank, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", fmt.Errorf("a neighboring card moved: %w", ErrIssueConcurrentUpdate)
		}
		return rank, key, err
	}
	var lo, hi, afterKey, beforeKey string
	var err error
	if move.AfterID != "" {
		if lo, afterKey, err = fetch(move.AfterID); err != nil {
			return "", err
		}
	}
	if move.BeforeID != "" {
		if hi, beforeKey, err = fetch(move.BeforeID); err != nil {
			return "", err
		}
	}
	// Filtered boards can hide cards between the anchors. Use the nearest
	// lower rank so another card in the project cannot already own the result.
	if hi != "" {
		if lo > hi || (lo == hi && afterKey >= beforeKey) {
			return "", fmt.Errorf("the neighboring cards changed order: %w", ErrIssueConcurrentUpdate)
		}
		tied := lo == hi
		err = tx.QueryRow(ctx, `SELECT COALESCE(max(rank COLLATE "C"),'') FROM issues
			WHERE project_id=$1 AND id<>$2 AND rank COLLATE "C"<$3`, issue.ProjectID, issue.ID, hi).Scan(&lo)
		if err == nil && tied {
			return splitTiedBoardRanks(ctx, tx, actor, issue, lo, hi, beforeKey)
		}
	} else if lo != "" {
		err = tx.QueryRow(ctx, `SELECT COALESCE(min(rank COLLATE "C"),'') FROM issues
			WHERE project_id=$1 AND id<>$2 AND rank COLLATE "C">$3`, issue.ProjectID, issue.ID, lo).Scan(&hi)
	} else {
		err = tx.QueryRow(ctx, `SELECT COALESCE(max(rank COLLATE "C"),'') FROM issues WHERE project_id=$1 AND id<>$2`, issue.ProjectID, issue.ID).Scan(&lo)
	}
	if err != nil {
		return "", err
	}
	rank, err := lexorank.Mid(lo, hi)
	if err != nil {
		return "", fmt.Errorf("rank: %w", err)
	}
	return rank, nil
}

// Existing issues may share the old default rank. Move only the part of
// that tied group above the insertion point, keeping the key order that
// readers saw and recording every affected rank for replicas.
func splitTiedBoardRanks(ctx context.Context, tx pgx.Tx, actor string, issue *models.Issue, lo, hi, beforeKey string) (string, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM issues WHERE project_id=$1 AND rank=$2 AND id<>$3
		AND key COLLATE "C"<$4 ORDER BY key COLLATE "C"`, issue.ProjectID, hi, issue.ID, beforeKey)
	if err != nil {
		return "", err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	placements := make([]string, len(ids)+1)
	if err := lexorank.Fill(placements, lo, hi); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE issues i SET rank=r.rank
		FROM unnest($1::text[],$2::text[]) r(id,rank) WHERE i.id=r.id`, ids, placements[:len(ids)]); err != nil {
		return "", err
	}
	for _, id := range ids {
		if _, err := appendIssueRank(ctx, tx, actor, issue.WorkspaceID, id); err != nil {
			return "", err
		}
	}
	return placements[len(ids)], nil
}

// ---- boards ----

const boardJoin = `
SELECT b.id, b.project_id, p.key, p.name, p.workspace_id, b.name, b.type, b.board_columns, b.filter_jql,
       b.quick_filters, b.swimlane_strategy, b.swimlanes, b.card_fields, b.jira_id, b.filter_jira_id,
       COALESCE(b.estimation_field_id,''), COALESCE(ef.name,''), COALESCE(b.source_filter_id,''), COALESCE(sf.jira_id,0), p.project_type_key
FROM boards b JOIN projects p ON p.id=b.project_id AND p.lifecycle_state='ACTIVE'
LEFT JOIN custom_fields ef ON ef.id=b.estimation_field_id
LEFT JOIN filters sf ON sf.id=b.source_filter_id
`

func scanBoard(row pgx.Row) (*models.Board, error) {
	b := &models.Board{}
	var quickFilters, columns, swimlanes []byte
	err := row.Scan(&b.ID, &b.ProjectID, &b.ProjectKey, &b.ProjectName, &b.WorkspaceID, &b.Name, &b.Type, &columns, &b.FilterJQL,
		&quickFilters, &b.SwimlaneStrategy, &swimlanes, &b.CardFields, &b.JiraID, &b.FilterJiraID,
		&b.EstimationFieldID, &b.EstimationFieldName, &b.SourceFilterID, &b.SourceFilterJiraID, &b.ProjectTypeKey)
	if err != nil {
		return b, err
	}
	if err := json.Unmarshal(quickFilters, &b.QuickFilters); err != nil {
		return b, fmt.Errorf("decode board quick filters: %w", err)
	}
	if err := json.Unmarshal(columns, &b.Columns); err != nil {
		return b, fmt.Errorf("decode board columns: %w", err)
	}
	if err := json.Unmarshal(swimlanes, &b.Swimlanes); err != nil {
		return b, fmt.Errorf("decode board swimlanes: %w", err)
	}
	return b, err
}

func (s *Store) BoardByID(ctx context.Context, id string) (*models.Board, error) {
	return scanBoard(s.Pool.QueryRow(ctx, boardJoin+`WHERE b.id=$1`, id))
}

// BoardByIDInWorkspace returns a board only when its project belongs to the
// requested workspace. Callers handling authenticated requests must use this
// lookup instead of the global administrative lookup above.
func (s *Store) BoardByIDInWorkspace(ctx context.Context, workspaceID, id string) (*models.Board, error) {
	return scanBoard(s.Pool.QueryRow(ctx, boardJoin+`WHERE (b.id=$1 OR b.jira_id::text=$1) AND p.workspace_id=$2`, id, workspaceID))
}

func (s *Store) BoardsByWorkspace(ctx context.Context, workspaceID string) ([]*models.Board, error) {
	rows, err := s.Pool.Query(ctx, boardJoin+`WHERE p.workspace_id=$1 ORDER BY b.name`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*models.Board
	for rows.Next() {
		b, err := scanBoard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// PrimaryBoardID returns the first board in the same order used by the
// project board list, without loading board configuration for a link.
func (s *Store) PrimaryBoardID(ctx context.Context, workspaceID, projectID string) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `
		SELECT b.id FROM boards b JOIN projects p ON p.id=b.project_id
		WHERE p.workspace_id=$1 AND p.id=$2 AND p.lifecycle_state='ACTIVE'
		ORDER BY b.name,b.id LIMIT 1`, workspaceID, projectID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

type ProjectBoardSummary struct {
	PrimaryID string
	Count     int
}

func (s *Store) ProjectBoardSummaries(ctx context.Context, workspaceID string, projectIDs []string) (map[string]ProjectBoardSummary, error) {
	summaries := make(map[string]ProjectBoardSummary, len(projectIDs))
	if len(projectIDs) == 0 {
		return summaries, nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT b.project_id, (array_agg(b.id ORDER BY b.name,b.id))[1], count(*)
		FROM boards b JOIN projects p ON p.id=b.project_id
		WHERE p.workspace_id=$1 AND p.lifecycle_state='ACTIVE' AND p.id=ANY($2)
		GROUP BY b.project_id`, workspaceID, projectIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var summary ProjectBoardSummary
		if err := rows.Scan(&id, &summary.PrimaryID, &summary.Count); err != nil {
			return nil, err
		}
		summaries[id] = summary
	}
	return summaries, rows.Err()
}

func boardFilterQuery(board *models.Board, selectedQuickFilters []string, assignee string) (*jql.Query, error) {
	terms := make([]jql.Node, 0, len(selectedQuickFilters)+2)
	if strings.TrimSpace(board.FilterJQL) != "" {
		query, err := jql.Parse(board.FilterJQL)
		if err != nil {
			return nil, fmt.Errorf("%w: board filter: %v", ErrBoardValidation, err)
		}
		terms = append(terms, query.Root)
	}
	quickFilters := make(map[string]models.BoardQuickFilter, len(board.QuickFilters))
	for _, filter := range board.QuickFilters {
		quickFilters[filter.ID] = filter
	}
	seen := map[string]bool{}
	for _, id := range selectedQuickFilters {
		if seen[id] {
			continue
		}
		seen[id] = true
		filter, ok := quickFilters[id]
		if !ok {
			return nil, fmt.Errorf("%w: quick filter %q does not exist", ErrBoardValidation, id)
		}
		query, err := jql.Parse(filter.JQL)
		if err != nil {
			return nil, fmt.Errorf("%w: quick filter %q: %v", ErrBoardValidation, filter.Name, err)
		}
		terms = append(terms, query.Root)
	}
	switch assignee {
	case "":
	case "unassigned":
		terms = append(terms, jql.Clause{Field: "assignee", Op: "empty"})
	default:
		terms = append(terms, jql.Clause{Field: "assignee", Op: "=", Values: []string{assignee}})
	}
	var root jql.Node = jql.Text{Value: ""}
	if len(terms) == 1 {
		root = terms[0]
	} else if len(terms) > 1 {
		root = jql.And{Terms: terms}
	}
	return &jql.Query{Root: root}, nil
}

// BoardIssues returns the board's issues ordered by status column then rank,
// filtered to issues the user may see and by the board's base filter.
func (s *Store) BoardIssues(ctx context.Context, boardID, userID string) (map[string][]*models.Issue, error) {
	return s.BoardIssuesFiltered(ctx, boardID, userID, nil, "")
}

// BoardIssuesFiltered applies selected quick filters and an optional assignee
// on top of the board's base filter. Multiple quick filters are combined with
// AND, matching Jira's board control behavior.
func (s *Store) BoardIssuesFiltered(ctx context.Context, boardID, userID string, selectedQuickFilters []string, assignee string) (map[string][]*models.Issue, error) {
	board, err := s.BoardByID(ctx, boardID)
	if err != nil {
		return nil, err
	}
	return s.boardIssues(ctx, board, userID, selectedQuickFilters, assignee, nil)
}

// BoardIssuesForMove resolves just the card and its proposed neighbors using
// the same board filter and issue visibility as the page.
func (s *Store) BoardIssuesForMove(ctx context.Context, board *models.Board, userID string, ids []string) (map[string]*models.Issue, error) {
	columns, err := s.boardIssues(ctx, board, userID, nil, "", ids)
	if err != nil {
		return nil, err
	}
	issues := make(map[string]*models.Issue, len(ids))
	for _, column := range columns {
		for _, issue := range column {
			issues[issue.ID] = issue
		}
	}
	return issues, nil
}

func (s *Store) boardIssues(ctx context.Context, board *models.Board, userID string, selectedQuickFilters []string, assignee string, ids []string) (map[string][]*models.Issue, error) {
	query, err := boardFilterQuery(board, selectedQuickFilters, assignee)
	if err != nil {
		return nil, err
	}
	if err := s.ExpandAppJQL(ctx, board.WorkspaceID, query); err != nil {
		return nil, err
	}
	resolver, err := s.JQLResolver(ctx, board.WorkspaceID)
	if err != nil {
		return nil, err
	}
	compiled := jql.CompileAt(query, userID, resolver, 3)
	if compiled.Err != nil {
		return nil, compiled.Err
	}
	args := []any{board.ProjectID, userID}
	args = append(args, compiled.Args...)
	byID := ""
	if ids != nil {
		args = append(args, ids)
		byID = fmt.Sprintf(" AND i.id=ANY($%d)", len(args))
	}
	rows, err := s.Pool.Query(ctx, searchSelect+" "+issueJoinTables()+`
		WHERE i.project_id=$1 AND `+VisibleIssuePredicate("i", "$2")+` AND (`+compiled.Where+`)`+byID+`
		ORDER BY i.rank COLLATE "C", i.key COLLATE "C"`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]*models.Issue{}
	for _, st := range board.StatusIDs() {
		out[st] = []*models.Issue{}
	}
	for rows.Next() {
		i, err := scanIssue(rows)
		if err != nil {
			return nil, err
		}
		if _, ok := out[i.Status.ID]; ok {
			out[i.Status.ID] = append(out[i.Status.ID], i)
		}
	}
	return out, rows.Err()
}

func validBoardFilterID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

// normalizeBoardConfiguration checks a board configuration and puts it in the
// shape the store keeps. availableStatuses are the statuses the board's
// project offers: every column status must be one of them, no status may
// stand in two columns, and a board must keep at least one column or it would
// show nothing.
// boardSwimlaneStrategies are the groupings a board offers. A work item
// carries one parent link, but its work type carries the hierarchy level that
// says what that parent is, so a story is told from the epic above it by the
// level rather than by a second link.
var boardSwimlaneStrategies = map[string]bool{
	"none": true, "assignee": true, "epic": true, "stories": true, "project": true, "query": true,
}

func normalizeBoardConfiguration(input BoardConfigurationUpdate, availableStatuses []string, validate func(*jql.Query) error) (BoardConfigurationUpdate, error) {
	if !boardSwimlaneStrategies[input.SwimlaneStrategy] {
		return input, fmt.Errorf("%w: swimlanes group by none, assignee, epic, stories, project or query", ErrBoardValidation)
	}
	if len(input.Swimlanes) > 20 {
		return input, fmt.Errorf("%w: boards support at most 20 swimlane queries", ErrBoardValidation)
	}
	lanes := make([]models.BoardSwimlane, 0, len(input.Swimlanes))
	for index := range input.Swimlanes {
		lane := input.Swimlanes[index]
		lane.Name = strings.TrimSpace(lane.Name)
		lane.JQL = strings.TrimSpace(lane.JQL)
		if lane.Name == "" && lane.JQL == "" {
			continue
		}
		if lane.Name == "" || utf8.RuneCountInString(lane.Name) > 64 {
			return input, fmt.Errorf("%w: swimlane names are required and cannot exceed 64 characters", ErrBoardValidation)
		}
		if lane.JQL == "" || utf8.RuneCountInString(lane.JQL) > 2000 {
			return input, fmt.Errorf("%w: swimlane JQL is required and cannot exceed 2000 characters", ErrBoardValidation)
		}
		query, err := jql.Parse(lane.JQL)
		if err != nil {
			return input, fmt.Errorf("%w: %s: %v", ErrBoardValidation, lane.Name, err)
		}
		if validate != nil {
			if err := validate(query); err != nil {
				return input, fmt.Errorf("%w: %s: %v", ErrBoardValidation, lane.Name, err)
			}
		} else if err := jql.Compile(query, "validation-user", jql.DefaultResolver()).Err; err != nil {
			return input, fmt.Errorf("%w: %s: %v", ErrBoardValidation, lane.Name, err)
		}
		lane.Position = len(lanes)
		lanes = append(lanes, lane)
	}
	input.Swimlanes = lanes
	// A board cannot group by a query it does not have.
	if input.SwimlaneStrategy == "query" && len(input.Swimlanes) == 0 {
		return input, fmt.Errorf("%w: grouping by query needs at least one swimlane query", ErrBoardValidation)
	}
	if len(input.QuickFilters) > 20 {
		return input, fmt.Errorf("%w: boards support at most 20 quick filters", ErrBoardValidation)
	}
	seenFilterIDs := map[string]bool{}
	for index := range input.QuickFilters {
		filter := &input.QuickFilters[index]
		filter.ID = strings.TrimSpace(filter.ID)
		filter.Name = strings.TrimSpace(filter.Name)
		filter.Description = strings.TrimSpace(filter.Description)
		filter.JQL = strings.TrimSpace(filter.JQL)
		if filter.ID == "" {
			filter.ID = NewID("qf")
		}
		if !validBoardFilterID(filter.ID) || seenFilterIDs[filter.ID] {
			return input, fmt.Errorf("%w: quick filter IDs must be unique letters, numbers, dashes, or underscores", ErrBoardValidation)
		}
		seenFilterIDs[filter.ID] = true
		if filter.Name == "" || utf8.RuneCountInString(filter.Name) > 64 {
			return input, fmt.Errorf("%w: quick filter names are required and cannot exceed 64 characters", ErrBoardValidation)
		}
		if filter.JQL == "" || utf8.RuneCountInString(filter.JQL) > 2000 {
			return input, fmt.Errorf("%w: quick filter JQL is required and cannot exceed 2000 characters", ErrBoardValidation)
		}
		if utf8.RuneCountInString(filter.Description) > 255 {
			return input, fmt.Errorf("%w: quick filter descriptions cannot exceed 255 characters", ErrBoardValidation)
		}
		query, err := jql.Parse(filter.JQL)
		if err != nil {
			return input, fmt.Errorf("%w: %s: %v", ErrBoardValidation, filter.Name, err)
		}
		var validationErr error
		if validate != nil {
			validationErr = validate(query)
		} else {
			validationErr = jql.Compile(query, "validation-user", jql.DefaultResolver()).Err
		}
		if validationErr != nil {
			return input, fmt.Errorf("%w: %s: %v", ErrBoardValidation, filter.Name, validationErr)
		}
		filter.Position = index
	}
	allowedFields := map[string]bool{"priority": true, "assignee": true, "labels": true}
	seenFields := map[string]bool{}
	cardFields := make([]string, 0, len(input.CardFields))
	for _, field := range input.CardFields {
		if !allowedFields[field] {
			return input, fmt.Errorf("%w: unsupported card field %q", ErrBoardValidation, field)
		}
		if seenFields[field] {
			return input, fmt.Errorf("%w: card fields must be unique", ErrBoardValidation)
		}
		seenFields[field] = true
		cardFields = append(cardFields, field)
	}
	if len(cardFields) > 3 {
		return input, fmt.Errorf("%w: cards support at most three optional fields", ErrBoardValidation)
	}
	input.CardFields = cardFields
	allowedStatuses := make(map[string]bool, len(availableStatuses))
	for _, id := range availableStatuses {
		allowedStatuses[id] = true
	}
	if len(input.Columns) == 0 {
		return input, fmt.Errorf("%w: a board needs at least one column", ErrBoardValidation)
	}
	if len(input.Columns) > 20 {
		return input, fmt.Errorf("%w: boards support at most 20 columns", ErrBoardValidation)
	}
	columns := make([]models.BoardColumn, 0, len(input.Columns))
	placed := map[string]bool{}
	for _, column := range input.Columns {
		column.Name = strings.TrimSpace(column.Name)
		if column.Name == "" || utf8.RuneCountInString(column.Name) > 64 {
			return input, fmt.Errorf("%w: column names are required and cannot exceed 64 characters", ErrBoardValidation)
		}
		if column.Limit < 0 || column.Limit > 999 {
			return input, fmt.Errorf("%w: column limits must be between 1 and 999, or 0 for no limit", ErrBoardValidation)
		}
		statuses := make([]string, 0, len(column.StatusIDs))
		for _, statusID := range column.StatusIDs {
			if !allowedStatuses[statusID] {
				return input, fmt.Errorf("%w: a column references a status this project does not use", ErrBoardValidation)
			}
			// A status in two columns would put the same work item in both,
			// and the board would count it twice.
			if placed[statusID] {
				return input, fmt.Errorf("%w: a status can stand in one column only", ErrBoardValidation)
			}
			placed[statusID] = true
			statuses = append(statuses, statusID)
		}
		column.StatusIDs = statuses
		columns = append(columns, column)
	}
	input.Columns = columns
	if utf8.RuneCountInString(input.FilterJQL) > 2000 {
		return input, fmt.Errorf("%w: the board filter cannot exceed 2000 characters", ErrBoardValidation)
	}
	// An empty filter is a board that shows everything in its project, which
	// is what a board created without one has always done.
	input.FilterJQL = strings.TrimSpace(input.FilterJQL)
	if input.FilterJQL != "" {
		query, err := jql.Parse(input.FilterJQL)
		if err != nil {
			return input, fmt.Errorf("%w: board filter: %v", ErrBoardValidation, err)
		}
		if validate != nil {
			if err := validate(query); err != nil {
				return input, fmt.Errorf("%w: board filter: %v", ErrBoardValidation, err)
			}
		} else if err := jql.Compile(query, "validation-user", jql.DefaultResolver()).Err; err != nil {
			return input, fmt.Errorf("%w: board filter: %v", ErrBoardValidation, err)
		}
	}
	return input, nil
}

// UpdateBoardConfiguration stores board-level planning controls and emits a
// board action so connected replicas observe the same configuration.
func (s *Store) UpdateBoardConfiguration(ctx context.Context, actorID, workspaceID, boardID string, input BoardConfigurationUpdate) (*models.Board, *models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	board, err := scanBoard(tx.QueryRow(ctx, boardJoin+`WHERE b.id=$1 AND p.workspace_id=$2 FOR UPDATE OF b`, boardID, workspaceID))
	if err != nil {
		return nil, nil, err
	}
	resolver, err := s.JQLResolver(ctx, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	// Columns may take any status the project's workflows use, not only the
	// ones the board already shows, or a column could never gain a status.
	available, err := s.StatusesForProject(ctx, workspaceID, board.ProjectID, true)
	if err != nil {
		return nil, nil, err
	}
	availableIDs := make([]string, 0, len(available))
	for _, status := range available {
		availableIDs = append(availableIDs, status.ID)
	}
	input, err = normalizeBoardConfiguration(input, availableIDs, func(query *jql.Query) error {
		if err := s.ExpandAppJQL(ctx, workspaceID, query); err != nil {
			return err
		}
		return jql.Compile(query, "validation-user", resolver).Err
	})
	if err != nil {
		return nil, nil, err
	}
	// A quick filter keeps the id clients know it by; a new one takes the next id.
	knownIDs := map[string]int64{}
	for _, existing := range board.QuickFilters {
		knownIDs[existing.ID] = existing.JiraID
	}
	for index := range input.QuickFilters {
		filter := &input.QuickFilters[index]
		if known := knownIDs[filter.ID]; known != 0 {
			filter.JiraID = known
		}
		if filter.JiraID == 0 {
			if err := tx.QueryRow(ctx, `SELECT nextval('jira_quick_filter_id')`).Scan(&filter.JiraID); err != nil {
				return nil, nil, err
			}
		}
	}
	quickFilters, err := json.Marshal(input.QuickFilters)
	if err != nil {
		return nil, nil, err
	}
	columns, err := json.Marshal(input.Columns)
	if err != nil {
		return nil, nil, err
	}
	swimlanes, err := json.Marshal(input.Swimlanes)
	if err != nil {
		return nil, nil, err
	}
	// An empty estimation field means the board counts work items, which is
	// how a scrum board without a chosen field already behaved.
	var estimation any
	if input.EstimationFieldID != "" {
		var known bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM custom_fields
			WHERE id=$1 AND workspace_id=$2 AND type='number')`, input.EstimationFieldID, workspaceID).Scan(&known); err != nil {
			return nil, nil, err
		}
		if !known {
			return nil, nil, fmt.Errorf("%w: the estimate must be a number field of this site", ErrBoardValidation)
		}
		estimation = input.EstimationFieldID
	}
	if _, err := tx.Exec(ctx, `
		UPDATE boards
		SET quick_filters=$2, swimlane_strategy=$3, card_fields=$4, board_columns=$5, filter_jql=$6, estimation_field_id=$7, swimlanes=$8
		WHERE id=$1`, boardID, quickFilters, input.SwimlaneStrategy, input.CardFields, columns,
		input.FilterJQL, estimation, swimlanes); err != nil {
		return nil, nil, err
	}
	board.QuickFilters = input.QuickFilters
	board.SwimlaneStrategy = input.SwimlaneStrategy
	board.Swimlanes = input.Swimlanes
	board.CardFields = input.CardFields
	board.Columns = input.Columns
	board.FilterJQL = input.FilterJQL
	board.EstimationFieldID = input.EstimationFieldID
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	payload, err := json.Marshal(models.BoardUpsertPayload{Board: *board})
	if err != nil {
		return nil, nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityBoard, EntityID: boardID,
		Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return board, action, nil
}

// ---- sprints ----

func (s *Store) CreateSprint(ctx context.Context, actorID, workspaceID, boardID, name, goal string) (*models.Sprint, *models.Action, error) {
	name = strings.TrimSpace(name)
	goal = strings.TrimSpace(goal)
	if name == "" {
		return nil, nil, fmt.Errorf("%w: a sprint name is required", ErrSprintValidation)
	}
	if utf8.RuneCountInString(name) > 255 {
		return nil, nil, fmt.Errorf("%w: sprint names cannot exceed 255 characters", ErrSprintValidation)
	}
	if utf8.RuneCountInString(goal) > 2000 {
		return nil, nil, fmt.Errorf("%w: sprint goals cannot exceed 2000 characters", ErrSprintValidation)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var boardExists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM boards b JOIN projects p ON p.id=b.project_id
			WHERE b.id=$1 AND p.workspace_id=$2
		)`, boardID, workspaceID).Scan(&boardExists); err != nil {
		return nil, nil, err
	}
	if !boardExists {
		return nil, nil, fmt.Errorf("board %q does not belong to workspace %q", boardID, workspaceID)
	}
	id := NewID("spr")
	var sprintJiraID int64
	if err := tx.QueryRow(ctx,
		`INSERT INTO sprints (id, board_id, name, state, goal, position)
		 VALUES ($1,$2,$3,'future',$4,COALESCE((SELECT max(position)+1 FROM sprints WHERE board_id=$2),0)) RETURNING jira_id`,
		id, boardID, name, goal).Scan(&sprintJiraID); err != nil {
		return nil, nil, err
	}
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	sprint := &models.Sprint{ID: id, BoardID: boardID, Name: name, State: "future", Goal: goal, JiraID: sprintJiraID}
	_ = tx.QueryRow(ctx, `SELECT jira_id FROM boards WHERE id=$1`, boardID).Scan(&sprint.BoardJiraID)
	payload, err := json.Marshal(models.SprintUpsertPayload{Sprint: *sprint})
	if err != nil {
		return nil, nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntitySprint, EntityID: id,
		Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return sprint, action, nil
}

func (s *Store) SprintsByBoard(ctx context.Context, boardID string) ([]*models.Sprint, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT s.id, s.board_id, s.name, s.state,
		        COALESCE(to_char(start_date AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
		        COALESCE(to_char(end_date AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
		        s.goal, s.jira_id, (SELECT jira_id FROM boards WHERE id=s.board_id),
		        COALESCE(to_char(s.activated_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
		        COALESCE(to_char(s.completed_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
		        to_char(s.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"')
			 FROM sprints s WHERE s.board_id=$1 ORDER BY s.position, s.created_at, s.id`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*models.Sprint
	for rows.Next() {
		sp := &models.Sprint{}
		if err := rows.Scan(&sp.ID, &sp.BoardID, &sp.Name, &sp.State, &sp.StartDate, &sp.EndDate, &sp.Goal, &sp.JiraID, &sp.BoardJiraID, &sp.ActivatedDate, &sp.CompleteDate, &sp.CreatedDate); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

// UpdateSprint changes sprint metadata or advances its lifecycle. Sprint state
// is monotonic: future -> active -> closed. A board may only have one active
// sprint because ZZIRA does not expose Jira's parallel-sprints setting.
func (s *Store) UpdateSprint(ctx context.Context, actorID, workspaceID, sprintID string, input SprintUpdate) (*models.Sprint, *models.Action, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Goal = strings.TrimSpace(input.Goal)
	if input.Name == "" {
		return nil, nil, fmt.Errorf("%w: a sprint name is required", ErrSprintValidation)
	}
	if utf8.RuneCountInString(input.Name) > 255 {
		return nil, nil, fmt.Errorf("%w: sprint names cannot exceed 255 characters", ErrSprintValidation)
	}
	if utf8.RuneCountInString(input.Goal) > 2000 {
		return nil, nil, fmt.Errorf("%w: sprint goals cannot exceed 2000 characters", ErrSprintValidation)
	}
	if input.State != "future" && input.State != "active" && input.State != "closed" {
		return nil, nil, fmt.Errorf("%w: state must be future, active, or closed", ErrSprintValidation)
	}
	if input.State == "active" {
		if input.StartDate == nil || input.EndDate == nil {
			return nil, nil, fmt.Errorf("%w: active sprints require start and end dates", ErrSprintValidation)
		}
		if !input.EndDate.After(*input.StartDate) {
			return nil, nil, fmt.Errorf("%w: the end date must be after the start date", ErrSprintValidation)
		}
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var boardID, currentState string
	var sprintJiraID, boardJiraID int64
	if err := tx.QueryRow(ctx, `
		SELECT s.board_id, s.state, s.jira_id, b.jira_id
		FROM sprints s
		JOIN boards b ON b.id=s.board_id
		JOIN projects p ON p.id=b.project_id
		WHERE s.id=$1 AND p.workspace_id=$2
		FOR UPDATE OF s, b`, sprintID, workspaceID).Scan(&boardID, &currentState, &sprintJiraID, &boardJiraID); err != nil {
		return nil, nil, err
	}
	allowed := input.State == currentState ||
		(currentState == "future" && input.State == "active") ||
		(currentState == "active" && input.State == "closed")
	if !allowed {
		return nil, nil, fmt.Errorf("%w: sprint state cannot move from %s to %s", ErrSprintValidation, currentState, input.State)
	}
	if input.State == "active" && currentState != "active" {
		// A board runs one sprint at a time unless the site turns on parallel
		// sprints, which is how Jira Software gates them.
		configuration, cfgErr := s.JiraSiteConfiguration(ctx, workspaceID)
		if cfgErr != nil {
			return nil, nil, cfgErr
		}
		if !configuration.ParallelSprintsEnabled {
			var anotherActive bool
			if err := tx.QueryRow(ctx,
				`SELECT EXISTS(SELECT 1 FROM sprints WHERE board_id=$1 AND state='active' AND id<>$2)`,
				boardID, sprintID).Scan(&anotherActive); err != nil {
				return nil, nil, err
			}
			if anotherActive {
				return nil, nil, fmt.Errorf("%w: complete the active sprint before starting another", ErrSprintConflict)
			}
		}
	}

	// The first activation and completion are stamped once and kept.
	var activatedAt, completedAt *time.Time
	if err := tx.QueryRow(ctx, `
		UPDATE sprints SET name=$2, goal=$3, state=$4, start_date=$5, end_date=$6,
		       activated_at=CASE WHEN $4 IN ('active','closed') THEN COALESCE(activated_at, now()) END,
		       completed_at=CASE WHEN $4='closed' THEN COALESCE(completed_at, now()) END
		WHERE id=$1
		RETURNING activated_at, completed_at`, sprintID, input.Name, input.Goal, input.State, input.StartDate, input.EndDate).Scan(&activatedAt, &completedAt); err != nil {
		return nil, nil, err
	}
	updated := &models.Sprint{ID: sprintID, BoardID: boardID, JiraID: sprintJiraID, BoardJiraID: boardJiraID, Name: input.Name, Goal: input.Goal, State: input.State}
	if activatedAt != nil {
		updated.ActivatedDate = activatedAt.UTC().Format(time.RFC3339)
	}
	if completedAt != nil {
		updated.CompleteDate = completedAt.UTC().Format(time.RFC3339)
	}
	if input.StartDate != nil {
		updated.StartDate = input.StartDate.UTC().Format(time.RFC3339)
	}
	if input.EndDate != nil {
		updated.EndDate = input.EndDate.UTC().Format(time.RFC3339)
	}
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	payload, err := json.Marshal(models.SprintUpsertPayload{Sprint: *updated, PreviousState: currentState})
	if err != nil {
		return nil, nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntitySprint, EntityID: sprintID,
		Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return updated, action, nil
}

func (s *Store) SprintByID(ctx context.Context, id string) (*models.Sprint, error) {
	return s.sprintByID(ctx, "WHERE s.id=$1", id)
}

// SprintByIDInWorkspace returns a sprint only when its board's project belongs
// to the requested workspace.
func (s *Store) SprintByIDInWorkspace(ctx context.Context, workspaceID, id string) (*models.Sprint, error) {
	return s.sprintByID(ctx, "JOIN boards b ON b.id=s.board_id JOIN projects p ON p.id=b.project_id WHERE (s.id=$1 OR s.jira_id::text=$1) AND p.workspace_id=$2", id, workspaceID)
}

func (s *Store) sprintByID(ctx context.Context, clause string, args ...any) (*models.Sprint, error) {
	sp := &models.Sprint{}
	err := s.Pool.QueryRow(ctx,
		`SELECT s.id, s.board_id, s.name, s.state,
		        COALESCE(to_char(s.start_date AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
		        COALESCE(to_char(s.end_date AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
		        s.goal, s.jira_id, (SELECT jira_id FROM boards WHERE id=s.board_id),
		        COALESCE(to_char(s.activated_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
		        COALESCE(to_char(s.completed_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
		        to_char(s.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"')
		 FROM sprints s `+clause, args...).
		Scan(&sp.ID, &sp.BoardID, &sp.Name, &sp.State, &sp.StartDate, &sp.EndDate, &sp.Goal, &sp.JiraID, &sp.BoardJiraID, &sp.ActivatedDate, &sp.CompleteDate, &sp.CreatedDate)
	if err != nil {
		return nil, err
	}
	return sp, nil
}

// NextSprintRank returns a rank after the sprint's current final issue.
func (s *Store) NextSprintRank(ctx context.Context, sprintID string) (string, error) {
	var last string
	err := s.Pool.QueryRow(ctx,
		`SELECT rank FROM sprint_issues WHERE sprint_id=$1 ORDER BY rank COLLATE "C" DESC LIMIT 1`,
		sprintID).Scan(&last)
	if err != nil && err != pgx.ErrNoRows {
		return "", err
	}
	rank, err := lexorank.Mid(last, "")
	if err != nil {
		return "", fmt.Errorf("sprint rank: %w", err)
	}
	return rank, nil
}

// sprintPositionRank runs with the project locked, so two requests cannot
// both use the same gap or append position.
func sprintPositionRank(ctx context.Context, tx pgx.Tx, actor, workspaceID, sprintID, issueID, beforeID, afterID string) (string, error) {
	fetch := func(id string) (string, string, error) {
		if id == "" || id == issueID {
			return "", "", nil
		}
		var rank, key string
		err := tx.QueryRow(ctx, `SELECT si.rank,i.key FROM sprint_issues si JOIN issues i ON i.id=si.issue_id
			WHERE si.sprint_id=$1 AND si.issue_id=$2 AND `+VisibleIssuePredicate("i", "$3"), sprintID, id, actor).Scan(&rank, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", fmt.Errorf("a neighboring card is no longer in this sprint: %w", ErrIssueConcurrentUpdate)
		}
		return rank, key, err
	}
	lo, afterKey, err := fetch(afterID)
	if err != nil {
		return "", err
	}
	hi, beforeKey, err := fetch(beforeID)
	if err != nil {
		return "", err
	}
	switch {
	case hi != "":
		if lo > hi || (lo == hi && afterKey >= beforeKey) {
			return "", fmt.Errorf("the neighboring cards changed order: %w", ErrIssueConcurrentUpdate)
		}
		tied := lo == hi
		err = tx.QueryRow(ctx, `SELECT COALESCE(max(rank COLLATE "C"),'') FROM sprint_issues
			WHERE sprint_id=$1 AND issue_id<>$2 AND rank COLLATE "C"<$3`, sprintID, issueID, hi).Scan(&lo)
		if err == nil && tied {
			return splitTiedSprintRanks(ctx, tx, actor, workspaceID, sprintID, issueID, lo, hi, beforeKey)
		}
	case lo != "":
		err = tx.QueryRow(ctx, `SELECT COALESCE(min(rank COLLATE "C"),'') FROM sprint_issues
			WHERE sprint_id=$1 AND issue_id<>$2 AND rank COLLATE "C">$3`, sprintID, issueID, lo).Scan(&hi)
	default:
		err = tx.QueryRow(ctx, `SELECT COALESCE(max(rank COLLATE "C"),'') FROM sprint_issues
			WHERE sprint_id=$1 AND issue_id<>$2`, sprintID, issueID).Scan(&lo)
	}
	if err != nil {
		return "", err
	}
	return lexorank.Mid(lo, hi)
}

func splitTiedSprintRanks(ctx context.Context, tx pgx.Tx, actor, workspaceID, sprintID, issueID, lo, hi, beforeKey string) (string, error) {
	rows, err := tx.Query(ctx, `SELECT si.issue_id FROM sprint_issues si JOIN issues i ON i.id=si.issue_id
		WHERE si.sprint_id=$1 AND si.rank=$2 AND si.issue_id<>$3 AND i.key COLLATE "C"<$4
		ORDER BY i.key COLLATE "C"`, sprintID, hi, issueID, beforeKey)
	if err != nil {
		return "", err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	placements := make([]string, len(ids)+1)
	if err := lexorank.Fill(placements, lo, hi); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE sprint_issues si SET rank=r.rank
		FROM unnest($2::text[],$3::text[]) r(id,rank) WHERE si.sprint_id=$1 AND si.issue_id=r.id`, sprintID, ids, placements[:len(ids)]); err != nil {
		return "", err
	}
	for i, id := range ids {
		if _, err := appendSprintMembershipAction(ctx, tx, actor, workspaceID, sprintID, id, placements[i], false, false); err != nil {
			return "", err
		}
	}
	return placements[len(ids)], nil
}

// RankBacklogIssue removes open-sprint membership and writes the new project
// rank in one transaction. Closed sprint membership remains historical.
func (s *Store) RankBacklogIssue(ctx context.Context, actor, workspaceID string, issue *models.Issue, beforeID, afterID string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	projectID, err := lockIssueProject(ctx, tx, workspaceID, issue.ID)
	if err != nil {
		return err
	}
	if projectID != issue.ProjectID {
		return ErrIssueConcurrentUpdate
	}
	if err := lockPlanningIssue(ctx, tx, issue.ID); err != nil {
		return err
	}
	if beforeID == issue.ID {
		beforeID = ""
	}
	if afterID == issue.ID {
		afterID = ""
	}
	if err := removeIssueFromPlanning(ctx, tx, actor, workspaceID, issue.ID); err != nil {
		return err
	}
	rank, err := issuePositionRank(ctx, tx, actor, issue, BoardPosition{BeforeID: beforeID, AfterID: afterID})
	if err != nil {
		return err
	}
	if _, err := updateIssueRank(ctx, tx, actor, workspaceID, issue.ID, rank); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// BacklogIssues lists work not assigned to an active or future sprint. Closed
// sprint membership is historical and does not keep an issue out of backlog.
func (s *Store) BacklogIssues(ctx context.Context, boardID, userID string) ([]*models.Issue, error) {
	board, err := s.BoardByID(ctx, boardID)
	if err != nil {
		return nil, err
	}
	// The backlog holds the work a sprint can take: base-level items and their
	// sub-tasks. Epics and the levels above them are planned elsewhere.
	rows, err := s.Pool.Query(ctx, issueJoin+`
		WHERE i.project_id=$1 AND `+VisibleIssuePredicate("i", "$2")+`
		  AND it.hierarchy_level < 1
		  AND NOT EXISTS (
			SELECT 1 FROM sprint_issues si JOIN sprints s ON s.id=si.sprint_id
			WHERE si.issue_id=i.id AND s.state IN ('future','active')
		  )
		ORDER BY i.rank COLLATE "C", i.key COLLATE "C"`, board.ProjectID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	issues := make([]*models.Issue, 0)
	for rows.Next() {
		issue, err := scanIssue(rows)
		if err != nil {
			return nil, err
		}
		issues = append(issues, issue)
	}
	return issues, rows.Err()
}

// appendSprintMembershipAction records a work item joining, moving within, or
// leaving a sprint. added tells the joining from the re-ranking, which write
// the same kind of action.
func appendSprintMembershipAction(ctx context.Context, tx pgx.Tx, actorID, workspaceID, sprintID, issueID, rank string, removed, added bool) (*models.Action, error) {
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(models.SprintIssuePayload{SprintID: sprintID, IssueID: issueID, Rank: rank, Removed: removed, Added: added})
	if err != nil {
		return nil, err
	}
	op := models.OpUpsert
	if removed {
		op = models.OpDelete
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntitySprintIssue, EntityID: sprintID,
		Op: op, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, err
	}
	return action, nil
}

// AddIssueToSprint uses an explicit rank when restoring or seeding a sprint.
func (s *Store) AddIssueToSprint(ctx context.Context, actorID, workspaceID, sprintID, issueID, rank string) (*models.Action, error) {
	return s.addIssueToSprint(ctx, actorID, workspaceID, sprintID, issueID, rank, "", "")
}

// PositionIssueInSprint finds and saves the position in the same transaction.
func (s *Store) PositionIssueInSprint(ctx context.Context, actorID, workspaceID, sprintID, issueID, beforeID, afterID string) (*models.Action, error) {
	return s.addIssueToSprint(ctx, actorID, workspaceID, sprintID, issueID, "", beforeID, afterID)
}

func (s *Store) addIssueToSprint(ctx context.Context, actorID, workspaceID, sprintID, issueID, rank, beforeID, afterID string) (*models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	projectID, err := lockIssueProject(ctx, tx, workspaceID, issueID)
	if err != nil {
		return nil, err
	}
	if err := lockPlanningIssue(ctx, tx, issueID); err != nil {
		return nil, err
	}
	var sprintState, sprintProjectID string
	if err := tx.QueryRow(ctx, `
		SELECT s.state, b.project_id FROM sprints s
		JOIN boards b ON b.id=s.board_id
		JOIN projects p ON p.id=b.project_id
		WHERE s.id=$1 AND p.workspace_id=$2 FOR SHARE OF s`, sprintID, workspaceID).Scan(&sprintState, &sprintProjectID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("the sprint does not exist in workspace %q", workspaceID)
		}
		return nil, err
	}
	if sprintProjectID != projectID {
		return nil, fmt.Errorf("sprint and issue must belong to the same project in workspace %q", workspaceID)
	}
	if sprintState != "future" && sprintState != "active" {
		return nil, fmt.Errorf("the sprint has already been completed")
	}
	rows, err := tx.Query(ctx, `
		SELECT si.sprint_id, si.rank
		FROM sprint_issues si JOIN sprints s ON s.id=si.sprint_id
		WHERE si.issue_id=$1 AND s.state IN ('future','active') AND si.sprint_id<>$2
		FOR UPDATE OF si FOR SHARE OF s`, issueID, sprintID)
	if err != nil {
		return nil, err
	}
	type previousMembership struct{ sprintID, rank string }
	previous := make([]previousMembership, 0)
	for rows.Next() {
		var membership previousMembership
		if err := rows.Scan(&membership.sprintID, &membership.rank); err != nil {
			rows.Close()
			return nil, err
		}
		previous = append(previous, membership)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if rank == "" {
		rank, err = sprintPositionRank(ctx, tx, actorID, workspaceID, sprintID, issueID, beforeID, afterID)
		if err != nil {
			return nil, err
		}
	}
	for _, membership := range previous {
		if _, err := tx.Exec(ctx, `DELETE FROM sprint_issues WHERE sprint_id=$1 AND issue_id=$2`, membership.sprintID, issueID); err != nil {
			return nil, err
		}
		if _, err := appendSprintMembershipAction(ctx, tx, actorID, workspaceID, membership.sprintID, issueID, membership.rank, true, false); err != nil {
			return nil, err
		}
	}
	// xmax is zero on a row this statement inserted, which is how the join is
	// told from the re-rank of work already in the sprint.
	var joined bool
	if err := tx.QueryRow(ctx,
		`INSERT INTO sprint_issues (sprint_id, issue_id, rank) VALUES ($1,$2,$3)
		 ON CONFLICT (sprint_id, issue_id) DO UPDATE SET rank=$4 RETURNING (xmax = 0)`, sprintID, issueID, rank, rank).Scan(&joined); err != nil {
		return nil, err
	}
	action, err := appendSprintMembershipAction(ctx, tx, actorID, workspaceID, sprintID, issueID, rank, false, joined)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return action, nil
}

// RemoveIssueFromPlanning moves an issue back to the backlog by deleting all
// active/future sprint memberships while retaining closed-sprint history.
func (s *Store) RemoveIssueFromPlanning(ctx context.Context, actorID, workspaceID, issueID string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockPlanningIssue(ctx, tx, issueID); err != nil {
		return err
	}
	if err := removeIssueFromPlanning(ctx, tx, actorID, workspaceID, issueID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func lockPlanningIssue(ctx context.Context, tx pgx.Tx, issueID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sprint-issue:' || $1, 0))`, issueID)
	return err
}

func removeIssueFromPlanning(ctx context.Context, tx pgx.Tx, actorID, workspaceID, issueID string) error {
	rows, err := tx.Query(ctx, `
		SELECT si.sprint_id, si.rank
		FROM sprint_issues si
		JOIN sprints s ON s.id=si.sprint_id
		JOIN boards b ON b.id=s.board_id
		JOIN projects p ON p.id=b.project_id
		WHERE si.issue_id=$1 AND p.workspace_id=$2 AND s.state IN ('future','active')
		FOR UPDATE OF si FOR SHARE OF s`, issueID, workspaceID)
	if err != nil {
		return err
	}
	type membership struct{ sprintID, rank string }
	memberships := make([]membership, 0)
	for rows.Next() {
		var item membership
		if err := rows.Scan(&item.sprintID, &item.rank); err != nil {
			rows.Close()
			return err
		}
		memberships = append(memberships, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, item := range memberships {
		if _, err := tx.Exec(ctx, `DELETE FROM sprint_issues WHERE sprint_id=$1 AND issue_id=$2`, item.sprintID, issueID); err != nil {
			return err
		}
		if _, err := appendSprintMembershipAction(ctx, tx, actorID, workspaceID, item.sprintID, issueID, item.rank, true, false); err != nil {
			return err
		}
	}
	return nil
}

// markIssueRendered advances a work item's sequence when something the work
// item view shows changes without the work item row changing: a watcher or a
// vote. A browser replica compares that sequence before replacing what the
// server has already rendered, so without it a stale render wins.
func markIssueRendered(ctx context.Context, tx pgx.Tx, workspaceID, issueID string, seq int64) error {
	_, err := tx.Exec(ctx, `UPDATE issues SET updated_seq=$3 WHERE id=$1 AND workspace_id=$2`, issueID, workspaceID, seq)
	return err
}

// ---- watchers ----

func (s *Store) AddWatcher(ctx context.Context, actorID, workspaceID, issueID, userID string) (*models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result, err := tx.Exec(ctx,
		`INSERT INTO watchers (issue_id, user_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`,
		issueID, userID)
	if err != nil {
		return nil, err
	}
	if result.RowsAffected() == 0 {
		return nil, nil
	}
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(models.WatcherPayload{IssueID: issueID, AccountID: userID})
	if err != nil {
		return nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityWatcher, EntityID: issueID,
		Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, err
	}
	if err := markIssueRendered(ctx, tx, workspaceID, issueID, seq); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return action, nil
}

func (s *Store) RemoveWatcher(ctx context.Context, actorID, workspaceID, issueID, userID string) (*models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result, err := tx.Exec(ctx, `DELETE FROM watchers WHERE issue_id=$1 AND user_id=$2`, issueID, userID)
	if err != nil {
		return nil, err
	}
	if result.RowsAffected() == 0 {
		return nil, nil
	}
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(models.WatcherPayload{IssueID: issueID, AccountID: userID})
	if err != nil {
		return nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityWatcher, EntityID: issueID,
		Op: models.OpDelete, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, err
	}
	if err := markIssueRendered(ctx, tx, workspaceID, issueID, seq); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return action, nil
}

func (s *Store) WatchersByIssue(ctx context.Context, issueID string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT user_id FROM watchers WHERE issue_id=$1 ORDER BY created_at`, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ---- votes ----

func (s *Store) AddVote(ctx context.Context, actorID, workspaceID, issueID, userID string) (*models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result, err := tx.Exec(ctx, `INSERT INTO issue_votes (issue_id,user_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, issueID, userID)
	if err != nil {
		return nil, err
	}
	if result.RowsAffected() == 0 {
		return nil, nil
	}
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(models.VotePayload{IssueID: issueID, AccountID: userID})
	if err != nil {
		return nil, err
	}
	action := &models.Action{WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityVote, EntityID: issueID,
		Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, err
	}
	if err := markIssueRendered(ctx, tx, workspaceID, issueID, seq); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return action, nil
}

func (s *Store) RemoveVote(ctx context.Context, actorID, workspaceID, issueID, userID string) (*models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result, err := tx.Exec(ctx, `DELETE FROM issue_votes WHERE issue_id=$1 AND user_id=$2`, issueID, userID)
	if err != nil {
		return nil, err
	}
	if result.RowsAffected() == 0 {
		return nil, nil
	}
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(models.VotePayload{IssueID: issueID, AccountID: userID})
	if err != nil {
		return nil, err
	}
	action := &models.Action{WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityVote, EntityID: issueID,
		Op: models.OpDelete, SchemaV: models.SchemaVersion, Payload: payload, ActorID: actorID}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, err
	}
	if err := markIssueRendered(ctx, tx, workspaceID, issueID, seq); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return action, nil
}

func (s *Store) VotersByIssue(ctx context.Context, issueID string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT user_id FROM issue_votes WHERE issue_id=$1 ORDER BY created_at,user_id`, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ---- notifications ----

// CreateNotification records a per-user notification and emits its action.
func (s *Store) CreateNotification(ctx context.Context, workspaceID string, n *models.Notification) (*models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.QueryRow(ctx, `
		INSERT INTO notifications (id, workspace_id, user_id, actor_id, kind, entity_type, entity_id, message)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		RETURNING to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`,
		n.ID, workspaceID, n.TargetUser, n.ActorID, n.Kind, n.EntityType, n.EntityID, n.Message).Scan(&n.Created); err != nil {
		return nil, err
	}
	n.WorkspaceID = workspaceID
	n.Read = false
	n.ReadAt = ""
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(models.NotificationPayload{Notification: *n})
	if err != nil {
		return nil, err
	}
	action := &models.Action{
		WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityNotification, EntityID: n.ID,
		Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: n.ActorID,
	}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return action, nil
}

// NotificationsByUser lists a user's notifications, newest first.
func (s *Store) NotificationsByUser(ctx context.Context, workspaceID, userID string, limit int) ([]*models.Notification, error) {
	notifications, _, err := s.NotificationsPageByUser(ctx, workspaceID, userID, false, 0, limit)
	return notifications, err
}

// NotificationsPageByUser returns a stable, private page and applies unread
// filtering in SQL before LIMIT/OFFSET so older unread work cannot disappear
// behind a page of newer read notifications.
func (s *Store) NotificationsPageByUser(ctx context.Context, workspaceID, userID string, unreadOnly bool, startAt, maxResults int) ([]*models.Notification, int, error) {
	unreadClause := ""
	if unreadOnly {
		unreadClause = " AND n.read_at IS NULL"
	}
	// A notification about content the reader can no longer see is not
	// theirs to read: its message names the content.
	readable := " AND " + notificationSubjectReadable("n.entity_type", "n.entity_id")
	var total int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM notifications n WHERE n.workspace_id=$1 AND n.user_id=$2`+unreadClause+readable,
		workspaceID, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT n.id, n.user_id, n.actor_id, COALESCE(u.display_name,''), n.kind, n.entity_type, n.entity_id, n.message,
		       to_char(n.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
		       n.read_at IS NOT NULL,
		       COALESCE(to_char(n.read_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '')
		FROM notifications n LEFT JOIN users u ON u.id = n.actor_id
		WHERE n.workspace_id=$1 AND n.user_id=$2`+unreadClause+readable+`
		ORDER BY n.created_at DESC, n.id DESC LIMIT $3 OFFSET $4`, workspaceID, userID, maxResults, startAt)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*models.Notification
	for rows.Next() {
		n := &models.Notification{}
		if err := rows.Scan(&n.ID, &n.TargetUser, &n.ActorID, &n.ActorName, &n.Kind, &n.EntityType, &n.EntityID, &n.Message, &n.Created, &n.Read, &n.ReadAt); err != nil {
			return nil, 0, err
		}
		out = append(out, n)
	}
	return out, total, rows.Err()
}

// UnreadNotificationCount returns the badge count for one workspace member.
func (s *Store) UnreadNotificationCount(ctx context.Context, workspaceID, userID string) (int, error) {
	var count int
	err := s.Pool.QueryRow(ctx, `
		SELECT count(*) FROM notifications
		WHERE workspace_id=$1 AND user_id=$2 AND read_at IS NULL`, workspaceID, userID).Scan(&count)
	return count, err
}

const notificationByIDQuery = `
	SELECT n.id, n.user_id, n.actor_id, COALESCE(u.display_name,''), n.kind, n.entity_type, n.entity_id, n.message,
	       to_char(n.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
	       n.read_at IS NOT NULL,
	       COALESCE(to_char(n.read_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '')
	FROM notifications n LEFT JOIN users u ON u.id=n.actor_id
	WHERE n.workspace_id=$1 AND n.user_id=$2 AND n.id=$3`

func scanNotification(row pgx.Row) (*models.Notification, error) {
	n := &models.Notification{}
	err := row.Scan(&n.ID, &n.TargetUser, &n.ActorID, &n.ActorName, &n.Kind, &n.EntityType, &n.EntityID,
		&n.Message, &n.Created, &n.Read, &n.ReadAt)
	return n, err
}

// NotificationByIDForUser prevents notification IDs from becoming a
// cross-user disclosure primitive.
func (s *Store) NotificationByIDForUser(ctx context.Context, workspaceID, userID, notificationID string) (*models.Notification, error) {
	return scanNotification(s.Pool.QueryRow(ctx, notificationByIDQuery, workspaceID, userID, notificationID))
}

// SetNotificationRead changes one member-owned notification and publishes the
// full current value so every local replica converges on the same read state.
// Repeating the current state is idempotent and does not grow the action log.
func (s *Store) SetNotificationRead(ctx context.Context, workspaceID, userID, notificationID string, read bool) (*models.Notification, *models.Action, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	current, err := scanNotification(tx.QueryRow(ctx, notificationByIDQuery, workspaceID, userID, notificationID))
	if err != nil {
		return nil, nil, err
	}
	if current.Read == read {
		return current, nil, nil
	}
	if read {
		_, err = tx.Exec(ctx, `UPDATE notifications SET read_at=now() WHERE workspace_id=$1 AND user_id=$2 AND id=$3`, workspaceID, userID, notificationID)
	} else {
		_, err = tx.Exec(ctx, `UPDATE notifications SET read_at=NULL WHERE workspace_id=$1 AND user_id=$2 AND id=$3`, workspaceID, userID, notificationID)
	}
	if err != nil {
		return nil, nil, err
	}
	updated, err := scanNotification(tx.QueryRow(ctx, notificationByIDQuery, workspaceID, userID, notificationID))
	if err != nil {
		return nil, nil, err
	}
	payload, err := json.Marshal(models.NotificationPayload{Notification: *updated})
	if err != nil {
		return nil, nil, err
	}
	seq, err := nextSeq(ctx, tx, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	action := &models.Action{WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityNotification,
		EntityID: updated.ID, Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: userID}
	if err := appendAction(ctx, tx, action); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return updated, action, nil
}

// MarkAllNotificationsRead records each changed notification as its own
// targeted action, preserving the existing entity-level sync contract.
func (s *Store) MarkAllNotificationsRead(ctx context.Context, workspaceID, userID string) (int, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `
		UPDATE notifications SET read_at=now()
		WHERE workspace_id=$1 AND user_id=$2 AND read_at IS NULL
		RETURNING id`, workspaceID, userID)
	if err != nil {
		return 0, err
	}
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, id := range ids {
		notification, err := scanNotification(tx.QueryRow(ctx, notificationByIDQuery, workspaceID, userID, id))
		if err != nil {
			return 0, err
		}
		payload, err := json.Marshal(models.NotificationPayload{Notification: *notification})
		if err != nil {
			return 0, err
		}
		seq, err := nextSeq(ctx, tx, workspaceID)
		if err != nil {
			return 0, err
		}
		action := &models.Action{WorkspaceID: workspaceID, Seq: seq, EntityType: models.EntityNotification,
			EntityID: notification.ID, Op: models.OpUpsert, SchemaV: models.SchemaVersion, Payload: payload, ActorID: userID}
		if err := appendAction(ctx, tx, action); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// IssuesBySprint lists a sprint's issues in rank order.
func (s *Store) IssuesBySprint(ctx context.Context, sprintID, userID string) ([]*models.Issue, error) {
	rows, err := s.Pool.Query(ctx, issueJoin+`
		JOIN sprint_issues si ON si.issue_id = i.id
		WHERE si.sprint_id=$1 AND `+VisibleIssuePredicate("i", "$2")+` ORDER BY si.rank COLLATE "C", i.key COLLATE "C"`, sprintID, userID)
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

// IsAdmin reports an organization or site administrator role from the shared
// authorization model.
func (s *Store) IsAdmin(ctx context.Context, workspaceID, userID string) (bool, error) {
	roles, err := s.RolesForUserInWorkspace(ctx, workspaceID, userID)
	if err != nil {
		return false, err
	}
	for _, role := range roles {
		if role == "atlassian/org-admin" || role == "atlassian/site-admin" {
			return true, nil
		}
	}
	return false, nil
}

// SecuritySchemeForProject resolves the project's security scheme (nil = none).
func (s *Store) SecuritySchemeForProject(ctx context.Context, projectID string) (*models.SecurityScheme, error) {
	var id, name string
	var levels []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT ss.id, ss.name, ss.levels
		FROM projects p JOIN security_schemes ss ON ss.id = p.security_scheme_id
		WHERE p.id=$1`, projectID).Scan(&id, &name, &levels)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // no scheme assigned
	}
	if err != nil {
		return nil, err
	}
	scheme := &models.SecurityScheme{ID: id, Name: name}
	if err := json.Unmarshal(levels, &scheme.Levels); err != nil {
		return nil, err
	}
	return scheme, nil
}

// SecurityLevelName resolves a level's display name within the project scheme.
func (s *Store) SecurityLevelName(ctx context.Context, projectID, levelID string) string {
	var name string
	err := s.Pool.QueryRow(ctx, `
		SELECT lvl->>'name'
		FROM projects p
		JOIN security_schemes ss ON ss.id = p.security_scheme_id
		, jsonb_array_elements(ss.levels) lvl
		WHERE p.id=$1 AND lvl->>'id'=$2`, projectID, levelID).Scan(&name)
	if err != nil {
		return ""
	}
	return name
}

// FirstAdminID returns any workspace admin (webhook JQL evaluation).
func (s *Store) FirstAdminID(ctx context.Context, workspaceID string) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `
		WITH context AS (
			SELECT id AS site_id,organization_id FROM sites WHERE workspace_id=$1
		), principals AS (
			SELECT rb.principal_id AS user_id,rb.scope_type,rb.scope_id,rb.role_key
			FROM role_bindings rb WHERE rb.principal_type='user'
			UNION ALL
			SELECT gm.user_id,rb.scope_type,rb.scope_id,rb.role_key
			FROM role_bindings rb JOIN group_members gm ON gm.group_id::text=rb.principal_id
			WHERE rb.principal_type='group'
		)
		SELECT DISTINCT p.user_id FROM principals p
		JOIN users u ON u.id=p.user_id AND u.active
		CROSS JOIN context c
		WHERE p.role_key IN ('atlassian/org-admin','atlassian/site-admin')
		  AND ((p.scope_type='organization' AND p.scope_id=c.organization_id::text)
		    OR (p.scope_type='site' AND p.scope_id=c.site_id::text))
		ORDER BY p.user_id LIMIT 1`,
		workspaceID).Scan(&id)
	return id, err
}

// WorkflowForProject resolves the project's workflow, Default when unassigned
// or the stored def is unusable.
func (s *Store) WorkflowForProject(ctx context.Context, projectID string) (workflow.Workflow, error) {
	wf, err := s.WorkflowForProjectAndIssueType(ctx, projectID, "")
	if errors.Is(err, pgx.ErrNoRows) {
		return workflow.Default(), nil
	}
	return wf, err
}

// CreateWorkflow stores a workflow definition.
func (s *Store) CreateWorkflow(ctx context.Context, workspaceID string, wf workflow.Workflow) error {
	if wf.ID == workflow.Default().ID || workspaceID == "" {
		return fmt.Errorf("custom workflows require a workspace")
	}
	def, err := s.validateWorkflow(ctx, workspaceID, wf)
	if err != nil {
		return err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if wf.ProjectID != "" {
		var valid bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM projects WHERE id=$1 AND workspace_id=$2)`, wf.ProjectID, workspaceID).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("%w: workflow project does not exist in this workspace", ErrAdminValidation)
		}
	}
	if err := workflowNameAvailable(ctx, tx, workspaceID, wf.ProjectID, wf.ID, wf.Name); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`INSERT INTO workflows (id,name,def,workspace_id,project_id) VALUES ($1,$2,$3,$4,$5)
		 ON CONFLICT (id) DO UPDATE SET name=$2,def=$3
		 WHERE workflows.workspace_id=$4 AND workflows.project_id IS NOT DISTINCT FROM $5`, wf.ID, wf.Name, def, workspaceID, nilIfEmpty(wf.ProjectID))
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: a workflow already uses that name or id", ErrAdminConflict)
		}
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("%w: workflow id belongs to another workspace", ErrAdminConflict)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO workflow_versions(workflow_id,version,def)
		SELECT id,version,def FROM workflows WHERE id=$1
		ON CONFLICT (workflow_id,version) DO UPDATE SET def=EXCLUDED.def, written_at=now()`, wf.ID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) validateWorkflow(ctx context.Context, workspaceID string, wf workflow.Workflow) ([]byte, error) {
	// A transition that names a screen is stored naming it; the fields come
	// from the screen every time the workflow is read.
	forgetResolvedScreenFields(&wf)
	var statuses []models.Status
	var err error
	if workspaceID == "" {
		statuses, err = s.AllStatuses(ctx)
	} else if wf.ProjectID != "" {
		statuses, err = s.StatusesForProject(ctx, workspaceID, wf.ProjectID, true)
	} else {
		statuses, err = s.StatusesForWorkspace(ctx, workspaceID)
	}
	if err != nil {
		return nil, err
	}
	return validateWorkflowAgainstStatuses(wf, statuses)
}

func validateWorkflowAgainstStatuses(wf workflow.Workflow, statuses []models.Status) ([]byte, error) {
	if strings.TrimSpace(wf.ID) == "" || strings.TrimSpace(wf.Name) == "" || len(wf.Transitions) == 0 {
		return nil, fmt.Errorf("workflow id, name, and at least one transition are required")
	}
	if len(wf.Name) > 255 || len(wf.Description) > 1000 {
		return nil, fmt.Errorf("workflow name or description is too long")
	}
	knownStatuses := make(map[string]struct{}, len(statuses))
	for _, status := range statuses {
		knownStatuses[status.ID] = struct{}{}
	}
	transitionIDs := make(map[string]struct{}, len(wf.Transitions))
	validLayout := func(layout *workflow.Layout) bool {
		return layout == nil || (!math.IsNaN(layout.X) && !math.IsInf(layout.X, 0) && !math.IsNaN(layout.Y) && !math.IsInf(layout.Y, 0) && layout.X >= -10000 && layout.X <= 10000 && layout.Y >= -10000 && layout.Y <= 10000)
	}
	if !validLayout(wf.StartPointLayout) || !validLayout(wf.LoopedTransitionContainerLayout) {
		return nil, fmt.Errorf("workflow designer coordinates are invalid")
	}
	statusLayouts := make(map[string]struct{}, len(wf.Statuses))
	for _, status := range wf.Statuses {
		if _, ok := knownStatuses[status.StatusReference]; !ok {
			return nil, fmt.Errorf("workflow layout has unknown status %q", status.StatusReference)
		}
		if _, duplicate := statusLayouts[status.StatusReference]; duplicate {
			return nil, fmt.Errorf("workflow layout status %q is duplicated", status.StatusReference)
		}
		if !validLayout(status.Layout) {
			return nil, fmt.Errorf("workflow layout for status %q has invalid coordinates", status.StatusReference)
		}
		statusLayouts[status.StatusReference] = struct{}{}
	}
	initialTransitions := 0
	for _, transition := range wf.Transitions {
		if strings.TrimSpace(transition.ID) == "" || strings.TrimSpace(transition.Name) == "" || transition.To == "" {
			return nil, fmt.Errorf("every workflow transition requires an id, name, and destination")
		}
		switch transition.Kind() {
		case workflow.TransitionDirected:
			if len(transition.From) == 0 {
				return nil, fmt.Errorf("directed workflow transition %q requires a source status", transition.ID)
			}
		case workflow.TransitionGlobal, workflow.TransitionInitial:
			if len(transition.From) > 0 {
				return nil, fmt.Errorf("%s workflow transition %q cannot have source statuses", strings.ToLower(transition.Kind()), transition.ID)
			}
			if transition.Kind() == workflow.TransitionInitial {
				if initialTransitions++; initialTransitions > 1 {
					return nil, fmt.Errorf("a workflow can have only one initial transition")
				}
			}
		default:
			return nil, fmt.Errorf("workflow transition %q has unknown type %q", transition.ID, transition.Type)
		}
		if _, duplicate := transitionIDs[transition.ID]; duplicate {
			return nil, fmt.Errorf("workflow transition id %q is duplicated", transition.ID)
		}
		transitionIDs[transition.ID] = struct{}{}
		if _, ok := knownStatuses[transition.To]; !ok {
			return nil, fmt.Errorf("workflow transition %q has unknown destination status %q", transition.ID, transition.To)
		}
		for _, from := range transition.From {
			if _, ok := knownStatuses[from]; !ok {
				return nil, fmt.Errorf("workflow transition %q has unknown source status %q", transition.ID, from)
			}
		}
		if err := workflow.ValidateTransitionRules(transition); err != nil {
			return nil, fmt.Errorf("workflow transition %q rules: %w", transition.ID, err)
		}
	}
	for _, status := range wf.Statuses {
		if status.ApprovalConfiguration == nil {
			continue
		}
		if err := workflow.ValidateApprovalConfiguration(status.StatusReference, *status.ApprovalConfiguration, wf.Transitions); err != nil {
			return nil, fmt.Errorf("workflow status %q: %w", status.StatusReference, err)
		}
	}
	def, err := json.Marshal(wf)
	if err != nil {
		return nil, err
	}
	return def, nil
}

func (s *Store) ValidateWorkflowDefinition(ctx context.Context, workspaceID string, wf workflow.Workflow) error {
	_, err := s.validateWorkflow(ctx, workspaceID, wf)
	return err
}

func (s *Store) SaveWorkflowDraft(ctx context.Context, workspaceID string, wf workflow.Workflow) error {
	if wf.ID == workflow.Default().ID {
		return fmt.Errorf("the built-in workflow is read-only")
	}
	if err := s.Pool.QueryRow(ctx, `SELECT COALESCE(project_id,'') FROM workflows WHERE id=$1 AND workspace_id=$2`, wf.ID, workspaceID).Scan(&wf.ProjectID); err != nil {
		return err
	}
	def, err := s.validateWorkflow(ctx, workspaceID, wf)
	if err != nil {
		return err
	}
	result, err := s.Pool.Exec(ctx, `UPDATE workflows SET draft_def=$3,draft_updated_at=now() WHERE id=$1 AND workspace_id=$2`, wf.ID, workspaceID, def)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	return nil
}

// WorkflowByID returns one stored workflow definition.
func (s *Store) WorkflowByID(ctx context.Context, workspaceID, id string) (workflow.Workflow, error) {
	var wf workflow.Workflow
	var def []byte
	var entityID string
	err := s.Pool.QueryRow(ctx, `SELECT def,version,draft_def IS NOT NULL,COALESCE(project_id,''),entity_id::text FROM workflows WHERE (id=$1 OR entity_id::text=$1) AND (workspace_id=$2 OR (id='wf_default' AND workspace_id IS NULL))`, id, workspaceID).Scan(&def, &wf.Version, &wf.HasDraft, &wf.ProjectID, &entityID)
	if err != nil {
		return wf, err
	}
	if err := json.Unmarshal(def, &wf); err != nil {
		return workflow.Workflow{}, err
	}
	wf.EntityID = entityID
	if err := resolveTransitionScreens(ctx, s.Pool, workspaceID, &wf); err != nil {
		return workflow.Workflow{}, err
	}
	return wf, nil
}

func (s *Store) WorkflowDraftByID(ctx context.Context, workspaceID, id string) (workflow.Workflow, error) {
	var wf workflow.Workflow
	var def []byte
	var entityID string
	err := s.Pool.QueryRow(ctx, `SELECT COALESCE(draft_def,def),version,draft_def IS NOT NULL,COALESCE(project_id,''),entity_id::text FROM workflows WHERE (id=$1 OR entity_id::text=$1) AND (workspace_id=$2 OR (id='wf_default' AND workspace_id IS NULL))`, id, workspaceID).Scan(&def, &wf.Version, &wf.HasDraft, &wf.ProjectID, &entityID)
	if err != nil {
		return wf, err
	}
	if err := json.Unmarshal(def, &wf); err != nil {
		return workflow.Workflow{}, err
	}
	wf.EntityID = entityID
	if err := resolveTransitionScreens(ctx, s.Pool, workspaceID, &wf); err != nil {
		return workflow.Workflow{}, err
	}
	return wf, nil
}

// ListWorkflows returns all stored workflow definitions.
func (s *Store) ListWorkflows(ctx context.Context, workspaceID string) ([]workflow.Workflow, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,name,def,version,draft_def IS NOT NULL,COALESCE(project_id,''),entity_id::text,created_at,COALESCE(published_at,created_at) FROM workflows WHERE workspace_id=$1 OR (id='wf_default' AND workspace_id IS NULL) ORDER BY id`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []workflow.Workflow
	for rows.Next() {
		var wf workflow.Workflow
		var def []byte
		var entityID string
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&wf.ID, &wf.Name, &def, &wf.Version, &wf.HasDraft, &wf.ProjectID, &entityID, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(def, &wf); err != nil {
			return nil, err
		}
		wf.EntityID = entityID
		wf.CreatedAt, wf.UpdatedAt = createdAt, updatedAt
		out = append(out, wf)
	}
	return out, rows.Err()
}

func (s *Store) ListGlobalWorkflows(ctx context.Context, workspaceID string) ([]workflow.Workflow, error) {
	items, err := s.ListWorkflows(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	global := make([]workflow.Workflow, 0, len(items))
	for _, item := range items {
		if item.ProjectID == "" {
			global = append(global, item)
		}
	}
	return global, nil
}

func (s *Store) PublishWorkflowDraft(ctx context.Context, workspaceID, actorID, workflowID string) error {
	return s.finishWorkflowDraft(ctx, workspaceID, actorID, workflowID, true)
}

func (s *Store) DiscardWorkflowDraft(ctx context.Context, workspaceID, actorID, workflowID string) error {
	return s.finishWorkflowDraft(ctx, workspaceID, actorID, workflowID, false)
}

func (s *Store) finishWorkflowDraft(ctx context.Context, workspaceID, actorID, workflowID string, publish bool) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var organizationID string
	if err := tx.QueryRow(ctx, `SELECT organization_id::text FROM sites WHERE workspace_id=$1`, workspaceID).Scan(&organizationID); err != nil {
		return err
	}
	var affected int64
	if publish {
		result, updateErr := tx.Exec(ctx, `UPDATE workflows SET def=draft_def,draft_def=NULL,draft_updated_at=NULL,version=version+1,published_at=now() WHERE id=$1 AND workspace_id=$2 AND draft_def IS NOT NULL`, workflowID, workspaceID)
		err = updateErr
		affected = result.RowsAffected()
	} else {
		result, updateErr := tx.Exec(ctx, `UPDATE workflows SET draft_def=NULL,draft_updated_at=NULL WHERE id=$1 AND workspace_id=$2 AND draft_def IS NOT NULL`, workflowID, workspaceID)
		err = updateErr
		affected = result.RowsAffected()
	}
	if err != nil {
		return err
	}
	if affected != 1 {
		return ErrAdminConflict
	}
	if publish {
		if _, err := tx.Exec(ctx, `INSERT INTO workflow_versions(workflow_id,version,def,author_id)
			SELECT id,version,def,$3 FROM workflows WHERE id=$1 AND workspace_id=$2 ON CONFLICT DO NOTHING`, workflowID, workspaceID, actorID); err != nil {
			return err
		}
	}
	action := "workflow.draft.discarded"
	if publish {
		action = "workflow.published"
	}
	detail, err := json.Marshal(map[string]any{"workflow": workflowID})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO organization_audit_events(organization_id,actor_id,action,target_type,target_id,detail) VALUES($1::uuid,$2,$3,'workflow',$4,$5::jsonb)`, organizationID, actorID, action, workflowID, detail); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AssignWorkflowToProject points a project at a stored workflow.
func (s *Store) AssignWorkflowToProject(ctx context.Context, workspaceID, projectID, workflowID string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var projectKey string
	if err := tx.QueryRow(ctx, `SELECT key FROM projects WHERE id=$1 AND workspace_id=$2 FOR UPDATE`, projectID, workspaceID).Scan(&projectKey); err != nil {
		return fmt.Errorf("project %q does not exist", projectID)
	}
	// A workflow may be named by the UUID clients see.
	var storedWorkflowID string
	if err := tx.QueryRow(ctx, `SELECT id FROM workflows WHERE entity_id::text=$1 AND (workspace_id=$2 OR (id='wf_default' AND workspace_id IS NULL))`, workflowID, workspaceID).Scan(&storedWorkflowID); err == nil {
		workflowID = storedWorkflowID
	}
	var workflowProjectID string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(project_id,'') FROM workflows WHERE id=$1 AND (workspace_id=$2 OR (id='wf_default' AND workspace_id IS NULL))`, workflowID, workspaceID).Scan(&workflowProjectID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("workflow %q does not exist", workflowID)
		}
		return err
	}
	if workflowProjectID != "" && workflowProjectID != projectID {
		return fmt.Errorf("workflow %q does not exist", workflowID)
	}
	if workflowProjectID != "" {
		if _, err := tx.Exec(ctx, `UPDATE projects SET workflow_id=$3,workflow_scheme_id=NULL WHERE id=$1 AND workspace_id=$2`, projectID, workspaceID, workflowID); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	schemeID := "scheme_project_" + projectID
	schemeName := projectKey + " project workflow scheme " + projectID[len(projectID)-min(6, len(projectID)):]
	if _, err := tx.Exec(ctx, `
		INSERT INTO workflow_schemes(id,workspace_id,name,default_workflow_id)
		VALUES($1,$2,$3,$4)
		ON CONFLICT(id) DO UPDATE SET default_workflow_id=$4,issue_type_mappings='{}',draft_def=NULL,version=workflow_schemes.version+1,updated_at=now()
		WHERE workflow_schemes.workspace_id=$2`, schemeID, workspaceID, schemeName, workflowID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE projects SET workflow_id=$3,workflow_scheme_id=$4 WHERE id=$1 AND workspace_id=$2`, projectID, workspaceID, workflowID, schemeID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// CreateSecurityScheme upserts a security scheme definition.
func (s *Store) CreateSecurityScheme(ctx context.Context, scheme models.SecurityScheme) error {
	levels, err := json.Marshal(scheme.Levels)
	if err != nil {
		return err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `INSERT INTO security_schemes (id,workspace_id,name,description,default_level_id,levels)
		VALUES ($1,NULLIF($2,''),$3,$4,NULLIF($5,''),$6)
		ON CONFLICT (id) DO UPDATE SET name=$3,description=$4,default_level_id=NULLIF($5,''),levels=$6,updated_at=now()`, scheme.ID, scheme.WorkspaceID, scheme.Name, scheme.Description, scheme.DefaultLevelID, levels)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM issue_security_level_members WHERE scheme_id=$1`, scheme.ID); err != nil {
		return err
	}
	for _, level := range scheme.Levels {
		for _, accountID := range level.Members {
			if _, err = tx.Exec(ctx, `INSERT INTO issue_security_level_members(workspace_id,scheme_id,level_id,holder_type,holder_parameter,holder_value) VALUES(NULLIF($1,''),$2,$3,'user',$4,$4) ON CONFLICT DO NOTHING`, scheme.WorkspaceID, scheme.ID, level.ID, accountID); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

// AssignSecurityScheme points a project at a security scheme.
func (s *Store) AssignSecurityScheme(ctx context.Context, projectID, schemeID string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var workspaceID string
	if err = tx.QueryRow(ctx, `SELECT workspace_id FROM projects WHERE id=$1`, projectID).Scan(&workspaceID); err != nil {
		return err
	}
	var schemeWorkspace string
	if err = tx.QueryRow(ctx, `SELECT COALESCE(workspace_id,'') FROM security_schemes WHERE id=$1 FOR UPDATE`, schemeID).Scan(&schemeWorkspace); errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("security scheme %q does not exist", schemeID)
	} else if err != nil {
		return err
	}
	if schemeWorkspace != "" && schemeWorkspace != workspaceID {
		return fmt.Errorf("security scheme %q does not exist", schemeID)
	}
	if _, err = tx.Exec(ctx, `UPDATE security_schemes SET workspace_id=$2 WHERE id=$1 AND workspace_id IS NULL`, schemeID, workspaceID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE issue_security_level_members SET workspace_id=$2 WHERE scheme_id=$1 AND workspace_id IS NULL`, schemeID, workspaceID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE projects SET security_scheme_id=$2 WHERE id=$1`, projectID, schemeID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// BoardSwimlaneMembership decides which of a board's named lanes each of its
// work items stands in: the first lane whose query matches takes it, the way
// Jira's query swimlanes work. A work item no lane matches is absent from the
// map, and the board shows it in the lane for everything else.
func (s *Store) BoardSwimlaneMembership(ctx context.Context, board *models.Board, userID string) (map[string]int, error) {
	membership := map[string]int{}
	if len(board.Swimlanes) == 0 {
		return membership, nil
	}
	resolver, err := s.JQLResolver(ctx, board.WorkspaceID)
	if err != nil {
		return nil, err
	}
	for index, lane := range board.Swimlanes {
		query, err := jql.Parse(lane.JQL)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrBoardValidation, lane.Name, err)
		}
		if err := s.ExpandAppJQL(ctx, board.WorkspaceID, query); err != nil {
			return nil, err
		}
		compiled := jql.CompileAt(query, userID, resolver, 3)
		if compiled.Err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrBoardValidation, lane.Name, compiled.Err)
		}
		args := []any{board.ProjectID, userID}
		args = append(args, compiled.Args...)
		rows, err := s.Pool.Query(ctx, `SELECT i.id`+issueJoinTables()+`
			WHERE i.project_id=$1 AND `+VisibleIssuePredicate("i", "$2")+` AND (`+compiled.Where+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var issueID string
			if err := rows.Scan(&issueID); err != nil {
				rows.Close()
				return nil, err
			}
			// First match wins, so a later lane never takes work an earlier
			// one already claimed.
			if _, taken := membership[issueID]; !taken {
				membership[issueID] = index
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return membership, nil
}

// BoardLaneAncestor is the work item a lane is named after.
type BoardLaneAncestor struct {
	ID      string
	Key     string
	Summary string
}

// BoardEpicLanes resolves, for each work item id given, the epic it belongs
// to: the nearest ancestor whose work type sits at or above the epic level.
// A work item with no such ancestor is absent from the map and stands in the
// board's lane for work under no epic.
func (s *Store) BoardEpicLanes(ctx context.Context, workspaceID string, issueIDs []string) (map[string]BoardLaneAncestor, error) {
	return s.boardAncestorLanes(ctx, workspaceID, issueIDs, func(level int, self bool) bool {
		// A work item is never its own lane here: the walk starts at it so
		// its own level is read, and only an ancestor can be the epic above
		// it.
		return level >= EpicHierarchyLevel && !self
	})
}

// BoardStoryLanes resolves, for each work item id given, the story its lane is
// named after: the nearest work item at the base level, which for a sub-task
// is the work item it belongs to and for a story is the story itself. Work
// above the base level -- an epic the board shows -- has no such lane and
// stands in the board's catch-all, as it does in Jira.
func (s *Store) BoardStoryLanes(ctx context.Context, workspaceID string, issueIDs []string) (map[string]BoardLaneAncestor, error) {
	return s.boardAncestorLanes(ctx, workspaceID, issueIDs, func(level int, self bool) bool {
		return level == BaseHierarchyLevel
	})
}

// boardAncestorLanes walks every work item up its parent chain and names it
// after the first work item the grouping accepts. The walk is shared so one
// grouping cannot resolve a hierarchy differently from another.
func (s *Store) boardAncestorLanes(ctx context.Context, workspaceID string, issueIDs []string, accept func(level int, self bool) bool) (map[string]BoardLaneAncestor, error) {
	lanes := map[string]BoardLaneAncestor{}
	if len(issueIDs) == 0 {
		return lanes, nil
	}
	// The walk is bounded: a hierarchy deeper than this is a loop, and a loop
	// would otherwise be followed for ever.
	const maxDepth = 8
	pending := make(map[string]string, len(issueIDs)) // work item -> ancestor being examined
	for _, id := range issueIDs {
		pending[id] = id
	}
	for depth := 0; depth < maxDepth && len(pending) > 0; depth++ {
		examine := make([]string, 0, len(pending))
		for _, ancestor := range pending {
			examine = append(examine, ancestor)
		}
		rows, err := s.Pool.Query(ctx, `SELECT i.id, i.key, i.summary, COALESCE(i.parent_id,''), it.hierarchy_level
			FROM issues i
			JOIN issue_types it ON it.id = i.issuetype_id
			WHERE i.workspace_id=$1 AND i.id = ANY($2)`, workspaceID, examine)
		if err != nil {
			return nil, err
		}
		type row struct {
			key, summary, parentID string
			level                  int
		}
		seen := map[string]row{}
		for rows.Next() {
			var id string
			var found row
			if err := rows.Scan(&id, &found.key, &found.summary, &found.parentID, &found.level); err != nil {
				rows.Close()
				return nil, err
			}
			seen[id] = found
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		next := map[string]string{}
		for issueID, ancestorID := range pending {
			found, ok := seen[ancestorID]
			if !ok {
				continue
			}
			if accept(found.level, ancestorID == issueID) {
				lanes[issueID] = BoardLaneAncestor{ID: ancestorID, Key: found.key, Summary: found.summary}
				continue
			}
			if found.parentID != "" {
				next[issueID] = found.parentID
			}
		}
		pending = next
	}
	return lanes, nil
}
