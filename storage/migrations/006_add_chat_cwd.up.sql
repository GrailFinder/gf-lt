-- Record the working directory a chat was started in, so the F1 chat table can
-- present it as a column and filter to the current project.
-- NOTE: SQLite has no "ADD COLUMN IF NOT EXISTS" and this file is re-executed
-- on every start (see migrate.go), which tolerates the duplicate-column error.
ALTER TABLE chats ADD COLUMN cwd TEXT NOT NULL DEFAULT '';
