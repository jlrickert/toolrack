-- +goose Up
-- A project is a directory on a person's machine whose own MCP servers
-- `toolrack mcp` forwards while an agent works there. Its key is made on
-- that machine from the directory, and its label is the directory's name.
CREATE TABLE toolrack.projects (
    id           bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    namespace_id bigint      NOT NULL REFERENCES toolrack.namespaces (id) ON DELETE CASCADE,
    key          text        NOT NULL,
    label        text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    seen_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT projects_namespace_key UNIQUE (namespace_id, key),
    CONSTRAINT projects_key CHECK (key ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(key) <= 32),
    CONSTRAINT projects_label CHECK (char_length(label) <= 64)
);

-- A project's servers are connections of their own: they belong to the
-- project, are named within it, and are in no rack.
ALTER TABLE toolrack.connections
    ADD COLUMN project_id bigint REFERENCES toolrack.projects (id) ON DELETE CASCADE,
    ADD CONSTRAINT connections_project CHECK (project_id IS NULL OR kind = 'relay'),
    DROP CONSTRAINT connections_namespace_name;
CREATE INDEX connections_project_id ON toolrack.connections (project_id);
CREATE UNIQUE INDEX connections_namespace_name ON toolrack.connections (namespace_id, name)
    WHERE project_id IS NULL;
CREATE UNIQUE INDEX connections_project_name ON toolrack.connections (project_id, name)
    WHERE project_id IS NOT NULL;
DROP INDEX toolrack.connections_relay_server;
CREATE UNIQUE INDEX connections_relay_server ON toolrack.connections (namespace_id, relay_name, relay_server)
    WHERE kind = 'relay' AND project_id IS NULL;

-- The mode of a project's tool is the one the project's file gives it. It
-- is kept on the tool, since no rack holds it.
ALTER TABLE toolrack.tools
    ADD COLUMN project_mode text,
    ADD COLUMN project_rule text,
    ADD CONSTRAINT tools_project_mode CHECK (project_mode IS NULL OR project_mode IN ('off', 'direct', 'draft', 'custom')),
    ADD CONSTRAINT tools_project_rule CHECK (
        (project_rule IS NOT NULL) = (project_mode IS NOT DISTINCT FROM 'custom')
        AND (project_rule IS NULL OR char_length(project_rule) BETWEEN 1 AND 1000));

-- +goose Down
ALTER TABLE toolrack.tools
    DROP CONSTRAINT tools_project_rule,
    DROP CONSTRAINT tools_project_mode,
    DROP COLUMN project_rule,
    DROP COLUMN project_mode;
DELETE FROM toolrack.connections WHERE project_id IS NOT NULL;
DROP INDEX toolrack.connections_relay_server;
CREATE UNIQUE INDEX connections_relay_server ON toolrack.connections (namespace_id, relay_name, relay_server)
    WHERE kind = 'relay';
DROP INDEX toolrack.connections_project_name;
DROP INDEX toolrack.connections_namespace_name;
DROP INDEX toolrack.connections_project_id;
ALTER TABLE toolrack.connections
    DROP CONSTRAINT connections_project,
    DROP COLUMN project_id,
    ADD CONSTRAINT connections_namespace_name UNIQUE (namespace_id, name);
DROP TABLE toolrack.projects;
