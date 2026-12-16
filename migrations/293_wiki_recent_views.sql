CREATE INDEX wiki_recent_views_by_reader
    ON wiki_content_views (workspace_id, user_id, viewed_at DESC)
    INCLUDE (content_type, content_id);
