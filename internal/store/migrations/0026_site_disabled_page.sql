-- The text of a site's disabled page. Empty means the built-in page. The text
-- is checked by nginx.CheckDisabledPage before it reaches a site file.

ALTER TABLE sites ADD COLUMN disabled_page TEXT NOT NULL DEFAULT '';
