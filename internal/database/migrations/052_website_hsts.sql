-- Opt-in HTTP Strict Transport Security on the site's HTTPS vhosts.
ALTER TABLE websites ADD COLUMN hsts_enabled INTEGER NOT NULL DEFAULT 0;
