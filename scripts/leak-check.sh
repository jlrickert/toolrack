#!/usr/bin/env bash
# Fails when tracked files contain machine-specific paths, private address ranges,
# or private key material.
#
# Extra patterns (one extended regex per line) are read from $LEAK_PATTERNS_FILE,
# or from ${XDG_CONFIG_HOME:-~/.config}/leak-check/patterns when that file exists.
set -euo pipefail
cd "$(git rev-parse --show-toplevel 2>/dev/null || pwd)"

patterns=(
  '/Users/[A-Za-z0-9_.-]+'
  '\b10\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b'
  '\b192\.168\.[0-9]{1,3}\.[0-9]{1,3}\b'
  '\b172\.(1[6-9]|2[0-9]|3[01])\.[0-9]{1,3}\.[0-9]{1,3}\b'
  '-----BEGIN [A-Z ]*PRIVATE KEY-----'
  'AGE-SECRET-KEY-1'
)
extra="${LEAK_PATTERNS_FILE:-${XDG_CONFIG_HOME:-$HOME/.config}/leak-check/patterns}"
if [[ -f "$extra" ]]; then
  while IFS= read -r line; do
    [[ -z "$line" || "$line" == \#* ]] && continue
    patterns+=("$line")
  done < "$extra"
fi

if git rev-parse --git-dir >/dev/null 2>&1; then
  files=$(git ls-files --cached --others --exclude-standard)
else
  files=$(find . -type f -not -path './.git/*' -not -path '*/node_modules/*' -not -path '*/dist/*' | sed 's|^\./||')
fi

status=0
for p in "${patterns[@]}"; do
  # The checker itself and the license are exempt.
  hits=$(echo "$files" | grep -v -e '^scripts/leak-check.sh$' -e '^LICENSE$' \
    | xargs -r grep -nIE -- "$p" 2>/dev/null || true)
  if [[ -n "$hits" ]]; then
    echo "leak-check: a pattern matched:" >&2
    echo "$hits" >&2
    status=1
  fi
done
[[ $status -eq 0 ]] && echo "leak-check: clean"
exit $status
