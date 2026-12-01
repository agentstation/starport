-- A directory user name is unique without case, and a SCIM filter reads a
-- user by its user name or its external ID. Identity derives one fixed-width
-- key from each value, so every dialect compares the same bytes. A user that
-- no directory provisioned has no key. NULL keys never collide, so the unique
-- index binds directory users alone.
--
-- The columns start empty. The directory profile ships in the same release
-- as this migration, so no store that a released build wrote holds a
-- directory user, and no existing row can hold a duplicate key. A row that
-- an unreleased build wrote with a profile and no key stays outside the
-- directory listing until its next write stores the key.
ALTER TABLE users ADD COLUMN IF NOT EXISTS directory_user_key TEXT;
ALTER TABLE users ADD COLUMN IF NOT EXISTS directory_external_key TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS users_directory_user_key ON users (directory_user_key);
CREATE INDEX IF NOT EXISTS users_directory_external_key ON users (directory_external_key);
