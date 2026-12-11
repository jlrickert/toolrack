-- +goose Up
-- A rack includes connections. Including one brings every tool it offers,
-- at a starting mode, until a tool is given a setting of its own. set_at
-- is when the starting mode was last set: a tool its server adds after
-- that is not given a direct starting mode until a person looks.
CREATE TABLE toolrack.rack_connections (
    rack_id       bigint      NOT NULL REFERENCES toolrack.racks (id) ON DELETE CASCADE,
    connection_id bigint      NOT NULL REFERENCES toolrack.connections (id) ON DELETE CASCADE,
    mode          text        NOT NULL,
    set_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (rack_id, connection_id),
    CONSTRAINT rack_connections_mode CHECK (mode IN ('off', 'direct'))
);
CREATE INDEX rack_connections_connection_id ON toolrack.rack_connections (connection_id);

-- A rack that offers a tool includes the tool's connection, with every
-- other tool of it off, which is what it offered before.
INSERT INTO toolrack.rack_connections (rack_id, connection_id, mode)
SELECT DISTINCT rt.rack_id, t.connection_id, 'off'
FROM toolrack.rack_tools rt JOIN toolrack.tools t ON t.id = rt.tool_id;

-- A tool's row in a rack is its own setting there, which may now be off:
-- a tool with no row follows its connection's starting mode.
ALTER TABLE toolrack.rack_tools
    DROP CONSTRAINT rack_tools_mode,
    ADD CONSTRAINT rack_tools_mode CHECK (mode IN ('off', 'direct'));

-- +goose Down
-- Each rack keeps what it offered: a tool that was direct by its
-- connection's starting mode gets a row saying so.
INSERT INTO toolrack.rack_tools (rack_id, tool_id, mode)
SELECT rc.rack_id, t.id, 'direct'
FROM toolrack.rack_connections rc
JOIN toolrack.tools t ON t.connection_id = rc.connection_id
WHERE rc.mode = 'direct' AND t.first_seen_at <= rc.set_at
ON CONFLICT DO NOTHING;
DELETE FROM toolrack.rack_tools WHERE mode <> 'direct';
ALTER TABLE toolrack.rack_tools
    DROP CONSTRAINT rack_tools_mode,
    ADD CONSTRAINT rack_tools_mode CHECK (mode IN ('direct'));
DROP TABLE toolrack.rack_connections;
