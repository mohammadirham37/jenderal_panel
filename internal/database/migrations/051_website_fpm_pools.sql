-- Per-site PHP-FPM process manager settings. Sites without a row use the
-- built-in defaults (dynamic, max_children 5).
CREATE TABLE IF NOT EXISTS website_fpm_pools (
    website_id           TEXT PRIMARY KEY REFERENCES websites(id) ON DELETE CASCADE,
    pm                   TEXT NOT NULL DEFAULT 'dynamic',
    max_children         INTEGER NOT NULL DEFAULT 5,
    start_servers        INTEGER NOT NULL DEFAULT 2,
    min_spare_servers    INTEGER NOT NULL DEFAULT 1,
    max_spare_servers    INTEGER NOT NULL DEFAULT 3,
    max_requests         INTEGER NOT NULL DEFAULT 0,
    process_idle_timeout INTEGER NOT NULL DEFAULT 10,
    updated_at           TEXT NOT NULL
);
