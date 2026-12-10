-- +goose Up
-- A namespace's calls are read newest first, a page at a time, each page
-- starting after the last call of the one before. This index is in that
-- order, so a page is read straight from it: nothing is sorted, and the
-- thousandth page costs what the first does.
CREATE INDEX calls_page ON toolrack.calls (namespace_id, called_at DESC, id DESC);
DROP INDEX toolrack.calls_namespace_id;

-- +goose Down
CREATE INDEX calls_namespace_id ON toolrack.calls (namespace_id, called_at);
DROP INDEX toolrack.calls_page;
