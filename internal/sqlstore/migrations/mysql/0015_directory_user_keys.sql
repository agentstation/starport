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
--
-- A key is 64 hexadecimal characters, inside the 191-character index bound.
-- MySQL auto-commits DDL, so this file is one ALTER TABLE statement, which
-- MySQL applies whole or not at all. The runner refuses an automatic retry
-- after an interrupted attempt until an operator reconciles it.
ALTER TABLE users
    ADD COLUMN directory_user_key VARCHAR(64) NULL,
    ADD COLUMN directory_external_key VARCHAR(64) NULL,
    ADD UNIQUE INDEX users_directory_user_key (directory_user_key),
    ADD INDEX users_directory_external_key (directory_external_key);
