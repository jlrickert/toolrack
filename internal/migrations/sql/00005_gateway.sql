-- +goose Up
-- A connection is a source of tools that one user owns: an MCP server
-- toolrackd reaches for them.
CREATE TABLE toolrack.connections (
    id             bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id        bigint      NOT NULL REFERENCES toolrack.users (id) ON DELETE CASCADE,
    -- The first part of every tool name an agent sees: <name>__<tool>.
    name           text        NOT NULL,
    kind           text        NOT NULL,
    address        text        NOT NULL,
    -- How the credential is sent: not at all, as a bearer token, or in the
    -- header named by auth_header.
    auth_kind      text        NOT NULL DEFAULT 'none',
    auth_header    text        NOT NULL DEFAULT '',
    -- The credential, sealed with the key identified by key_id. Nothing
    -- returns it; see internal/secretbox.
    credential     bytea,
    key_id         text        NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    -- When the tools were last listed, and whether that worked. The cause of
    -- a failure goes to the log, not here.
    listed_at      timestamptz,
    list_failed    boolean     NOT NULL DEFAULT false,
    CONSTRAINT connections_user_name UNIQUE (user_id, name),
    -- Constraints are named so a later migration can replace one.
    CONSTRAINT connections_kind CHECK (kind IN ('remote')),
    CONSTRAINT connections_auth_kind CHECK (auth_kind IN ('none', 'bearer', 'header')),
    -- A header name exactly when the credential goes in a header.
    CONSTRAINT connections_auth_header CHECK ((auth_kind = 'header') = (auth_header <> '')),
    -- A key exactly when there is a credential, and no credential without
    -- a way to send it.
    CONSTRAINT connections_key CHECK ((credential IS NULL) = (key_id = '')),
    CONSTRAINT connections_credential CHECK (auth_kind <> 'none' OR credential IS NULL)
);

-- The catalog: what each connection offered when it was last listed.
CREATE TABLE toolrack.tools (
    id            bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    connection_id bigint      NOT NULL REFERENCES toolrack.connections (id) ON DELETE CASCADE,
    name          text        NOT NULL,
    -- The definition as the upstream gave it. It is someone else's text.
    title         text        NOT NULL DEFAULT '',
    description   text        NOT NULL DEFAULT '',
    input_schema  jsonb       NOT NULL,
    -- The upstream's own claim that the tool changes nothing. A suggestion
    -- to its owner, never a rule.
    read_only     boolean     NOT NULL DEFAULT false,
    -- hash is of the name, title, description, and schema: what an agent
    -- is shown. accepted_hash is the definition the
    -- owner last looked at; while they differ, the tool is held back. The
    -- accepted definition is kept so the owner can see what changed.
    hash                 text  NOT NULL,
    accepted_hash        text  NOT NULL,
    accepted_title       text  NOT NULL DEFAULT '',
    accepted_description text  NOT NULL DEFAULT '',
    accepted_schema      jsonb NOT NULL,
    mode          text        NOT NULL DEFAULT 'hidden',
    first_seen_at timestamptz NOT NULL DEFAULT now(),
    -- Set when the upstream stopped offering the tool.
    missing_at    timestamptz,
    CONSTRAINT tools_connection_name UNIQUE (connection_id, name),
    CONSTRAINT tools_mode CHECK (mode IN ('hidden', 'direct'))
);

-- One row per call an agent made. No arguments and no results are kept.
CREATE TABLE toolrack.calls (
    id            bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id       bigint      NOT NULL REFERENCES toolrack.users (id) ON DELETE CASCADE,
    -- The access token or the CLI sign-in the caller presented. At most one
    -- is set, and neither once that credential is gone.
    token_id      bigint      REFERENCES toolrack.tokens (id) ON DELETE SET NULL,
    cli_session_id bigint     REFERENCES toolrack.cli_sessions (id) ON DELETE SET NULL,
    connection_id bigint      REFERENCES toolrack.connections (id) ON DELETE SET NULL,
    tool          text        NOT NULL,
    args_hash     text        NOT NULL,
    -- 'ok', 'tool_error' (the upstream ran it and reported an error), or
    -- 'failed' (the upstream could not be reached or did not answer).
    outcome       text        NOT NULL,
    duration_ms   integer     NOT NULL,
    called_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT calls_outcome CHECK (outcome IN ('ok', 'tool_error', 'failed'))
);
-- Old records are removed by age.
CREATE INDEX calls_called_at ON toolrack.calls (called_at);
-- These two serve the foreign keys: removing a user or a connection must
-- not read every call.
CREATE INDEX calls_user_id ON toolrack.calls (user_id, called_at);
CREATE INDEX calls_connection_id ON toolrack.calls (connection_id);

-- +goose Down
DROP TABLE toolrack.calls;
DROP TABLE toolrack.tools;
DROP TABLE toolrack.connections;
