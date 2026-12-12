-- +goose Up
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

-- +goose Down
DROP TABLE toolrack.namespace_invitations;
