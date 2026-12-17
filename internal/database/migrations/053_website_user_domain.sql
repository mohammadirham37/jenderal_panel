-- The domain a website's system user was derived from. Empty means the
-- current domain; it is filled in when the primary domain is changed, so the
-- user name safety checks keep recognising the site's existing user.
ALTER TABLE websites ADD COLUMN user_domain TEXT NOT NULL DEFAULT '';
