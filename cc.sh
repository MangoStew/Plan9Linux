# Which C compiler and pkg-config to use; sourced by the build scripts, from
# any directory. Set CC or PKG_CONFIG to choose. cgo reads the same variables.
first() { for c; do command -v "$c" >/dev/null 2>&1 && { echo "$c"; return; }; done; echo "$1"; }
export CC="${CC:-$(first cc clang gcc)}"
export PKG_CONFIG="${PKG_CONFIG:-$(first pkg-config pkgconf)}"
