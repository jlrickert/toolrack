-- +goose Up
-- More of what a server says about a tool, kept to be shown to the tool's
-- owner: whether it says the tool may destroy, that repeating a call
-- changes nothing more, that the tool reaches outside its own system, and
-- the schema of what the tool returns. A server may leave each unsaid.
-- None is part of a tool's definition: a change to one holds no tool back.
ALTER TABLE toolrack.tools
    ADD COLUMN destructive   boolean,
    ADD COLUMN idempotent    boolean NOT NULL DEFAULT false,
    ADD COLUMN open_world    boolean,
    ADD COLUMN output_schema jsonb;

-- +goose Down
ALTER TABLE toolrack.tools
    DROP COLUMN destructive,
    DROP COLUMN idempotent,
    DROP COLUMN open_world,
    DROP COLUMN output_schema;
