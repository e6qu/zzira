package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/e6qu/zzira/internal/models"
	"github.com/e6qu/zzira/internal/store"
)

// MoveBoardIssue keeps a card's status when it stays in its column. A move
// to another column runs an available transition and saves the rank with it.
func (s *Service) MoveBoardIssue(ctx context.Context, actorID string, board *models.Board, issueID, beforeID, afterID, columnStatusID string) error {
	column := board.ColumnOfStatus(columnStatusID)
	if column < 0 {
		return fmt.Errorf("%w: choose a destination column", store.ErrBoardValidation)
	}
	statuses := board.Columns[column].StatusIDs
	if beforeID == issueID || afterID == issueID || (beforeID != "" && beforeID == afterID) {
		return fmt.Errorf("%w: choose a position next to another card", store.ErrBoardValidation)
	}
	issues, err := s.Store.BoardIssuesForMove(ctx, board, actorID, []string{issueID, beforeID, afterID})
	if err != nil {
		return err
	}
	issue := issues[issueID]
	if issue == nil {
		return fmt.Errorf("%w: the card is no longer on this board", store.ErrBoardValidation)
	}
	for _, id := range []string{beforeID, afterID} {
		if id == "" {
			continue
		}
		neighbor := issues[id]
		if neighbor == nil || !slices.Contains(statuses, neighbor.Status.ID) {
			return fmt.Errorf("a neighboring card is no longer in the destination column: %w", store.ErrIssueConcurrentUpdate)
		}
	}
	workspaceID := board.WorkspaceID
	if err := s.requirePermission(ctx, workspaceID, actorID, issue.ProjectID, issue.ID, "SCHEDULE_ISSUES"); err != nil {
		return err
	}
	update := store.IssueUpdate{
		ExpectedUpdatedSeq: &issue.UpdatedSeq,
		BoardPosition:      &store.BoardPosition{StatusIDs: statuses, BeforeID: beforeID, AfterID: afterID},
	}
	if slices.Contains(statuses, issue.Status.ID) {
		if beforeID == "" && afterID == "" {
			return nil
		}
		_, _, err := s.Store.UpdateIssue(ctx, actorID, workspaceID, issue.ID, update)
		return err
	}
	wf, err := s.Store.WorkflowForProjectAndIssueType(ctx, issue.ProjectID, issue.IssueType.ID)
	if err != nil {
		return err
	}
	var refusal error
	transitions := wf.Available(issue.Status.ID)
	for _, status := range statuses {
		for _, transition := range transitions {
			if transition.To != status {
				continue
			}
			updated, _, err := s.TransitionIssueWithUpdate(ctx, actorID, workspaceID, issue.ID, transition.ID, update)
			if err == nil || updated != nil || errors.Is(err, ErrPermission) || errors.Is(err, store.ErrIssueConcurrentUpdate) {
				return err
			}
			refusal = err
		}
	}
	if refusal != nil {
		return refusal
	}
	return fmt.Errorf("%s: %w", issue.Key, ErrNoTransitionToStatus)
}

// ErrNoTransitionToStatus refuses a board move no workflow transition makes.
var ErrNoTransitionToStatus = errors.New("no workflow transition moves this work item into that column")

// RankAround ranks a work item just before or after another, for the Jira
// Software rank APIs. Ranking needs Schedule issues.
func (s *Service) RankAround(ctx context.Context, actorID, workspaceID, issueIDOrKey, beforeID, afterID string) error {
	issue, err := s.visibleIssue(ctx, actorID, workspaceID, issueIDOrKey)
	if err != nil {
		return err
	}
	if err := s.requirePermission(ctx, workspaceID, actorID, issue.ProjectID, issue.ID, "SCHEDULE_ISSUES"); err != nil {
		return err
	}
	rank, err := s.Store.RankAround(ctx, workspaceID, issue.ID, beforeID, afterID)
	if err != nil {
		return err
	}
	_, err = s.Store.SetIssueRank(ctx, actorID, workspaceID, issue.ID, rank)
	return err
}
