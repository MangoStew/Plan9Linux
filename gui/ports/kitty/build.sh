#!/bin/sh
# Build kitty with p9wm windows where no package has it, against what the
# system has: eweOS (musl, clang, no X11). Guix: ../guix.scm.
#   gui/ports/kitty/build.sh KITTY-0.48.2-SOURCE PREFIX
# Needs python, clang or gcc, pkg-config, and the headers of harfbuzz,
# fontconfig, cairo, lcms2, libpng, xxhash, openssl, dbus, wayland, xkbcommon,
# mesa and simde ($SIMDE: a directory with simde/ in it, if not installed), and
# the font Symbols Nerd Font Mono, installed or in SOURCE/fonts. Go, for
# kitten; or KITTEN=FILE, one built elsewhere with CGO_ENABLED=0.
# Without X11's headers it does p9wm and Wayland only.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
src=${1:?usage: build.sh kitty-source-directory prefix} prefix=${2:?usage: build.sh kitty-source-directory prefix}
cd "$src"
[ -z "${SIMDE:-}" ] || export CPPFLAGS="-I$SIMDE ${CPPFLAGS:-}"
sh "$here/patch.sh" .
if ! pkg-config --exists x11 xrandr xinerama xcursor xkbcommon-x11 x11-xcb; then
	sed -i "s/'x11 wayland p9'/'wayland p9'/" setup.py
fi
if ! pkg-config --exists gl; then	# libglvnd without X11; kitty asks EGL for the functions
	mkdir -p build/pc
	printf 'Name: gl\nDescription: none\nVersion: 1\nLibs:\n' >build/pc/gl.pc
	export PKG_CONFIG_PATH="$PWD/build/pc${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
fi
# the launcher is linked without it, and static libraries (eweOS's libintl) may need it
export LDFLAGS="-flto ${LDFLAGS:-}"
python3 setup.py linux-package --update-check-interval=0 --shell-integration='enabled no-rc' \
	--prefix "$prefix" ${KITTEN:+--skip-building-kitten}
[ -z "${KITTEN:-}" ] || install -m 755 "$KITTEN" "$prefix/bin/kitten"
