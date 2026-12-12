-- +goose Up
-- People a provider vouched for whom toolrack has not seen, between coming
-- back from the provider and choosing a username. Nothing else exists for
-- them yet: no user, no namespace, no session. A row is used once and then
-- deleted, and one nobody finished expires.
CREATE TABLE toolrack.oidc_signups (
    -- SHA-256 of a value held in a cookie by the browser that signed in at
    -- the provider, so no other browser can choose for them.
    secret_hash  text        PRIMARY KEY,
    -- The provider's stable name for the person.
    issuer       text        NOT NULL,
    subject      text        NOT NULL,
    -- What the provider said of them: its username is only what the page
    -- starts from.
    username     text        NOT NULL DEFAULT '',
    display_name text        NOT NULL DEFAULT '',
    email        text        NOT NULL DEFAULT '',
    -- Whether the provider makes them an administrator.
    admin        boolean     NOT NULL DEFAULT false,
    -- Where to send the person afterwards: a path on this server.
    next         text        NOT NULL DEFAULT '/',
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL
);
CREATE INDEX oidc_signups_expires_at ON toolrack.oidc_signups (expires_at);

-- +goose Down
DROP TABLE toolrack.oidc_signups;
