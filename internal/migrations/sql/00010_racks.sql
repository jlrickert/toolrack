-- +goose Up
-- A rack is a named set of a namespace's tools, each with a mode. An agent
-- is served one rack. A tool's mode was the tool's own; it is now the mode
-- the tool has in a rack, so the same tool can be offered in one rack and
-- not in another.
CREATE TABLE toolrack.racks (
    id           bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    namespace_id bigint      NOT NULL REFERENCES toolrack.namespaces (id) ON DELETE CASCADE,
    name         text        NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT racks_namespace_name UNIQUE (namespace_id, name),
    CONSTRAINT racks_name CHECK (name ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(name) <= 32)
);

-- A row says a tool is in a rack, and how a call to it runs. A tool with
-- no row in a rack is hidden from an agent served that rack.
CREATE TABLE toolrack.rack_tools (
    rack_id bigint NOT NULL REFERENCES toolrack.racks (id) ON DELETE CASCADE,
    tool_id bigint NOT NULL REFERENCES toolrack.tools (id) ON DELETE CASCADE,
    mode    text   NOT NULL,
    PRIMARY KEY (rack_id, tool_id),
    CONSTRAINT rack_tools_mode CHECK (mode IN ('direct'))
);
CREATE INDEX rack_tools_tool_id ON toolrack.rack_tools (tool_id);

-- Every namespace starts with a rack named default, and the modes people
-- set so far are that rack's.
INSERT INTO toolrack.racks (namespace_id, name)
SELECT id, 'default' FROM toolrack.namespaces ORDER BY id;

INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode)
SELECT r.id, t.id, t.mode
FROM toolrack.tools t
JOIN toolrack.connections c ON c.id = t.connection_id
JOIN toolrack.racks r ON r.namespace_id = c.namespace_id AND r.name = 'default'
WHERE t.mode = 'direct';

ALTER TABLE toolrack.tools DROP COLUMN mode;

-- An access token is made for one rack. Those made before racks are for
-- their person's default. A token whose rack is removed is revoked with it.
ALTER TABLE toolrack.tokens
    ADD COLUMN rack_id bigint REFERENCES toolrack.racks (id) ON DELETE SET NULL;
UPDATE toolrack.tokens k SET rack_id = r.id
    FROM toolrack.namespaces n JOIN toolrack.racks r ON r.namespace_id = n.id AND r.name = 'default'
    WHERE n.user_id = k.user_id;
CREATE INDEX tokens_rack_id ON toolrack.tokens (rack_id);

-- A call record names the rack the call came through.
ALTER TABLE toolrack.calls
    ADD COLUMN rack_id bigint REFERENCES toolrack.racks (id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE toolrack.calls DROP COLUMN rack_id;
ALTER TABLE toolrack.tokens DROP COLUMN rack_id;

-- A tool's mode is again its own: the one it has in the default rack.
ALTER TABLE toolrack.tools ADD COLUMN mode text NOT NULL DEFAULT 'hidden';
ALTER TABLE toolrack.tools ADD CONSTRAINT tools_mode CHECK (mode IN ('hidden', 'direct'));
UPDATE toolrack.tools t SET mode = rt.mode
    FROM toolrack.rack_tools rt JOIN toolrack.racks r ON r.id = rt.rack_id AND r.name = 'default'
    WHERE rt.tool_id = t.id;

DROP TABLE toolrack.rack_tools;
DROP TABLE toolrack.racks;
