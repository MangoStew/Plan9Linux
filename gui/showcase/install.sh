#!/bin/sh
# Put these in ~/.local/bin, here or on another machine.
#	gui/showcase/install.sh [USER@HOST]
# The Lua ones stay in ~/.local/share/p9showcase, with a command for each.
cd "$(dirname "$0")" || exit 1
put='set -e
mkdir -p ~/.local/bin ~/.local/share/p9showcase
cd ~/.local/share/p9showcase
tar xf -
for f in *.sh; do mv "$f" ~/.local/bin/"${f%.sh}"; done
for f in *.lua; do
	b=~/.local/bin/${f%.lua}
	printf "#!/bin/sh\nexec p9ui \"\$HOME/.local/share/p9showcase/%s\" \"\$@\"\n" "$f" >"$b"
	chmod 755 "$b"
done'
files="orrery.lua procmap.lua kaleido.lua ledwall.sh almanac.sh pulse.sh"
if [ $# -gt 0 ]; then
	tar cf - $files | ssh "$1" "$put"
else
	tar cf - $files | sh -c "$put"
fi
