-- +goose Up
-- A third kind of connection: one whose tools come from a connector
-- service the operator runs. toolrackd knows it by the connector's name and
-- by a key it made for the account there. It has no address of its own and
-- no credential: both are the operator's, in toolrackd's configuration.
ALTER TABLE toolrack.connections
    ADD COLUMN connector   text NOT NULL DEFAULT '',
    ADD COLUMN account_key text NOT NULL DEFAULT '',
    DROP CONSTRAINT connections_kind,
    ADD CONSTRAINT connections_kind CHECK (kind IN ('remote', 'relay', 'hosted')),
    DROP CONSTRAINT connections_relay,
    ADD CONSTRAINT connections_relay CHECK (
        CASE kind
            WHEN 'relay' THEN relay_name <> '' AND relay_server <> '' AND address = '' AND auth_kind = 'none'
            WHEN 'hosted' THEN relay_name = '' AND relay_server = '' AND address = '' AND auth_kind = 'none'
            ELSE relay_name = '' AND relay_server = '' AND address <> ''
        END),
    ADD CONSTRAINT connections_hosted CHECK (
        (kind = 'hosted') = (connector <> '') AND (kind = 'hosted') = (account_key <> ''));

-- One connection for each connector in a namespace, and one account for
-- each key.
CREATE UNIQUE INDEX connections_connector ON toolrack.connections (namespace_id, connector)
    WHERE kind = 'hosted';
CREATE UNIQUE INDEX connections_account_key ON toolrack.connections (account_key)
    WHERE kind = 'hosted';

-- A connector names features, each covering some of its tools. A tool keeps
-- the feature it was listed under, or none.
ALTER TABLE toolrack.tools ADD COLUMN feature text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE toolrack.tools DROP COLUMN feature;
DELETE FROM toolrack.connections WHERE kind = 'hosted';
DROP INDEX toolrack.connections_account_key;
DROP INDEX toolrack.connections_connector;
ALTER TABLE toolrack.connections
    DROP CONSTRAINT connections_hosted,
    DROP CONSTRAINT connections_relay,
    DROP CONSTRAINT connections_kind,
    ADD CONSTRAINT connections_kind CHECK (kind IN ('remote', 'relay')),
    ADD CONSTRAINT connections_relay CHECK (
        CASE kind
            WHEN 'relay' THEN relay_name <> '' AND relay_server <> '' AND address = '' AND auth_kind = 'none'
            ELSE relay_name = '' AND relay_server = '' AND address <> ''
        END),
    DROP COLUMN account_key,
    DROP COLUMN connector;
