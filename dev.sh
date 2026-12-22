#!/bin/sh
# Run a command (default: interactive bash) inside the pinned Guix environment.
#   ./dev.sh go build ./...
#   ./dev.sh            # interactive shell
# plan9port's tools go *after* the Linux ones in PATH so cat/grep/etc stay GNU.
cd "$(dirname "$0")" || exit 1
[ $# -eq 0 ] && set -- bash
exec guix shell -m manifest.scm -- sh -c '
  export PLAN9="$GUIX_ENVIRONMENT/plan9"
  export PATH="$PATH:$PLAN9/bin"
  export CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-trimpath
  exec "$@"' sh "$@"
