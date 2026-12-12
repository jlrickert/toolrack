-- +goose Up
-- A policy says who is given a rack of a shared namespace: all of its
-- members, a group of them, or one member. It names a rack and never a
-- tool: what a rack offers is the rack's own. Those who run a namespace
-- use every rack of it and need no row here. A member with none is served
-- nothing there.
ALTER TABLE toolrack.racks ADD CONSTRAINT racks_in UNIQUE (id, namespace_id);

CREATE TABLE toolrack.rack_grants (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    namespace_id bigint      NOT NULL REFERENCES toolrack.namespaces (id) ON DELETE CASCADE,
    rack_id      bigint      NOT NULL,
    -- Exactly one of the three says who: everybody in the namespace, a
    -- group of it, or a member of it.
    everyone     boolean     NOT NULL DEFAULT false,
    group_id     bigint,
    user_id      bigint,
    created_at   timestamptz NOT NULL DEFAULT now(),
    -- The rack, the group and the member are this namespace's. A rack or
    -- a group that is removed, and a member who leaves, take what was
    -- given by them along.
    FOREIGN KEY (rack_id, namespace_id) REFERENCES toolrack.racks (id, namespace_id) ON DELETE CASCADE,
    FOREIGN KEY (group_id, namespace_id) REFERENCES toolrack.namespace_groups (id, namespace_id) ON DELETE CASCADE,
    FOREIGN KEY (namespace_id, user_id) REFERENCES toolrack.namespace_members (namespace_id, user_id) ON DELETE CASCADE,
    CONSTRAINT rack_grants_one CHECK (everyone::int + num_nonnulls(group_id, user_id) = 1)
);
CREATE UNIQUE INDEX rack_grants_everyone ON toolrack.rack_grants (rack_id) WHERE everyone;
CREATE UNIQUE INDEX rack_grants_group ON toolrack.rack_grants (rack_id, group_id) WHERE group_id IS NOT NULL;
CREATE UNIQUE INDEX rack_grants_member ON toolrack.rack_grants (rack_id, user_id) WHERE user_id IS NOT NULL;
CREATE INDEX rack_grants_namespace ON toolrack.rack_grants (namespace_id);

-- A shared namespace starts with its default rack given to all of its
-- members. One made before this has the same.
INSERT INTO toolrack.rack_grants (namespace_id, rack_id, everyone)
SELECT n.id, r.id, true
FROM toolrack.namespaces n JOIN toolrack.racks r ON r.namespace_id = n.id AND r.name = 'default'
WHERE n.kind = 'shared';

-- +goose Down
DROP TABLE toolrack.rack_grants;
ALTER TABLE toolrack.racks DROP CONSTRAINT racks_in;
