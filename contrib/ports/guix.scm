;; Programs ported to p9wm windows (contrib/ports/, doc/PORTING.org).
;;   guix build -f contrib/ports/guix.scm     mpv and kitty; prints their directories
;; Outside p9wm they work as they always did. foot, emacs and others that are
;; too tied to Wayland run as they are, under p9way (../../guix.scm has it).
(use-modules (guix packages)
             (guix gexp)
             (guix utils)
             (gnu packages gl)
             (gnu packages terminals)
             (gnu packages video))

;; What the port in dir needs, so that other changes don't build it again.
(define %ports-dir (dirname (current-filename)))
(define (port-files dir)
  (local-file %ports-dir (string-append "plan9-port-" dir)
              #:recursive? #t
              #:select?
              (lambda (file stat)
                (let ((rel (string-drop file (+ 1 (string-length %ports-dir)))))
                  (or (string=? rel dir)
                      (string-prefix? (string-append dir "/") rel)
                      (member rel '("patch-lib.sh" "p9win.c" "p9win.h"
                                    "p9gl.c" "p9gl.h")))))))

(define* (ported base name dir #:optional (source "."))
  (package
    (inherit base)
    (name name)
    (inputs (modify-inputs (package-inputs base)
              (append mesa)))
    (arguments
     (substitute-keyword-arguments (package-arguments base)
       ((#:phases phases #~%standard-phases)
        #~(modify-phases #$phases
            (add-after 'unpack 'plan9-port
              (lambda _
                (invoke "chmod" "-R" "u+w" #$source)    ; go-build-system links it read-only
                (invoke "sh" (string-append #$(port-files dir) "/" #$dir "/patch.sh") #$source)))))))))

(define mpv-plan9 (ported mpv "mpv-plan9" "mpv"))
(define kitty-plan9 (ported kitty "kitty-plan9" "kitty"
                            "src/github.com/kovidgoyal/kitty"))

(list mpv-plan9 kitty-plan9)
