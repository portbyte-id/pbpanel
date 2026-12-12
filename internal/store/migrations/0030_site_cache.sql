-- The site's page cache settings (caching plan D1 to D9). One row per site that
-- has ever had a cache setting; no row means the cache is off and the defaults
-- apply. json holds a cache.Config, so adding a field needs no migration.
--
-- Deleting a site deletes its row. The zone directories are removed by the sites
-- package, which owns the files.

CREATE TABLE site_cache (
    domain TEXT PRIMARY KEY REFERENCES sites (domain) ON DELETE CASCADE,
    json   TEXT NOT NULL
);
