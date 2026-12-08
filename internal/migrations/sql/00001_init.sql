-- +goose Up
-- Instance metadata: a single row identifying this toolrack installation.
-- Feature tables arrive in later migrations.
CREATE TABLE toolrack.instance (
    id          smallint    PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    created_at  timestamptz NOT NULL DEFAULT now()
);
INSERT INTO toolrack.instance DEFAULT VALUES;

-- +goose Down
DROP TABLE toolrack.instance;
