#!/bin/sh
# Opens the development shell: signed in to the stack's toolrackd with the
# token the seeding made for the rack "dev", which reads and calls and
# cannot manage.
set -eu
file="${DEVSEED_TOKEN_FILE:?}"
if [ ! -s "$file" ]; then
  echo "shell: there is no token at $file. Start the stack first: mise run stack" >&2
  exit 1
fi
TOOLRACK_TOKEN="$(cat "$file")"
export TOOLRACK_TOKEN
if [ $# -gt 0 ]; then
  exec "$@"
fi
cat <<'TEXT'

  toolrack development shell

  claude            start Claude Code; its MCP server "toolrack" is the rack "dev"
  toolrack whoami   who this shell is signed in as, and its rack

  Drafts an agent makes here are applied in the browser, by the person the
  rack belongs to. This shell's token cannot apply them or change a mode.

TEXT
exec bash
