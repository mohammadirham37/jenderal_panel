-- Per-site app restart access outside the panel UI: a narrow sudoers rule
-- for the site owner's SSH account (restart/status of the site's own unit
-- only) and a hashed per-site token for the restart hook endpoint.
CREATE TABLE IF NOT EXISTS website_app_restart (
    website_id       TEXT PRIMARY KEY REFERENCES websites(id) ON DELETE CASCADE,
    ssh_enabled      INTEGER NOT NULL DEFAULT 0,
    token_hash       TEXT NOT NULL DEFAULT '',
    token_created_at TEXT NOT NULL DEFAULT '',
    updated_at       TEXT NOT NULL
);
