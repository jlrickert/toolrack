-- +goose Up
-- A group is a named set of a shared namespace's members. It exists to be
-- named where a rack is given, so that a rack is given to a team and not
-- to each person in it.
CREATE TABLE toolrack.namespace_groups (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    namespace_id bigint      NOT NULL REFERENCES toolrack.namespaces (id) ON DELETE CASCADE,
    name         text        NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT namespace_groups_name UNIQUE (namespace_id, name),
    -- What a member of a group refers to: a group of this namespace.
    CONSTRAINT namespace_groups_in UNIQUE (id, namespace_id)
);

-- Who is in a group. Only a member of the group's namespace can be, which
-- the two references hold together: somebody who leaves the namespace, or
-- is removed from it, is out of its groups with the same statement.
CREATE TABLE toolrack.namespace_group_members (
    group_id     bigint      NOT NULL,
    namespace_id bigint      NOT NULL,
    user_id      bigint      NOT NULL,
    added_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (group_id, user_id),
    FOREIGN KEY (group_id, namespace_id) REFERENCES toolrack.namespace_groups (id, namespace_id) ON DELETE CASCADE,
    FOREIGN KEY (namespace_id, user_id) REFERENCES toolrack.namespace_members (namespace_id, user_id) ON DELETE CASCADE
);
CREATE INDEX namespace_group_members_member ON toolrack.namespace_group_members (namespace_id, user_id);

-- +goose Down
DROP TABLE toolrack.namespace_group_members;
DROP TABLE toolrack.namespace_groups;
