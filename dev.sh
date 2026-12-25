#!/bin/sh
# Run a command (default: interactive bash) inside the pinned Guix environment.
#   ./dev.sh go build ./...
#   ./dev.sh            # interactive shell
# plan9port's tools go *after* the Linux ones in PATH so cat/grep/etc stay GNU.
cd "$(dirname "$0")" || exit 1
if [ $# -eq 0 ]; then
	set -- bash
else	# the shells in the tests' terminals would write to your history, and cut it to 500 lines
	unset HISTFILE
fi
exec guix shell -m manifest.scm -- sh -c '
  export PLAN9="$GUIX_ENVIRONMENT/plan9"
  export PATH="$PATH:$PLAN9/bin"
  export CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-trimpath
  exec "$@"' sh "$@"
