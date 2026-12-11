#!/bin/sh
# Opens the development shell: signed in to the stack's toolrackd as the
# person the seeding acts for, with the managing token it made for the
# shell. The token is given to `toolrack login` on standard input and is
# never put in the environment, so nothing started here inherits it.
set -eu
file="${DEVSEED_TOKEN_FILE:?}"
if [ ! -s "$file" ]; then
  echo "shell: there is no token at $file. Start the stack first: mise run stack" >&2
  exit 1
fi
toolrack login --with-token < "$file" > /dev/null
if [ $# -gt 0 ]; then
  exec "$@"
fi
cat <<'TEXT'

  toolrack development shell

  toolrack whoami      who this shell is signed in as, and the rack an agent gets here
  toolrack racks       your racks
  toolrack use dev     give agents started here the rack "dev"; a running one follows
  toolrack raise ...   let a draft tool run at once for a while
  claude               start Claude Code; its MCP server "toolrack" is the rack chosen here

  The shell is yours and manages as you do. The agent is set up to reach
  toolrack through MCP only: its settings deny it the toolrack command and
  the files this sign-in is kept in. That is a rule the harness keeps, not a
  wall: see docs/agents.md.

TEXT
exec bash
