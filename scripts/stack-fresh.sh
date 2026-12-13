#!/usr/bin/env bash
# Starts the containerized stack over from nothing, with a fixture:
#
#   scripts/stack-fresh.sh team
#
# It stops the stack and deletes its database, the relay's and the shell's
# tokens, and which fixture was seeded last. The database is the one
# `mise run dev` uses too. The shell's harness sign-in is kept.
#
# On the new database nobody is there but the first administrator. When
# TOOLRACK_DEV_USER names somebody who signs in through a provider, the
# seeding waits up to ten minutes for them to sign in once, and says where.
# Then it seeds the fixture named, as `mise run stack` does.
set -euo pipefail
cd "$(git rev-parse --show-toplevel 2>/dev/null || pwd)"

fixture=${1:?"name a fixture: solo, team, public or full"}
case "$fixture" in
solo | team | public | full) ;;
*)
  echo "stack-fresh: there is no fixture \"$fixture\"; the fixtures are solo, team, public and full" >&2
  exit 1
  ;;
esac

mise run image
project=${COMPOSE_PROJECT_NAME:-toolrack}
podman compose --profile stack --profile seed --profile shell down
for volume in pgdata relay-token shell-token seed-state; do
  podman volume rm --force "${project}_${volume}" >/dev/null
done
echo "stack-fresh: the database is new; the fixture will be $fixture"

podman compose --profile stack up -d --wait toolrackd
podman compose --profile stack run --rm -e DEVSEED_WAIT_FOR_PERSON=10m seed-account
podman compose --profile stack up -d --wait
TOOLRACK_DEV_FIXTURE=$fixture podman compose --profile stack --profile seed run --rm seed-rack
echo "toolrackd is running in a container on http://127.0.0.1:${TOOLRACK_PORT:-8080} (logs: mise run stack:logs)"
