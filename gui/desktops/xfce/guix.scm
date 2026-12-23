;; p9xfce: p9run with the XFCE desktop (programs.scm says of what).
;;   guix build -f gui/desktops/xfce/guix.scm
(use-modules (guix gexp)
             (guix profiles)
             (gnu packages bash))

(define %xfce-dir (dirname (current-filename)))
(define %xfce-p9wm (load (string-append %xfce-dir "/../../../guix.scm")))
(define %xfce-programs
  (profile (content (load (string-append %xfce-dir "/programs.scm")))))

(computed-file "p9wm-xfce"
  #~(let ((p9xfce (string-append #$output "/bin/p9xfce")))
      (mkdir #$output)
      (mkdir (dirname p9xfce))
      (call-with-output-file p9xfce
        (lambda (port)
          (format port "#!~a/bin/sh
# p9run with XFCE; the arguments are p9run's. From gui/desktops/xfce/guix.scm.
GUIX_PROFILE=~a
. $GUIX_PROFILE/etc/profile
export XDG_CONFIG_DIRS=\"${XDG_CONFIG_DIRS:+$XDG_CONFIG_DIRS:}$GUIX_PROFILE/etc/xdg\"
unset GUIX_PROFILE
export PATH=\"~a/bin:$PATH\"
exec ${P9RUN:-p9run} -init ~a/init.lua \"$@\"~%"
                  #$bash-minimal #$%xfce-programs #$%xfce-p9wm
                  #$(local-file %xfce-dir "xfce" #:recursive? #t
                                #:select? (lambda (file stat)
                                            (or (string-suffix? "/init.lua" file)
                                                (string-suffix? "/session.sh" file)))))))
      (chmod p9xfce #o555)))
