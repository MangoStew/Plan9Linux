#!/bin/sh
# Add --vo=p9 to an unpacked mpv source tree. Written against 0.41.0.
#   contrib/ports/mpv/patch.sh mpv-0.41.0
set -eu
here=$(cd "$(dirname "$0")" && pwd)
. "$here/../patch-lib.sh"
cd "${1:?usage: patch.sh mpv-source-directory}"

if ! grep -q video_out_p9 video/out/vo.c; then
	after video/out/vo.c 'extern const struct vo_driver video_out_null;' 'extern const struct vo_driver video_out_p9;'
	# first: where there are window files, we are in a p9wm window
	after video/out/vo.c 'static const struct vo_driver *const video_out_drivers[] =' '{
    &video_out_p9,'
	awk '/&video_out_p9,/ { print; getline; if ($0 != "{") exit 1; next } { print }' video/out/vo.c >vo.p9
	cat vo.p9 >video/out/vo.c
	rm vo.p9
	after meson.build "    'video/out/vo_null.c'," "    'video/out/vo_p9.c',
    'video/out/p9win.c',"
fi
cp "$here/vo_p9.c" "$here/../p9win.c" "$here/../p9win.h" video/out/
