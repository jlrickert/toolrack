-- +goose Up
-- A raise: until a time, a call to one tool in one rack runs at once where
-- it would have needed a draft. It lifts a draft or a custom tool and never
-- turns one on, so nothing but a call reads it. One row per tool and rack:
-- granting again replaces the time.
CREATE TABLE toolrack.raises (
    rack_id    bigint      NOT NULL REFERENCES toolrack.racks (id) ON DELETE CASCADE,
    tool_id    bigint      NOT NULL REFERENCES toolrack.tools (id) ON DELETE CASCADE,
    until      timestamptz NOT NULL,
    granted_by bigint      REFERENCES toolrack.users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (rack_id, tool_id)
);
CREATE INDEX raises_tool_id ON toolrack.raises (tool_id);
CREATE INDEX raises_until ON toolrack.raises (until);

-- Whether a call ran because of a raise.
ALTER TABLE toolrack.calls ADD COLUMN raised boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE toolrack.calls DROP COLUMN raised;
DROP TABLE toolrack.raises;
