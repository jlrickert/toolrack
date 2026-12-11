-- +goose Up
-- A tool, or a connection's starting mode, may be draft: an agent sees the
-- tool, and a call to it runs only as a step of a draft a person applies.
ALTER TABLE toolrack.rack_connections
    DROP CONSTRAINT rack_connections_mode,
    ADD CONSTRAINT rack_connections_mode CHECK (mode IN ('off', 'direct', 'draft'));
ALTER TABLE toolrack.rack_tools
    DROP CONSTRAINT rack_tools_mode,
    ADD CONSTRAINT rack_tools_mode CHECK (mode IN ('off', 'direct', 'draft'));

-- A draft is a list of calls an agent wrote for a person to read and apply.
-- It belongs to one rack. version counts every change an agent makes to it,
-- so that a person applies the draft they read and no later one. note is
-- what a person said when sending it back.
CREATE TABLE toolrack.drafts (
    id             bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    namespace_id   bigint      NOT NULL REFERENCES toolrack.namespaces (id) ON DELETE CASCADE,
    rack_id        bigint      NOT NULL REFERENCES toolrack.racks (id) ON DELETE CASCADE,
    -- Who made it and with which credential, as for a call.
    user_id        bigint      REFERENCES toolrack.users (id) ON DELETE SET NULL,
    token_id       bigint      REFERENCES toolrack.tokens (id) ON DELETE SET NULL,
    cli_session_id bigint      REFERENCES toolrack.cli_sessions (id) ON DELETE SET NULL,
    title          text        NOT NULL,
    summary        text        NOT NULL DEFAULT '',
    state          text        NOT NULL DEFAULT 'open',
    version        integer     NOT NULL DEFAULT 1,
    note           text        NOT NULL DEFAULT '',
    -- Who applied or discarded it, when a person did.
    closed_by      bigint      REFERENCES toolrack.users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    closed_at      timestamptz,
    CONSTRAINT drafts_state CHECK (state IN ('open', 'applying', 'applied', 'discarded'))
);
CREATE INDEX drafts_namespace_id ON toolrack.drafts (namespace_id, id DESC);
CREATE INDEX drafts_rack_id ON toolrack.drafts (rack_id, id DESC);
CREATE INDEX drafts_closed_at ON toolrack.drafts (closed_at) WHERE closed_at IS NOT NULL;

-- One call of a draft. The names are kept as the agent gave them, and
-- tool_hash is the definition the tool had then: a step runs only against
-- that definition. Arguments and the result are kept, as nothing of a
-- direct call is, because reading them is what a draft is for.
--
-- 'pending' has not run. 'skipped' was left out by the person who applied
-- the draft. 'ok' and 'tool_error' are the server's answer. 'failed' did
-- not run, or its server could not be reached. 'unknown' was sent and no
-- answer was recorded: it may or may not have run.
CREATE TABLE toolrack.draft_steps (
    id            bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    draft_id      bigint      NOT NULL REFERENCES toolrack.drafts (id) ON DELETE CASCADE,
    position      integer     NOT NULL,
    connection_id bigint      REFERENCES toolrack.connections (id) ON DELETE SET NULL,
    connection    text        NOT NULL,
    tool          text        NOT NULL,
    tool_hash     text        NOT NULL,
    arguments     jsonb       NOT NULL,
    state         text        NOT NULL DEFAULT 'pending',
    result        jsonb,
    detail        text        NOT NULL DEFAULT '',
    ran_at        timestamptz,
    CONSTRAINT draft_steps_position UNIQUE (draft_id, position) DEFERRABLE INITIALLY DEFERRED,
    CONSTRAINT draft_steps_state CHECK (state IN ('pending', 'skipped', 'ok', 'tool_error', 'failed', 'unknown'))
);

-- A call says which draft it was a step of, and a call to a draft-only
-- tool that was not run is recorded as 'drafted'.
ALTER TABLE toolrack.calls
    ADD COLUMN draft_id bigint REFERENCES toolrack.drafts (id) ON DELETE SET NULL,
    DROP CONSTRAINT calls_outcome,
    ADD CONSTRAINT calls_outcome CHECK (outcome IN ('ok', 'tool_error', 'failed', 'drafted'));

-- +goose Down
DELETE FROM toolrack.calls WHERE outcome = 'drafted';
ALTER TABLE toolrack.calls
    DROP COLUMN draft_id,
    DROP CONSTRAINT calls_outcome,
    ADD CONSTRAINT calls_outcome CHECK (outcome IN ('ok', 'tool_error', 'failed'));
DROP TABLE toolrack.draft_steps;
DROP TABLE toolrack.drafts;
-- What was draft is off: nothing runs that a person would have read first.
UPDATE toolrack.rack_tools SET mode = 'off' WHERE mode = 'draft';
UPDATE toolrack.rack_connections SET mode = 'off' WHERE mode = 'draft';
ALTER TABLE toolrack.rack_tools
    DROP CONSTRAINT rack_tools_mode,
    ADD CONSTRAINT rack_tools_mode CHECK (mode IN ('off', 'direct'));
ALTER TABLE toolrack.rack_connections
    DROP CONSTRAINT rack_connections_mode,
    ADD CONSTRAINT rack_connections_mode CHECK (mode IN ('off', 'direct'));
