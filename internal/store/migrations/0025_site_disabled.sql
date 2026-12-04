-- The "site is disabled" page (off by default). While it is on, the site file
-- answers "/" with the page and omits the PHP and proxy parts; the site's files
-- and routes are kept, so turning it off restores the site as it was.

ALTER TABLE sites ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0;
