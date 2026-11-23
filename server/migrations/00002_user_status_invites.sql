-- +goose Up
-- password_hash is NULL until an invited User sets a password.
ALTER TABLE users
    ALTER COLUMN password_hash DROP NOT NULL,
    ADD COLUMN status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'invited', 'deactivated')),
    ADD COLUMN last_login_at timestamptz,
    ADD COLUMN invite_token_hash bytea UNIQUE,
    ADD COLUMN invite_expires_at timestamptz,
    ADD CONSTRAINT users_invited_has_no_password CHECK (status <> 'invited' OR password_hash IS NULL),
    ADD CONSTRAINT users_active_has_password CHECK (status <> 'active' OR password_hash IS NOT NULL);

-- +goose Down
DELETE FROM users WHERE password_hash IS NULL;
ALTER TABLE users
    DROP COLUMN invite_expires_at,
    DROP COLUMN invite_token_hash,
    DROP COLUMN last_login_at,
    DROP COLUMN status,
    ALTER COLUMN password_hash SET NOT NULL;
