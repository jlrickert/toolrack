-- +goose Up
-- Access tokens: what the CLI, a script, or an agent presents instead of a
-- browser session. The token is a random value shown once; only its SHA-256
-- is stored.
CREATE TABLE toolrack.tokens (
    id           bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id      bigint      NOT NULL REFERENCES toolrack.users (id) ON DELETE CASCADE,
    name         text        NOT NULL,
    -- 'personal' is made on the account page; 'cli' by `toolrack login`.
    kind         text        NOT NULL CHECK (kind IN ('personal', 'cli')),
    token_hash   text        NOT NULL UNIQUE,
    -- The token's first characters, so a person can tell their tokens apart.
    prefix       text        NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    -- NULL means the token does not expire.
    expires_at   timestamptz,
    last_used_at timestamptz,
    revoked_at   timestamptz
);
CREATE INDEX tokens_user_id ON toolrack.tokens (user_id);

-- Sign-ins the CLI has started and a person has yet to approve in a
-- browser. Both codes are stored only as SHA-256.
CREATE TABLE toolrack.device_codes (
    device_hash    text        PRIMARY KEY,
    user_code_hash text        NOT NULL UNIQUE,
    -- What the CLI calls the machine it runs on. Shown to the approver; it
    -- is whatever the requester sent, so it proves nothing.
    client_name    text        NOT NULL DEFAULT '',
    -- 'pending', 'approved', or 'denied'.
    status         text        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'denied')),
    user_id        bigint      REFERENCES toolrack.users (id) ON DELETE CASCADE,
    created_at     timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz NOT NULL,
    last_polled_at timestamptz
);
CREATE INDEX device_codes_expires_at ON toolrack.device_codes (expires_at);

-- +goose Down
DROP TABLE toolrack.device_codes;
DROP TABLE toolrack.tokens;
