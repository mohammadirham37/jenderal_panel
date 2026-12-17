-- Owner-editable nginx rules per website, stored in their validated,
-- canonical form (internal/website/customrules.go).
CREATE TABLE IF NOT EXISTS website_nginx_custom (
    website_id TEXT PRIMARY KEY REFERENCES websites(id) ON DELETE CASCADE,
    content    TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL
);
