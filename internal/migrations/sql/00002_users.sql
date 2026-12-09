-- +goose Up
-- People who can sign in. A user signs in with a password, through an OpenID
-- Connect provider, or both.
CREATE TABLE toolrack.users (
    id                   bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- Lower-case; the application validates and normalizes it before writing.
    username             text        NOT NULL UNIQUE CHECK (username = lower(username)),
    display_name         text        NOT NULL DEFAULT '',
    email                text        NOT NULL DEFAULT '',
    -- An Argon2id hash in PHC string format. NULL when the user has no
    -- password and signs in only through a provider.
    password_hash        text,
    -- Administrator, granted inside toolrack.
    is_admin             boolean     NOT NULL DEFAULT false,
    -- Administrator, granted by the identity provider. Set again at every
    -- sign-in through the provider.
    oidc_admin           boolean     NOT NULL DEFAULT false,
    must_change_password boolean     NOT NULL DEFAULT false,
    disabled_at          timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);

-- Browser sessions. The cookie holds a random value; only its SHA-256 is
-- stored, so reading this table does not let anyone take over a session.
CREATE TABLE toolrack.sessions (
    id_hash      text        PRIMARY KEY,
    user_id      bigint      NOT NULL REFERENCES toolrack.users (id) ON DELETE CASCADE,
    -- Sent back by forms and scripts to prove a request came from our pages.
    csrf_token   text        NOT NULL,
    -- How the session was opened: 'password' or 'oidc'.
    method       text        NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL
);
CREATE INDEX sessions_user_id ON toolrack.sessions (user_id);
CREATE INDEX sessions_expires_at ON toolrack.sessions (expires_at);

-- +goose Down
DROP TABLE toolrack.sessions;
DROP TABLE toolrack.users;
