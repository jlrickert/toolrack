-- +goose Up
-- A custom tool's rule has versions. Each rule a person submits for a tool
-- in a rack is kept under the next number, and the tool's row says which
-- one a call reads. The row keeps the rule's text too, so a call costs
-- what it did.
CREATE TABLE toolrack.rule_versions (
    rack_id bigint      NOT NULL REFERENCES toolrack.racks (id) ON DELETE CASCADE,
    tool_id bigint      NOT NULL REFERENCES toolrack.tools (id) ON DELETE CASCADE,
    n       integer     NOT NULL,
    rule    text        NOT NULL,
    made_by bigint      REFERENCES toolrack.users (id) ON DELETE SET NULL,
    made_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (rack_id, tool_id, n),
    CONSTRAINT rule_versions_n CHECK (n > 0),
    CONSTRAINT rule_versions_rule_length CHECK (char_length(rule) BETWEEN 1 AND 1000)
);
CREATE INDEX rule_versions_tool_id ON toolrack.rule_versions (tool_id);

-- A rule a person is still writing: what they typed last, kept so that it
-- is there when they come back, in this browser or another. It is theirs
-- alone, and it is nothing a call reads.
CREATE TABLE toolrack.rule_edits (
    rack_id    bigint      NOT NULL REFERENCES toolrack.racks (id) ON DELETE CASCADE,
    tool_id    bigint      NOT NULL REFERENCES toolrack.tools (id) ON DELETE CASCADE,
    user_id    bigint      NOT NULL REFERENCES toolrack.users (id) ON DELETE CASCADE,
    rule       text        NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (rack_id, tool_id, user_id),
    CONSTRAINT rule_edits_rule_length CHECK (char_length(rule) BETWEEN 1 AND 1000)
);
CREATE INDEX rule_edits_tool_id ON toolrack.rule_edits (tool_id);
CREATE INDEX rule_edits_user_id ON toolrack.rule_edits (user_id);

ALTER TABLE toolrack.rack_tools
    ADD COLUMN rule_n integer,
    ADD CONSTRAINT rack_tools_rule_n CHECK (rule_n IS NULL OR rule IS NOT NULL);

-- The rule every custom tool has now is its first version.
INSERT INTO toolrack.rule_versions (rack_id, tool_id, n, rule)
SELECT rack_id, tool_id, 1, rule FROM toolrack.rack_tools WHERE rule IS NOT NULL;
UPDATE toolrack.rack_tools SET rule_n = 1 WHERE rule IS NOT NULL;

-- +goose Down
-- The rule a call reads stays on the tool's row: only the history goes.
ALTER TABLE toolrack.rack_tools
    DROP CONSTRAINT rack_tools_rule_n,
    DROP COLUMN rule_n;
DROP TABLE toolrack.rule_edits;
DROP TABLE toolrack.rule_versions;
