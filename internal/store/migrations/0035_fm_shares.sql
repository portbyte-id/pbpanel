-- Public share links for the file manager.
--
-- A link is `/s/<token>`, where the token is 32 random bytes: it says nothing
-- about the file. `token_hash` (SHA-256) is what a public request is looked up
-- by. `token_sealed` is the same token encrypted with data/secret.key, so the
-- panel can show the link again while a copy of this database cannot.
CREATE TABLE fm_shares (
    id               TEXT PRIMARY KEY,
    token_hash       TEXT NOT NULL UNIQUE,
    token_sealed     TEXT NOT NULL,
    -- The file's real path, symlinks resolved, at the time it was shared.
    path             TEXT NOT NULL,
    created_at       TEXT NOT NULL,
    -- Empty for a link that does not expire.
    expires_at       TEXT NOT NULL DEFAULT '',
    downloads        INTEGER NOT NULL DEFAULT 0,
    last_download_at TEXT NOT NULL DEFAULT ''
);
