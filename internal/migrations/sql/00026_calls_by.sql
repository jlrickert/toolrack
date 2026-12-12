-- +goose Up
-- Those who run a shared namespace read its calls by who made them. This
-- is the order a page of one person's calls is read in, so that it starts
-- where the page does and sorts nothing.
CREATE INDEX calls_by ON toolrack.calls (namespace_id, user_id, called_at DESC, id DESC);

-- +goose Down
DROP INDEX toolrack.calls_by;
