;; Development environment for Plan9Linux.
;;   guix shell -m manifest.scm -- <cmd>
;; No module downloads: what gui/panel/ needs of Go modules is in vendor/; 9p/
;; uses the standard library only.
;; cgo: p9d, p9mountd and p9 build with CGO_ENABLED=0 (static; p9mountd is a
;; root daemon). Only gui/p9wm uses cgo, to link its C core (DRM, EGL/GLES,
;; libinput, Lua) into Go; see README.md "Build".
(define kitty-plan9	; warren's terminal, and a test client; with p9wm windows of its own
  (cadr (load (string-append (dirname (current-filename)) "/gui/ports/guix.scm"))))

(concatenate-manifests
 (list (packages->manifest (list kitty-plan9))
 (specifications->manifest
 (list "go@1.27"
       "plan9port"     ; 9p client, 9pfuse, rc: reference 9P2000 client for tests
       "util-linux"    ; unshare, nsenter, mount, findmnt
       "strace"        ; debugging syscalls (fsopen/fsmount/move_mount)
       "gcc-toolchain" ; any C compiler does (cc.sh): cgo for gui/p9wm, and `go test -race`
       "pkg-config"    ; #cgo pkg-config: lines for p9wm
       ;; p9wm core (no Wayland)
       "libdrm"        ; KMS
       "mesa"          ; GBM buffers, EGL/GLES rendering
       "libseat"       ; DRM/input access without root
       "libinput"
       "libxkbcommon"  ; keymaps: keycodes -> runes for cons, keymap for p9wl
       "pixman"        ; fast CPU fallback for memdraw
       "lua@5.4"       ; config (init.lua)
       "linux-pam"     ; p9auth: the password that unlocks the screen
       ;; p9wl, the optional Wayland bridge
       "wayland"
       "wayland-protocols"
       "wlr-protocols" ; layer-shell, for other programs' launchers and bars
       "xorg-server-xwayland" ; X11 apps on top of p9wl
       "coreutils"
       "findutils"
       "grep"
       "sed"
       "bash"))))
