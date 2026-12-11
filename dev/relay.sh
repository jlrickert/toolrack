#!/bin/sh
# Runs the development relay on the access token the seeding made for it.
set -eu
file="${DEVSEED_RELAY_TOKEN_FILE:?}"
if [ ! -s "$file" ]; then
  echo "relay: there is no token at $file; the seed-account service makes it" >&2
  exit 1
fi
TOOLRACK_TOKEN="$(cat "$file")"
export TOOLRACK_TOKEN
exec toolrack relay --config /etc/toolrack/relay.yaml
