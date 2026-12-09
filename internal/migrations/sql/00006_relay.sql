-- +goose Up
-- A second kind of connection: a server on a person's own machine, reached
-- through a relay that person runs there. toolrackd knows it by the relay's
-- name and the server's name, and by nothing else: it has no address and no
-- credential.
ALTER TABLE toolrack.connections
    ADD COLUMN relay_name   text NOT NULL DEFAULT '',
    ADD COLUMN relay_server text NOT NULL DEFAULT '',
    DROP CONSTRAINT connections_kind,
    ADD CONSTRAINT connections_kind CHECK (kind IN ('remote', 'relay')),
    ADD CONSTRAINT connections_relay CHECK (
        CASE kind
            WHEN 'relay' THEN relay_name <> '' AND relay_server <> '' AND address = '' AND auth_kind = 'none'
            ELSE relay_name = '' AND relay_server = '' AND address <> ''
        END);

-- One connection for each server a relay offers.
CREATE UNIQUE INDEX connections_relay_server ON toolrack.connections (user_id, relay_name, relay_server)
    WHERE kind = 'relay';

-- +goose Down
DELETE FROM toolrack.connections WHERE kind = 'relay';
DROP INDEX toolrack.connections_relay_server;
ALTER TABLE toolrack.connections
    DROP CONSTRAINT connections_relay,
    DROP CONSTRAINT connections_kind,
    ADD CONSTRAINT connections_kind CHECK (kind IN ('remote')),
    DROP COLUMN relay_server,
    DROP COLUMN relay_name;
