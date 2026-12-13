-- +goose Up
-- Everything since v0.3.0, in one migration: themes, a rule's versions,
-- relays that are remembered, more of what a server says about a tool,
-- choosing a username at a first sign-in, shared namespaces with members,
-- invitations, groups and policies, frozen namespaces, and published
-- connections.

-- The theme a person chose for the interface, by its name. Empty is the
-- default one.
ALTER TABLE toolrack.users ADD COLUMN theme text NOT NULL DEFAULT '';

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

-- A relay is a program on a person's machine that runs MCP servers and
-- offers them to toolrackd. There are two: one a person runs for the
-- machine (`toolrack relay`), and one `toolrack mcp` runs for the project
-- directory an agent works in. Both are remembered here, by name, so a
-- relay that is not connected is still known. A project's relay is named
-- by the key its machine makes from the directory, and labelled with the
-- directory's name.
CREATE TABLE toolrack.relays (
    id           bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    namespace_id bigint      NOT NULL REFERENCES toolrack.namespaces (id) ON DELETE CASCADE,
    directory    boolean     NOT NULL DEFAULT false,
    name         text        NOT NULL,
    label        text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    seen_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT relays_namespace_name UNIQUE (namespace_id, name),
    -- What a connection refers to, so that it cannot disagree with its
    -- relay on which of the two the relay is.
    CONSTRAINT relays_id_directory UNIQUE (id, directory),
    CONSTRAINT relays_name CHECK (name ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(name) <= 32),
    CONSTRAINT relays_label CHECK (char_length(label) <= 64)
);

-- A relay was not remembered before: one is made for each name a
-- connection uses.
INSERT INTO toolrack.relays (namespace_id, name, created_at, seen_at)
    SELECT namespace_id, relay_name, min(created_at), min(created_at) FROM toolrack.connections
    WHERE kind = 'relay' GROUP BY namespace_id, relay_name;

-- A relay's connection names its relay by id. directory is the relay's,
-- copied here so that the indexes below can tell a person's own
-- connections from a project's: a project's servers are named within the
-- project, and are in no rack.
--
-- A person may publish a connection of their own namespace. Anyone may
-- then read its name, its description and its tools, and any person on
-- the server may add it to a namespace they run. What they add is a
-- connection of kind 'shared' that names the published one and holds no
-- address and no credential: its tools are the published connection's,
-- and a call through it goes through that connection.
ALTER TABLE toolrack.connections
    ADD COLUMN relay_id  bigint,
    ADD COLUMN directory boolean NOT NULL DEFAULT false;
UPDATE toolrack.connections c SET relay_id = r.id
    FROM toolrack.relays r
    WHERE c.kind = 'relay' AND r.namespace_id = c.namespace_id AND r.name = c.relay_name;

DROP INDEX toolrack.connections_relay_server;
ALTER TABLE toolrack.connections
    DROP CONSTRAINT connections_namespace_name,
    DROP CONSTRAINT connections_relay,
    DROP CONSTRAINT connections_kind,
    DROP COLUMN relay_name,
    ADD COLUMN published_at timestamptz,
    -- What its owner says a published connection is for.
    ADD COLUMN description text NOT NULL DEFAULT '',
    ADD COLUMN source_id bigint REFERENCES toolrack.connections (id) ON DELETE CASCADE,
    ADD CONSTRAINT connections_relay_id FOREIGN KEY (relay_id, directory)
        REFERENCES toolrack.relays (id, directory) ON DELETE CASCADE,
    ADD CONSTRAINT connections_kind CHECK (kind IN ('remote', 'relay', 'hosted', 'shared')),
    ADD CONSTRAINT connections_relay CHECK (
        CASE kind
            WHEN 'relay' THEN relay_id IS NOT NULL AND relay_server <> '' AND address = '' AND auth_kind = 'none'
            WHEN 'hosted' THEN relay_id IS NULL AND NOT directory AND relay_server = '' AND address = '' AND auth_kind = 'none'
            WHEN 'shared' THEN relay_id IS NULL AND NOT directory AND relay_server = '' AND address = '' AND auth_kind = 'none'
                AND credential IS NULL
            ELSE relay_id IS NULL AND NOT directory AND relay_server = '' AND address <> ''
        END),
    ADD CONSTRAINT connections_source CHECK ((kind = 'shared') = (source_id IS NOT NULL)),
    ADD CONSTRAINT connections_published CHECK (published_at IS NULL OR (kind IN ('remote', 'relay') AND NOT directory)),
    ADD CONSTRAINT connections_description CHECK (char_length(description) <= 500);

CREATE INDEX connections_relay_id ON toolrack.connections (relay_id);
CREATE UNIQUE INDEX connections_namespace_name ON toolrack.connections (namespace_id, name)
    WHERE NOT directory;
CREATE UNIQUE INDEX connections_relay_name ON toolrack.connections (relay_id, name)
    WHERE directory;
CREATE UNIQUE INDEX connections_relay_server ON toolrack.connections (relay_id, relay_server)
    WHERE kind = 'relay';
-- A namespace adds a published connection once.
CREATE UNIQUE INDEX connections_source ON toolrack.connections (namespace_id, source_id) WHERE source_id IS NOT NULL;
CREATE INDEX connections_source_id ON toolrack.connections (source_id) WHERE source_id IS NOT NULL;
CREATE INDEX connections_published ON toolrack.connections (name, id) WHERE published_at IS NOT NULL;

-- The mode a project's file declares for a tool is kept on the tool, since
-- no rack holds it.
--
-- More of what a server says about a tool, kept to be shown to the tool's
-- owner: whether it says the tool may destroy, that repeating a call
-- changes nothing more, that the tool reaches outside its own system, and
-- the schema of what the tool returns. A server may leave each unsaid.
-- None is part of a tool's definition: a change to one holds no tool back.
ALTER TABLE toolrack.tools
    ADD COLUMN declared_mode text,
    ADD COLUMN declared_rule text,
    ADD COLUMN destructive   boolean,
    ADD COLUMN idempotent    boolean NOT NULL DEFAULT false,
    ADD COLUMN open_world    boolean,
    ADD COLUMN output_schema jsonb,
    ADD CONSTRAINT tools_declared_mode CHECK (declared_mode IS NULL OR declared_mode IN ('off', 'direct', 'draft', 'custom')),
    ADD CONSTRAINT tools_declared_rule CHECK (
        (declared_rule IS NOT NULL) = (declared_mode IS NOT DISTINCT FROM 'custom')
        AND (declared_rule IS NULL OR char_length(declared_rule) BETWEEN 1 AND 1000));

-- People a provider vouched for whom toolrack has not seen, between coming
-- back from the provider and choosing a username. Nothing else exists for
-- them yet: no user, no namespace, no session. A row is used once and then
-- deleted, and one nobody finished expires.
CREATE TABLE toolrack.oidc_signups (
    -- SHA-256 of a value held in a cookie by the browser that signed in at
    -- the provider, so no other browser can choose for them.
    secret_hash  text        PRIMARY KEY,
    -- The provider's stable name for the person.
    issuer       text        NOT NULL,
    subject      text        NOT NULL,
    -- What the provider said of them: its username is only what the page
    -- starts from.
    username     text        NOT NULL DEFAULT '',
    display_name text        NOT NULL DEFAULT '',
    email        text        NOT NULL DEFAULT '',
    -- Whether the provider makes them an administrator.
    admin        boolean     NOT NULL DEFAULT false,
    -- Where to send the person afterwards: a path on this server.
    next         text        NOT NULL DEFAULT '/',
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL
);
CREATE INDEX oidc_signups_expires_at ON toolrack.oidc_signups (expires_at);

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

-- An invitation to a shared namespace, waiting for the person's answer. It
-- is kept by the username that was typed. user_id is who had that username
-- when it was sent, or null when nobody did: such an invitation is listed
-- for whoever sent it like any other, and reaches no one, so sending one
-- does not say whether an account exists. An account made later under the
-- name is not the person who was invited, and is not shown it.
CREATE TABLE toolrack.namespace_invitations (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    namespace_id bigint      NOT NULL REFERENCES toolrack.namespaces (id) ON DELETE CASCADE,
    username     text        NOT NULL,
    user_id      bigint      REFERENCES toolrack.users (id) ON DELETE CASCADE,
    -- The role the person will have. An owner is made from a member.
    role         text        NOT NULL,
    invited_by   bigint      REFERENCES toolrack.users (id) ON DELETE SET NULL,
    invited_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT namespace_invitations_once UNIQUE (namespace_id, username),
    CONSTRAINT namespace_invitations_role CHECK (role IN ('administrator', 'member'))
);
CREATE INDEX namespace_invitations_user_id ON toolrack.namespace_invitations (user_id);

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

-- Those who run a shared namespace read its calls by who made them. This
-- is the order a page of one person's calls is read in, so that it starts
-- where the page does and sorts nothing.
CREATE INDEX calls_by ON toolrack.calls (namespace_id, user_id, called_at DESC, id DESC);

-- A shared namespace can be frozen: it is read as before, nothing in it is
-- changed, and no agent is served from it, until it is thawed. Nothing in
-- this server freezes one by itself. An extension does.
ALTER TABLE toolrack.namespaces ADD COLUMN frozen_at timestamptz;

-- What an administrator of the server has decided about publishing.
-- There is one row. While people_may_publish is off nothing is published,
-- nothing published is listed, and no added connection is served.
CREATE TABLE toolrack.publishing (
    one                 boolean PRIMARY KEY DEFAULT true,
    people_may_publish  boolean NOT NULL DEFAULT false,
    CONSTRAINT publishing_one CHECK (one)
);
INSERT INTO toolrack.publishing DEFAULT VALUES;

-- A call through an added connection is recorded for the caller's
-- namespace as any call is, and once more, marked, for the namespace of
-- the connection that was published: its owner reads who used it.
ALTER TABLE toolrack.calls ADD COLUMN lent boolean NOT NULL DEFAULT false;

-- +goose Down
-- Back to v0.3.0. What it has no place for goes: lent calls, connections
-- added from a published one, and a project relay's servers.
DELETE FROM toolrack.calls WHERE lent;
ALTER TABLE toolrack.calls DROP COLUMN lent;
DROP TABLE toolrack.publishing;
ALTER TABLE toolrack.namespaces DROP COLUMN frozen_at;
DROP INDEX toolrack.calls_by;
DROP TABLE toolrack.rack_grants;
ALTER TABLE toolrack.racks DROP CONSTRAINT racks_in;
DROP TABLE toolrack.namespace_group_members;
DROP TABLE toolrack.namespace_groups;
DROP TABLE toolrack.namespace_invitations;
DROP TABLE toolrack.sharing;
DROP TABLE toolrack.namespace_members;
DROP TABLE toolrack.oidc_signups;

ALTER TABLE toolrack.tools
    DROP CONSTRAINT tools_declared_rule,
    DROP CONSTRAINT tools_declared_mode,
    DROP COLUMN output_schema,
    DROP COLUMN open_world,
    DROP COLUMN idempotent,
    DROP COLUMN destructive,
    DROP COLUMN declared_rule,
    DROP COLUMN declared_mode;

DELETE FROM toolrack.connections WHERE kind = 'shared' OR directory;
DROP INDEX toolrack.connections_published;
DROP INDEX toolrack.connections_source_id;
DROP INDEX toolrack.connections_source;
DROP INDEX toolrack.connections_relay_server;
DROP INDEX toolrack.connections_relay_name;
DROP INDEX toolrack.connections_namespace_name;
DROP INDEX toolrack.connections_relay_id;
ALTER TABLE toolrack.connections
    DROP CONSTRAINT connections_description,
    DROP CONSTRAINT connections_published,
    DROP CONSTRAINT connections_source,
    DROP CONSTRAINT connections_relay,
    DROP CONSTRAINT connections_kind,
    DROP CONSTRAINT connections_relay_id,
    DROP COLUMN source_id,
    DROP COLUMN description,
    DROP COLUMN published_at,
    ADD COLUMN relay_name text NOT NULL DEFAULT '';
UPDATE toolrack.connections c SET relay_name = r.name
    FROM toolrack.relays r WHERE r.id = c.relay_id;
ALTER TABLE toolrack.connections
    DROP COLUMN directory,
    DROP COLUMN relay_id,
    ADD CONSTRAINT connections_namespace_name UNIQUE (namespace_id, name),
    ADD CONSTRAINT connections_kind CHECK (kind IN ('remote', 'relay', 'hosted')),
    ADD CONSTRAINT connections_relay CHECK (
        CASE kind
            WHEN 'relay' THEN relay_name <> '' AND relay_server <> '' AND address = '' AND auth_kind = 'none'
            WHEN 'hosted' THEN relay_name = '' AND relay_server = '' AND address = '' AND auth_kind = 'none'
            ELSE relay_name = '' AND relay_server = '' AND address <> ''
        END);
CREATE UNIQUE INDEX connections_relay_server ON toolrack.connections (namespace_id, relay_name, relay_server)
    WHERE kind = 'relay';
DROP TABLE toolrack.relays;

ALTER TABLE toolrack.rack_tools
    DROP CONSTRAINT rack_tools_rule_n,
    DROP COLUMN rule_n;
DROP TABLE toolrack.rule_edits;
DROP TABLE toolrack.rule_versions;
ALTER TABLE toolrack.users DROP COLUMN theme;
