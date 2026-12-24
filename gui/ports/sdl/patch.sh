#!/bin/sh
# Add the p9wm video driver (SDL_plan9video.c) to an unpacked SDL 3 source
# tree. Written against 3.4.14; it stops if the places it changes moved.
#   gui/ports/sdl/patch.sh SDL3-3.4.14
# See doc/INSTALL.org, "SDL programs".
set -eu
here=$(cd "$(dirname "$0")" && pwd)
cd "${1:?usage: patch.sh SDL-source-directory}"

# after FILE LINE NEW: put NEW after the first line that is exactly LINE
after() {
	awk -v line="$2" -v new="$3" '
		{ print }
		!done && $0 == line { print new; done = 1 }
		END { exit !done }' "$1" >"$1.p9" || { rm -f "$1.p9"; echo "patch.sh: $1: no line: $2" >&2; exit 1; }
	cat "$1.p9" >"$1"
	rm "$1.p9"
}

if grep -q PLAN9_bootstrap src/video/SDL_video.c; then
	echo "patch.sh: already patched; updating the driver"
else
	after src/video/SDL_sysvideo.h 'extern VideoBootStrap DUMMY_bootstrap;' 'extern VideoBootStrap PLAN9_bootstrap;'
	# first: where there are window files, we are in a p9wm window
	after src/video/SDL_video.c 'static VideoBootStrap *bootstrap[] = {' '#ifdef SDL_PLATFORM_LINUX
    &PLAN9_bootstrap,
#endif'
	# window surfaces: the pixels go straight to p9wm, not through OpenGL
	l='    if (_this->is_dummy) {'
	[ "$(grep -cxF "$l" src/video/SDL_video.c)" = 1 ] || { echo "patch.sh: SDL_video.c: no line: $l" >&2; exit 1; }
	sed -i "s/^$l\$/    if (_this->is_dummy || SDL_strcmp(_this->name, \"plan9\") == 0) {/" src/video/SDL_video.c
	after CMakeLists.txt 'if(SDL_VIDEO)' '  if(LINUX)
    sdl_glob_sources("${SDL3_SOURCE_DIR}/src/video/plan9/*.c")
    set(HAVE_SDL_VIDEO TRUE)
  endif()'
fi
mkdir -p src/video/plan9
cp "$here/SDL_plan9video.c" "$here/../p9win.c" "$here/../p9win.h" src/video/plan9/
