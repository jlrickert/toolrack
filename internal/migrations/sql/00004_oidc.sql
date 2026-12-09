-- +goose Up
-- Links between a user and an account at an OpenID Connect provider. The
-- issuer and subject together are the provider's stable name for a person;
-- nothing else (not a username, not an email) identifies them.
CREATE TABLE toolrack.identities (
    id            bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id       bigint      NOT NULL REFERENCES toolrack.users (id) ON DELETE CASCADE,
    issuer        text        NOT NULL,
    subject       text        NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (issuer, subject)
);
CREATE INDEX identities_user_id ON toolrack.identities (user_id);

-- Sign-ins through a provider that have started and not yet come back. A
-- row is used once and then deleted.
CREATE TABLE toolrack.oidc_states (
    -- SHA-256 of the state value that travels through the provider.
    state_hash   text        PRIMARY KEY,
    -- SHA-256 of a value held in a cookie by the browser that started the
    -- sign-in, so no other browser can finish it.
    browser_hash text        NOT NULL,
    -- The PKCE verifier and the nonce the ID token must repeat.
    verifier     text        NOT NULL,
    nonce        text        NOT NULL,
    -- Where to send the person afterwards: a path on this server.
    next         text        NOT NULL DEFAULT '/',
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL
);
CREATE INDEX oidc_states_expires_at ON toolrack.oidc_states (expires_at);

-- +goose Down
DROP TABLE toolrack.oidc_states;
DROP TABLE toolrack.identities;
