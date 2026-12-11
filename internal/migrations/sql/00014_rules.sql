-- +goose Up
-- A tool in a rack may be custom: a rule on the arguments of a call says
-- when the call runs at once, and every other call needs a draft. The rule
-- is the person's own expression. A connection's starting mode is never
-- custom: a rule is written for one tool's arguments.
ALTER TABLE toolrack.rack_tools
    ADD COLUMN rule text,
    DROP CONSTRAINT rack_tools_mode,
    ADD CONSTRAINT rack_tools_mode CHECK (mode IN ('off', 'direct', 'draft', 'custom')),
    ADD CONSTRAINT rack_tools_rule CHECK ((mode = 'custom') = (rule IS NOT NULL)),
    ADD CONSTRAINT rack_tools_rule_length CHECK (rule IS NULL OR char_length(rule) BETWEEN 1 AND 1000);

-- +goose Down
-- What ran by a rule is draft: without the rule nothing says which of its
-- calls may run unread.
UPDATE toolrack.rack_tools SET mode = 'draft', rule = NULL WHERE mode = 'custom';
ALTER TABLE toolrack.rack_tools
    DROP CONSTRAINT rack_tools_rule_length,
    DROP CONSTRAINT rack_tools_rule,
    DROP CONSTRAINT rack_tools_mode,
    ADD CONSTRAINT rack_tools_mode CHECK (mode IN ('off', 'direct', 'draft')),
    DROP COLUMN rule;
