;; The rice (contrib/rice/), for someone with nothing of it in their home: p9rice
;; starts p9run with it, and brings Quickshell, fonts, wallpaper and palette.
;;   guix build -f rice.scm
;; In a system config (load it, then):
;;   (p9-rice #:wallpaper "/file.png" #:palette "/colours.sh")
;; #:home is a list of (NAME SOURCE): SOURCE, a file or a directory, is linked
;; as ~/NAME, file by file. A file there that isn't such a link is left alone.
;; A palette is key=RRGGBB lines; what is in ~/.config/theme comes first.
(use-modules (guix gexp)
             (srfi srfi-1)
             (gnu packages bash)
             (gnu packages fontutils)
             (gnu packages fonts)
             (gnu packages glib)
             (gnu packages linux)
             (gnu packages wm))

(define %rice-dir (dirname (current-filename)))

(define %rice-p9wm (load (string-append %rice-dir "/guix.scm")))

(define* (p9-rice #:key wallpaper palette (home '()))
  (computed-file "p9wm-rice"
    (with-imported-modules '((guix build utils))
      #~(begin
          (use-modules (guix build utils))
          (let* ((rice (string-append #$output "/share/rice"))
                 (bin (string-append #$output "/bin"))
                 (fonts (string-append #$output "/etc/fonts.conf"))
                 (put (lambda (from name)
                        (if from
                            (let ((to (string-append rice "/" name)))
                              (copy-file from to)
                              to)
                            ""))))
            (copy-recursively #$(local-file (string-append %rice-dir "/contrib/rice") "rice"
                                            #:recursive? #t)
                              rice)
            (delete-file (string-append rice "/start")) ;for a checkout
            (mkdir-p bin)
            (mkdir-p (dirname fonts))
            (call-with-output-file fonts
              (lambda (port)
                (format port "<?xml version=\"1.0\"?>
<!DOCTYPE fontconfig SYSTEM \"fonts.dtd\">
<fontconfig>
<include>~a/etc/fonts/fonts.conf</include>
~{<dir>~a/share/fonts</dir>~%~}</fontconfig>~%"
                        #$fontconfig
                        (list #$font-iosevka-term #$font-nerd-symbols
                              #$font-google-noto-emoji))))
            (call-with-output-file (string-append bin "/p9rice")
              (lambda (port)
                (format port "#!~a/bin/sh
# p9run with the rice; the arguments are p9run's. From rice.scm.
give() {	# NAME SOURCE: link the files of SOURCE in as ~~/NAME
	[ -e \"$2\" ] || return
	find -L \"$2\" -type f | while IFS= read -r f; do
		to=$HOME/$1${f#\"$2\"}
		if [ -L \"$to\" ]; then
			case $(readlink \"$to\") in
			/gnu/store/*|/var/guix/profiles/*) ;;
			*) continue ;;
			esac
		elif [ -e \"$to\" ]; then
			cmp -s \"$to\" \"/etc/skel/$1\" || continue	# as Guix made it
		fi
		mkdir -p \"$(dirname \"$to\")\" && ln -sfn \"$f\" \"$to\"
	done
}
~atheme=${XDG_CONFIG_HOME:-$HOME/.config}/theme
[ -e \"$theme/current.sh\" ] || export RICE_PALETTE=\"~a\"
[ -e \"$theme/wallpaper\" ] || export RICE_WALLPAPER=\"~a\"
[ -n \"$FONTCONFIG_FILE\" ] || export FONTCONFIG_FILE=~a
export PATH=\"$PATH:~a/bin:~a/bin\"
[ -n \"$DBUS_SESSION_BUS_ADDRESS\" ] || bus=\"~a/bin/dbus-run-session --dbus-daemon=~a/bin/dbus-daemon --\"
exec $bus \"${P9RUN:-~a/bin/p9run}\" -init ~a/init.lua \"$@\"~%"
                        #$bash-minimal
                        (string-append
                         #$@(append-map (lambda (h)
                                          (list "give '" (car h) "' '" (cadr h) "'\n"))
                                        home))
                        (put #$(and palette (local-file palette "palette.sh")) "palette.sh")
                        (put #$(and wallpaper (local-file wallpaper "wallpaper")) "wallpaper")
                        fonts #$quickshell #$util-linux #$dbus #$dbus
                        #$%rice-p9wm rice)))
            (chmod (string-append bin "/p9rice") #o555))))))

(p9-rice)
