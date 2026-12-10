-- +goose Up
-- An access token reads and calls. Its maker may also let it manage what a
-- namespace holds: connections, their credentials, and which tools are
-- offered. Off unless granted, and off for every token made before this.
ALTER TABLE toolrack.tokens ADD COLUMN manage boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE toolrack.tokens DROP COLUMN manage;
