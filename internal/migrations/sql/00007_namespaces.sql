-- +goose Up
-- A namespace is what owns connections and the calls made through them.
-- Every person has a personal one, named after them and removed with them.
-- A shared one is nobody's own, and nothing here makes one. Because a
-- person's namespace carries their username and names are unique here,
-- usernames and namespace names are one pool.
CREATE TABLE toolrack.namespaces (
    id          bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        text        NOT NULL,
    kind        text        NOT NULL,
    -- The person a personal namespace belongs to.
    user_id     bigint      REFERENCES toolrack.users (id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT namespaces_name UNIQUE (name),
    CONSTRAINT namespaces_name_lower CHECK (name = lower(name)),
    CONSTRAINT namespaces_kind CHECK (kind IN ('personal', 'shared')),
    -- A person exactly when the namespace is personal, and one each.
    CONSTRAINT namespaces_personal CHECK ((kind = 'personal') = (user_id IS NOT NULL)),
    CONSTRAINT namespaces_user UNIQUE (user_id)
);

INSERT INTO toolrack.namespaces (name, kind, user_id)
SELECT username, 'personal', id FROM toolrack.users ORDER BY id;

-- Connections move from their person to that person's namespace.
ALTER TABLE toolrack.connections
    ADD COLUMN namespace_id bigint REFERENCES toolrack.namespaces (id) ON DELETE CASCADE;
UPDATE toolrack.connections c SET namespace_id = n.id
    FROM toolrack.namespaces n WHERE n.user_id = c.user_id;

-- A stored credential is sealed to its connection and that connection's
-- owner. The owner is now a namespace, and only toolrackd can seal, so a
-- stored credential cannot be carried over: it is removed, and the
-- connection asks for it again. How it is sent is kept.
UPDATE toolrack.connections SET credential = NULL, key_id = '' WHERE credential IS NOT NULL;

DROP INDEX toolrack.connections_relay_server;
ALTER TABLE toolrack.connections
    ALTER COLUMN namespace_id SET NOT NULL,
    DROP CONSTRAINT connections_user_name,
    DROP COLUMN user_id,
    ADD CONSTRAINT connections_namespace_name UNIQUE (namespace_id, name);
CREATE UNIQUE INDEX connections_relay_server ON toolrack.connections (namespace_id, relay_name, relay_server)
    WHERE kind = 'relay';

-- A call is recorded for the namespace whose connection it went through.
-- user_id stays, and now says only who made the call.
ALTER TABLE toolrack.calls
    ADD COLUMN namespace_id bigint REFERENCES toolrack.namespaces (id) ON DELETE CASCADE;
UPDATE toolrack.calls c SET namespace_id = n.id
    FROM toolrack.namespaces n WHERE n.user_id = c.user_id;
ALTER TABLE toolrack.calls ALTER COLUMN namespace_id SET NOT NULL;
-- Serves the foreign key, and reading one namespace's calls by time.
CREATE INDEX calls_namespace_id ON toolrack.calls (namespace_id, called_at);

-- +goose Down
-- The credentials removed on the way up do not come back.
DROP INDEX toolrack.calls_namespace_id;
ALTER TABLE toolrack.calls DROP COLUMN namespace_id;

ALTER TABLE toolrack.connections
    ADD COLUMN user_id bigint REFERENCES toolrack.users (id) ON DELETE CASCADE;
UPDATE toolrack.connections c SET user_id = n.user_id
    FROM toolrack.namespaces n WHERE n.id = c.namespace_id;
-- A connection of a namespace that is nobody's own has no person to go back to.
DELETE FROM toolrack.connections WHERE user_id IS NULL;
DROP INDEX toolrack.connections_relay_server;
ALTER TABLE toolrack.connections
    ALTER COLUMN user_id SET NOT NULL,
    DROP CONSTRAINT connections_namespace_name,
    DROP COLUMN namespace_id,
    ADD CONSTRAINT connections_user_name UNIQUE (user_id, name);
CREATE UNIQUE INDEX connections_relay_server ON toolrack.connections (user_id, relay_name, relay_server)
    WHERE kind = 'relay';

DROP TABLE toolrack.namespaces;
