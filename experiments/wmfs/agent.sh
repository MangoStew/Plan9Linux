#!/bin/sh
# An agent's kit, for Claude Code on the machine whose desktop wmfs serves, or on
# another that reaches it by ssh.
#	agent.sh install	on that machine: the skill, and the scripts
#	agent.sh ssh [SSH-OPTION...] USER@HOST -- [CLAUDE-ARGUMENT...]
#		here: claude, with that desktop. Nothing of your login goes there
# p9msg must be in PATH, and for ssh wmfs run there.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
scripts=${XDG_CONFIG_HOME:-$HOME/.config}/p9wm/scripts
case ${1-} in
install)
	mkdir -p "$scripts" "$HOME/.claude/skills/wmfs"
	for f in "$here"/scripts/*; do
		n=$scripts/${f##*/}
		[ ! -e "$n" ] || cmp -s "$f" "$n" || { cp "$n" "$n.before"; echo "$n was another: now $n.before"; chmod -x "$n.before"; }
		cp "$f" "$n"
	done
	sed 's/^The desktop is another machine: .*/The desktop is that of this machine./' "$here/SKILL.md" >"$HOME/.claude/skills/wmfs/SKILL.md"
	echo "installed: the skill wmfs, and look, batch and form in $scripts";;
ssh)
	shift; T=$(mktemp -d); s=
	trap '[ -z "$s" ] || kill $s 2>/dev/null; rm -rf "$T"' EXIT
	mkdir -p "$T/srv" "$T/conf/p9wm"; cp -r "$here/scripts" "$T/conf/p9wm/"
	n=0; for a; do [ "$a" != -- ] || break; n=$((n+1)); done
	i=0; o=; for a; do [ $i -lt $n ] || break; o="$o '$(printf %s "$a" | sed "s/'/'\\\\''/g")'"; i=$((i+1)); done
	shift $n; [ "${1-}" != -- ] || shift
	dir=$(eval "ssh $o" '"echo \${P9SRV:-\${XDG_RUNTIME_DIR:-/run/user/\$(id -u)}/p9/srv}"')
	eval "ssh -N -o ExitOnForwardFailure=yes -o ControlPath=none -L '$T/srv/wsys:$dir/wsys' $o" & s=$!
	for i in 1 2 3 4 5 6 7 8 9 10; do [ -S "$T/srv/wsys" ] && break; sleep .3; done
	P9SRV=$T/srv p9msg -r host || { echo "agent.sh: no wmfs answers there" >&2; exit 1; }
	# only p9msg gets the other scripts' place: claude's own settings stay yours
	printf '#!/bin/sh\nexec env P9SRV="%s" XDG_CONFIG_HOME="%s" "%s" "$@"\n' "$T/srv" "$T/conf" "$(command -v p9msg)" >"$T/p9msg"; chmod +x "$T/p9msg"
	PATH=$T:$PATH claude --append-system-prompt "$(cat "$here/SKILL.md")" "$@";;
*) sed -n '2,8s/^# \{0,1\}//p' "$0" >&2; exit 2;;
esac
