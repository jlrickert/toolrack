#!/usr/bin/env bash
# Fails when tracked files contain machine-specific paths, private address ranges,
# or private key material.
#
# Extra patterns (one extended regex per line) are read from $LEAK_PATTERNS_FILE,
# or from ${XDG_CONFIG_HOME:-~/.config}/leak-check/patterns when that file exists.
set -euo pipefail
cd "$(git rev-parse --show-toplevel 2>/dev/null || pwd)"

# The files to read, in an array so that a name with a space stays one name.
# The checker itself and the license are never read.
files=()
while IFS= read -r -d '' f; do
  f=${f#./}
  case "$f" in scripts/leak-check.sh | LICENSE) continue ;; esac
  files+=("$f")
done < <(
  if git rev-parse --git-dir >/dev/null 2>&1; then
    git ls-files -z --cached --others --exclude-standard
  else
    find . -type f -not -path './.git/*' -not -path '*/node_modules/*' -not -path '*/dist/*' -print0
  fi
)

status=0

# scan PATTERN [ALLOWED] [EXEMPT]: a line that matches PATTERN is a leak, unless
# the line also matches ALLOWED, or its file's path starts with EXEMPT. Both are
# extended regular expressions.
scan() {
  local hits
  [[ ${#files[@]} -eq 0 ]] && return 0
  hits=$(printf '%s\0' "${files[@]}" | xargs -0 grep -HnIE -- "$1" 2>/dev/null || true)
  if [[ -n "$hits" && -n "${3:-}" ]]; then
    hits=$(grep -vE -- "^($3)" <<<"$hits" || true)
  fi
  if [[ -n "$hits" && -n "${2:-}" ]]; then
    hits=$(grep -vE -- "$2" <<<"$hits" || true)
  fi
  if [[ -n "$hits" ]]; then
    echo "leak-check: a pattern matched:" >&2
    echo "$hits" >&2
    status=1
  fi
}

# Home directories. Tests name a made-up user, and Homebrew's own path on
# Linux is the same on every machine.
scan '/Users/[A-Za-z0-9_.-]+'
scan '/home/[A-Za-z0-9_.-]+' '/home/(tester|linuxbrew)([^A-Za-z0-9_.-]|$)'

# Private, shared, and unique-local addresses. The package that refuses such
# addresses has to name them.
guard='internal/netguard/'
scan '\b10\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b' '' "$guard"
scan '\b192\.168\.[0-9]{1,3}\.[0-9]{1,3}\b' '' "$guard"
scan '\b172\.(1[6-9]|2[0-9]|3[01])\.[0-9]{1,3}\.[0-9]{1,3}\b' '' "$guard"
scan '\b100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])\.[0-9]{1,3}\.[0-9]{1,3}\b' '' "$guard"
scan '\b[fF][cdCD][0-9a-fA-F]{2}:[0-9a-fA-F:]*:[0-9a-fA-F:]*' '' "$guard"

# Packages come from the public npm registry only: a lockfile that names
# another names a private mirror.
scan '"resolved": "' '"resolved": "https://registry\.npmjs\.org/'

# Key material.
scan '-----BEGIN [A-Z ]*PRIVATE KEY-----'
scan 'AGE-SECRET-KEY-1'

extra="${LEAK_PATTERNS_FILE:-${XDG_CONFIG_HOME:-$HOME/.config}/leak-check/patterns}"
if [[ -f "$extra" ]]; then
  while IFS= read -r line; do
    [[ -z "$line" || "$line" == \#* ]] && continue
    scan "$line"
  done < "$extra"
fi

[[ $status -eq 0 ]] && echo "leak-check: clean"
exit $status
