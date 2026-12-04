-- The private key a certificate was made with (development plan M6 addendum).
--
-- Values are the ones the panel offers an order for (ec256, ec384, rsa2048,
-- rsa4096) and, for an uploaded certificate, the algorithm of the key that was
-- pasted (rsa, ecdsa, ed25519).
--
-- key_type_override holds the key chosen for this one certificate, when the
-- order named one; empty means the order took the tls.acme.key_type setting, and
-- a renewal takes it again. Changing the setting therefore re-keys the
-- certificates that did not override it, and leaves the others alone.
--
-- The default is ec256 because every certificate issued before these columns
-- existed was made with an ECDSA P-256 key; the existing rows are exactly that,
-- and none of them overrides, so they follow the setting from now on.

ALTER TABLE certs ADD COLUMN key_type TEXT NOT NULL DEFAULT 'ec256';
ALTER TABLE certs ADD COLUMN key_type_override TEXT NOT NULL DEFAULT '';
