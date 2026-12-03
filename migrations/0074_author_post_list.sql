-- Author workspaces filter on author_id and show the most recently edited posts first.
CREATE INDEX np_posts_author_updated_idx ON np_posts (author_id, updated_at DESC, id DESC);
