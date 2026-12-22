# Read by */patch.sh: small edits to a program's source, found by whole
# lines, so that a version that moved them stops the patch.

# after FILE LINE NEW: put NEW after the first line that is exactly LINE
after() {
	line=$2 new=$3 awk '
		{ print }
		!done && $0 == ENVIRON["line"] { print ENVIRON["new"]; done = 1 }
		END { exit !done }' "$1" >"$1.p9" || { rm -f "$1.p9"; echo "patch.sh: $1: no line: $2" >&2; exit 1; }
	cat "$1.p9" >"$1"
	rm "$1.p9"
}

# swap FILE LINE NEW: the only line that is exactly LINE becomes NEW
swap() {
	line=$2 new=$3 awk '
		$0 == ENVIRON["line"] { print ENVIRON["new"]; n++; next }
		{ print }
		END { exit n != 1 }' "$1" >"$1.p9" || { rm -f "$1.p9"; echo "patch.sh: $1: not once: $2" >&2; exit 1; }
	cat "$1.p9" >"$1"
	rm "$1.p9"
}
