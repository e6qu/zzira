CREATE INDEX actions_recent_issue_activity
    ON actions (workspace_id, seq DESC) INCLUDE (entity_id)
    WHERE entity_type = 'issue' AND op <> 'delete';

CREATE INDEX issues_open_assignment_queue
    ON issues (workspace_id, assignee_id, updated_seq DESC, id)
    WHERE archived_at IS NULL AND assignee_id IS NOT NULL;
