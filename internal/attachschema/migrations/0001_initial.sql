-- Schema version 1 of the attachments sidecar database: card-scoped binary
-- blobs, stored separately from bdd.sqlite so the main schema contract
-- (tools/migrate/internal/bddsink/schema_v1.go) never has to change.

CREATE TABLE schema_versions (
  version    INTEGER PRIMARY KEY,
  applied_at TEXT NOT NULL
);

-- card_id carries no foreign key: cards live in a different database file.
CREATE TABLE attachments (
  uuid       TEXT PRIMARY KEY,
  card_id    TEXT NOT NULL,
  filename   TEXT NOT NULL,
  mime_type  TEXT NOT NULL,
  size       INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  data       BLOB NOT NULL
);

CREATE INDEX idx_attachments_card ON attachments(card_id, created_at);
