-- +goose Up
-- What a program presents in place of a browser session: access tokens, the
-- CLI's sign-ins, and the sign-ins the CLI has started that wait for a
-- person's approval.

-- Access tokens: what a script or an agent presents instead of a browser
-- session. A person makes one on their account page. The token is a random
-- value shown once; only its SHA-256 is stored.
CREATE TABLE toolrack.tokens (
    id           bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id      bigint      NOT NULL REFERENCES toolrack.users (id) ON DELETE CASCADE,
    name         text        NOT NULL,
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

-- CLI sign-ins: what `toolrack login` leaves on a machine. One ends when it
-- has not been used for a while, and each use moves expires_at forward. The
-- secret is shown once to the CLI; only its SHA-256 is stored.
CREATE TABLE toolrack.cli_sessions (
    id           bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id      bigint      NOT NULL REFERENCES toolrack.users (id) ON DELETE CASCADE,
    -- What the CLI calls the machine it runs on. It is whatever the CLI
    -- sent, so it proves nothing.
    name         text        NOT NULL,
    secret_hash  text        NOT NULL UNIQUE,
    -- The secret's first characters, to tell sign-ins apart.
    prefix       text        NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL
);
CREATE INDEX cli_sessions_user_id ON toolrack.cli_sessions (user_id);
CREATE INDEX cli_sessions_expires_at ON toolrack.cli_sessions (expires_at);

-- Sign-ins the CLI has started and a person has yet to approve in a
-- browser. Both codes are stored only as SHA-256.
CREATE TABLE toolrack.device_codes (
    device_hash    text        PRIMARY KEY,
    user_code_hash text        NOT NULL UNIQUE,
    -- What the CLI calls the machine it runs on. Shown to the approver; it
    -- is whatever the requester sent, so it proves nothing.
    client_name    text        NOT NULL DEFAULT '',
    -- The network address the request to start came from, as toolrackd saw
    -- it. Shown to the approver beside the time, so that a sign-in someone
    -- else started stands out.
    remote_addr    text        NOT NULL DEFAULT '',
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
DROP TABLE toolrack.cli_sessions;
DROP TABLE toolrack.tokens;
