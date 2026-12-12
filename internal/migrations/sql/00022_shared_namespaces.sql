-- +goose Up
-- Who is in a shared namespace, and with what standing. A personal
-- namespace has no rows here: it is its person's, by namespaces.user_id.
CREATE TABLE toolrack.namespace_members (
    namespace_id bigint      NOT NULL REFERENCES toolrack.namespaces (id) ON DELETE CASCADE,
    user_id      bigint      NOT NULL REFERENCES toolrack.users (id) ON DELETE CASCADE,
    -- An owner may also remove the namespace and make or unmake an owner.
    -- An administrator manages what it holds. A member uses what they are
    -- given.
    role         text        NOT NULL,
    added_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (namespace_id, user_id),
    CONSTRAINT namespace_members_role CHECK (role IN ('owner', 'administrator', 'member'))
);
CREATE INDEX namespace_members_user_id ON toolrack.namespace_members (user_id);

-- What an administrator of the server has decided about shared namespaces.
-- There is one row.
CREATE TABLE toolrack.sharing (
    one              boolean PRIMARY KEY DEFAULT true,
    -- Whether every person may make shared namespaces of their own. Off,
    -- only an administrator of the server makes one.
    people_may_make  boolean NOT NULL DEFAULT false,
    -- How many shared namespaces one person may own when they may make
    -- their own.
    most_per_person  integer NOT NULL DEFAULT 10,
    CONSTRAINT sharing_one CHECK (one),
    CONSTRAINT sharing_most CHECK (most_per_person BETWEEN 1 AND 1000)
);
INSERT INTO toolrack.sharing DEFAULT VALUES;

-- +goose Down
DROP TABLE toolrack.sharing;
DROP TABLE toolrack.namespace_members;
