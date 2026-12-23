#!/bin/sh
# Runs in a terminal under test (step13-ports.sh): writes what the terminal
# sends, and its size, to $1.
f=$1
size() { echo "size $(stty size)" >>"$f"; }
trap size WINCH
printf '\033]2;probe\a\033[?1000h\033[?1006h'
sleep 0.5	# foot allows this when it has the focus
printf '\033]52;c;%s\a' "$(printf 'from the terminal' | base64)"
size
stty raw -echo
cat <&0 >>"$f" &
while kill -0 $! 2>/dev/null; do wait $!; done
