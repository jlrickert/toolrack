-- +goose Up
-- The theme a person chose for the interface, by its name. Empty is the
-- default one.
ALTER TABLE toolrack.users ADD COLUMN theme text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE toolrack.users DROP COLUMN theme;
