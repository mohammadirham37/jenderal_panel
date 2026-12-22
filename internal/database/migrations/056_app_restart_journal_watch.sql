-- SSH app restarts are read from the sudo journal by one journalctl
-- follower. Listed on the settings page so an administrator can turn it off
-- ("off"); any other value keeps it on.
INSERT OR IGNORE INTO settings (key, value, updated_at)
VALUES ('app_restart.journal_watch', 'on', strftime('%Y-%m-%dT%H:%M:%SZ', 'now'));
