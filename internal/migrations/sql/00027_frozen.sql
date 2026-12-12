-- +goose Up
-- A shared namespace can be frozen: it is read as before, nothing in it is
-- changed, and no agent is served from it, until it is thawed. Nothing in
-- this server freezes one by itself. An extension does.
ALTER TABLE toolrack.namespaces ADD COLUMN frozen_at timestamptz;

-- +goose Down
ALTER TABLE toolrack.namespaces DROP COLUMN frozen_at;
