-- +goose Up
-- A relay is a program on a person's machine that runs MCP servers and
-- offers them to toolrackd. There are two: one a person runs for the
-- machine (`toolrack relay`), and one `toolrack mcp` runs for the project
-- directory an agent works in. Both are remembered here, by name, so a
-- relay that is not connected is still known. A project's relay is named
-- by the key its machine makes from the directory, and labelled with the
-- directory's name.
CREATE TABLE toolrack.relays (
    id           bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    namespace_id bigint      NOT NULL REFERENCES toolrack.namespaces (id) ON DELETE CASCADE,
    directory    boolean     NOT NULL DEFAULT false,
    name         text        NOT NULL,
    label        text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    seen_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT relays_namespace_name UNIQUE (namespace_id, name),
    -- What a connection refers to, so that it cannot disagree with its
    -- relay on which of the two the relay is.
    CONSTRAINT relays_id_directory UNIQUE (id, directory),
    CONSTRAINT relays_name CHECK (name ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(name) <= 32),
    CONSTRAINT relays_label CHECK (char_length(label) <= 64)
);

INSERT INTO toolrack.relays (namespace_id, directory, name, label, created_at, seen_at)
    SELECT namespace_id, true, key, label, created_at, seen_at FROM toolrack.projects;
-- A relay was not remembered before: one is made for each name a
-- connection uses.
INSERT INTO toolrack.relays (namespace_id, name, created_at, seen_at)
    SELECT namespace_id, relay_name, min(created_at), min(created_at) FROM toolrack.connections
    WHERE kind = 'relay' AND project_id IS NULL GROUP BY namespace_id, relay_name;

-- A relay's connection names its relay by id. directory is the relay's,
-- copied here so that the indexes below can tell a person's own
-- connections from a project's.
ALTER TABLE toolrack.connections
    ADD COLUMN relay_id  bigint,
    ADD COLUMN directory boolean NOT NULL DEFAULT false;
UPDATE toolrack.connections c SET relay_id = r.id, directory = true
    FROM toolrack.projects p
    JOIN toolrack.relays r ON r.namespace_id = p.namespace_id AND r.name = p.key AND r.directory
    WHERE c.project_id = p.id;
UPDATE toolrack.connections c SET relay_id = r.id
    FROM toolrack.relays r
    WHERE c.kind = 'relay' AND c.project_id IS NULL
        AND r.namespace_id = c.namespace_id AND r.name = c.relay_name AND NOT r.directory;

DROP INDEX toolrack.connections_relay_server;
DROP INDEX toolrack.connections_project_name;
DROP INDEX toolrack.connections_namespace_name;
DROP INDEX toolrack.connections_project_id;
ALTER TABLE toolrack.connections
    DROP CONSTRAINT connections_project,
    DROP CONSTRAINT connections_relay,
    DROP COLUMN project_id,
    DROP COLUMN relay_name,
    ADD CONSTRAINT connections_relay_id FOREIGN KEY (relay_id, directory)
        REFERENCES toolrack.relays (id, directory) ON DELETE CASCADE,
    ADD CONSTRAINT connections_relay CHECK (
        CASE kind
            WHEN 'relay' THEN relay_id IS NOT NULL AND relay_server <> '' AND address = '' AND auth_kind = 'none'
            WHEN 'hosted' THEN relay_id IS NULL AND NOT directory AND relay_server = '' AND address = '' AND auth_kind = 'none'
            ELSE relay_id IS NULL AND NOT directory AND relay_server = '' AND address <> ''
        END);
DROP TABLE toolrack.projects;

CREATE INDEX connections_relay_id ON toolrack.connections (relay_id);
CREATE UNIQUE INDEX connections_namespace_name ON toolrack.connections (namespace_id, name)
    WHERE NOT directory;
CREATE UNIQUE INDEX connections_relay_name ON toolrack.connections (relay_id, name)
    WHERE directory;
CREATE UNIQUE INDEX connections_relay_server ON toolrack.connections (relay_id, relay_server)
    WHERE kind = 'relay';

-- The mode a project's file declares for a tool is kept on the tool.
ALTER TABLE toolrack.tools RENAME COLUMN project_mode TO declared_mode;
ALTER TABLE toolrack.tools RENAME COLUMN project_rule TO declared_rule;
ALTER TABLE toolrack.tools RENAME CONSTRAINT tools_project_mode TO tools_declared_mode;
ALTER TABLE toolrack.tools RENAME CONSTRAINT tools_project_rule TO tools_declared_rule;

-- +goose Down
ALTER TABLE toolrack.tools RENAME CONSTRAINT tools_declared_rule TO tools_project_rule;
ALTER TABLE toolrack.tools RENAME CONSTRAINT tools_declared_mode TO tools_project_mode;
ALTER TABLE toolrack.tools RENAME COLUMN declared_rule TO project_rule;
ALTER TABLE toolrack.tools RENAME COLUMN declared_mode TO project_mode;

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
INSERT INTO toolrack.projects (namespace_id, key, label, created_at, seen_at)
    SELECT namespace_id, name, label, created_at, seen_at FROM toolrack.relays WHERE directory;

DROP INDEX toolrack.connections_relay_server;
DROP INDEX toolrack.connections_relay_name;
DROP INDEX toolrack.connections_namespace_name;
DROP INDEX toolrack.connections_relay_id;
ALTER TABLE toolrack.connections
    DROP CONSTRAINT connections_relay,
    DROP CONSTRAINT connections_relay_id,
    ADD COLUMN relay_name text NOT NULL DEFAULT '',
    ADD COLUMN project_id bigint REFERENCES toolrack.projects (id) ON DELETE CASCADE;
UPDATE toolrack.connections c SET relay_name = r.name,
        project_id = (SELECT p.id FROM toolrack.projects p WHERE r.directory AND p.namespace_id = r.namespace_id AND p.key = r.name)
    FROM toolrack.relays r WHERE r.id = c.relay_id;
ALTER TABLE toolrack.connections
    DROP COLUMN relay_id,
    DROP COLUMN directory,
    ADD CONSTRAINT connections_project CHECK (project_id IS NULL OR kind = 'relay'),
    ADD CONSTRAINT connections_relay CHECK (
        CASE kind
            WHEN 'relay' THEN relay_name <> '' AND relay_server <> '' AND address = '' AND auth_kind = 'none'
            WHEN 'hosted' THEN relay_name = '' AND relay_server = '' AND address = '' AND auth_kind = 'none'
            ELSE relay_name = '' AND relay_server = '' AND address <> ''
        END);
DROP TABLE toolrack.relays;

CREATE INDEX connections_project_id ON toolrack.connections (project_id);
CREATE UNIQUE INDEX connections_namespace_name ON toolrack.connections (namespace_id, name)
    WHERE project_id IS NULL;
CREATE UNIQUE INDEX connections_project_name ON toolrack.connections (project_id, name)
    WHERE project_id IS NOT NULL;
CREATE UNIQUE INDEX connections_relay_server ON toolrack.connections (namespace_id, relay_name, relay_server)
    WHERE kind = 'relay' AND project_id IS NULL;
