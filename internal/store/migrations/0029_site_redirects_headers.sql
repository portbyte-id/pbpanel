-- Redirect rules and response headers per site (redirects-headers plan, 4.1).
--
-- site_redirects holds one row per rule. `position` is the order the operator
-- set; it is what the form shows and the CSV export writes. The source is unique
-- per kind inside a site, so the same path cannot be listed twice as one kind.
-- keep_query says whether the request's query string is appended to the target.
--
-- site_headers holds one JSON document per site, the shape of nginx.HeaderConfig:
-- the security preset, CSP, CORS, custom headers and the alias redirect. A site
-- without a row has none of them.
--
-- Neither table declares a foreign key to sites: the store does not enable
-- foreign_keys, so the sites manager deletes a site's rows itself in the same
-- transaction that removes the site (as it does for site_waf).

CREATE TABLE site_redirects (
    domain     TEXT NOT NULL,
    position   INTEGER NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('exact', 'prefix', 'regex')),
    source     TEXT NOT NULL,
    target     TEXT NOT NULL,
    code       INTEGER NOT NULL CHECK (code IN (301, 302, 307, 308)),
    keep_query INTEGER NOT NULL DEFAULT 1,
    note       TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (domain, kind, source),
    UNIQUE (domain, position)
);

CREATE TABLE site_headers (
    domain TEXT PRIMARY KEY,
    json   TEXT NOT NULL
);
