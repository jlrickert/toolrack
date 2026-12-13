-- +goose Up
-- A person may publish a connection of their own namespace. Anyone may
-- then read its name, its description and its tools, and any person on
-- the server may add it to a namespace they run. What they add is a
-- connection of kind 'shared' that names the published one and holds no
-- address and no credential: its tools are the published connection's,
-- and a call through it goes through that connection.
ALTER TABLE toolrack.connections
    ADD COLUMN published_at timestamptz,
    -- What its owner says a published connection is for.
    ADD COLUMN description text NOT NULL DEFAULT '',
    ADD COLUMN source_id bigint REFERENCES toolrack.connections (id) ON DELETE CASCADE,
    DROP CONSTRAINT connections_kind,
    ADD CONSTRAINT connections_kind CHECK (kind IN ('remote', 'relay', 'hosted', 'shared')),
    DROP CONSTRAINT connections_relay,
    ADD CONSTRAINT connections_relay CHECK (
        CASE kind
            WHEN 'relay' THEN relay_id IS NOT NULL AND relay_server <> '' AND address = '' AND auth_kind = 'none'
            WHEN 'hosted' THEN relay_id IS NULL AND NOT directory AND relay_server = '' AND address = '' AND auth_kind = 'none'
            WHEN 'shared' THEN relay_id IS NULL AND NOT directory AND relay_server = '' AND address = '' AND auth_kind = 'none'
                AND credential IS NULL
            ELSE relay_id IS NULL AND NOT directory AND relay_server = '' AND address <> ''
        END),
    ADD CONSTRAINT connections_source CHECK ((kind = 'shared') = (source_id IS NOT NULL)),
    ADD CONSTRAINT connections_published CHECK (published_at IS NULL OR (kind IN ('remote', 'relay') AND NOT directory)),
    ADD CONSTRAINT connections_description CHECK (char_length(description) <= 500);

-- A namespace adds a published connection once.
CREATE UNIQUE INDEX connections_source ON toolrack.connections (namespace_id, source_id) WHERE source_id IS NOT NULL;
CREATE INDEX connections_source_id ON toolrack.connections (source_id) WHERE source_id IS NOT NULL;
CREATE INDEX connections_published ON toolrack.connections (name, id) WHERE published_at IS NOT NULL;

-- What an administrator of the server has decided about publishing.
-- There is one row. While people_may_publish is off nothing is published,
-- nothing published is listed, and no added connection is served.
CREATE TABLE toolrack.publishing (
    one                 boolean PRIMARY KEY DEFAULT true,
    people_may_publish  boolean NOT NULL DEFAULT false,
    CONSTRAINT publishing_one CHECK (one)
);
INSERT INTO toolrack.publishing DEFAULT VALUES;

-- A call through an added connection is recorded for the caller's
-- namespace as any call is, and once more, marked, for the namespace of
-- the connection that was published: its owner reads who used it.
ALTER TABLE toolrack.calls ADD COLUMN lent boolean NOT NULL DEFAULT false;

-- +goose Down
DELETE FROM toolrack.calls WHERE lent;
ALTER TABLE toolrack.calls DROP COLUMN lent;
DROP TABLE toolrack.publishing;
DELETE FROM toolrack.connections WHERE kind = 'shared';
DROP INDEX toolrack.connections_published;
DROP INDEX toolrack.connections_source_id;
DROP INDEX toolrack.connections_source;
ALTER TABLE toolrack.connections
    DROP CONSTRAINT connections_description,
    DROP CONSTRAINT connections_published,
    DROP CONSTRAINT connections_source,
    DROP CONSTRAINT connections_relay,
    DROP CONSTRAINT connections_kind,
    DROP COLUMN source_id,
    DROP COLUMN description,
    DROP COLUMN published_at,
    ADD CONSTRAINT connections_kind CHECK (kind IN ('remote', 'relay', 'hosted')),
    ADD CONSTRAINT connections_relay CHECK (
        CASE kind
            WHEN 'relay' THEN relay_id IS NOT NULL AND relay_server <> '' AND address = '' AND auth_kind = 'none'
            WHEN 'hosted' THEN relay_id IS NULL AND NOT directory AND relay_server = '' AND address = '' AND auth_kind = 'none'
            ELSE relay_id IS NULL AND NOT directory AND relay_server = '' AND address <> ''
        END);
