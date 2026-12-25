# For ~/.bashrc, last: tells wmfs what runs in this terminal, and how it ended.
# It marks where output begins and ends (OSC 133), which foot and others know.
if [[ $- == *i* && -n ${WAYLAND_DISPLAY-} && -n ${XDG_RUNTIME_DIR-} && ${__wmfs-} != */$$ ]]; then
	__wmfs=$XDG_RUNTIME_DIR/wmfs/${WAYLAND_DISPLAY##*/}/shell/$$
	mkdir -p "${__wmfs%/*}"
	rm -f "$__wmfs"
	__wmfs_end() {
		local s=$? how= c=
		[[ -r $__wmfs ]] && { read -r how; IFS= read -rd '' c; } <"$__wmfs"
		if [[ $how == run ]]; then	# else return was pressed on an empty line
			printf '\e]133;D;%d\e\\' "$s"
			printf 'prompt %d\n%s' "$s" "$c" >"$__wmfs"
		elif [[ -z $how ]]; then
			printf 'prompt 0\n' >"$__wmfs"
		fi
		return $s
	}
	__wmfs_begin() {
		local HISTTIMEFORMAT= c
		c=$(history 1)
		[[ $c =~ ^\ *[0-9]+\*?\ +(.*)$ ]] && c=${BASH_REMATCH[1]}
		printf 'run\n%s\n' "$c" >"$__wmfs"
		printf '\e]133;C\e\\'
	}
	PROMPT_COMMAND=(__wmfs_end "${PROMPT_COMMAND[@]}")
	PS0=${PS0-}'$(__wmfs_begin)'
fi
