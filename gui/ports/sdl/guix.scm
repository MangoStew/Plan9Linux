;; SDL 3 with the p9wm video driver (gui/ports/sdl/), and SDL 2's interface on top.
;;   guix build -f gui/ports/sdl/guix.scm       both; prints two directories
;; Programs needn't be rebuilt: SDL loads another copy of itself if told to
;; (SDL3_DYNAMIC_API, SDL_DYNAMIC_API). See doc/INSTALL.org, "SDL programs".
(use-modules (guix packages)
             (guix gexp)
             (guix utils)
             (gnu packages sdl))

(define %sdl-dir (dirname (current-filename)))

(define sdl3-plan9
  (package
    (inherit sdl3)
    (name "sdl3-plan9")
    (arguments
     (substitute-keyword-arguments (package-arguments sdl3)
       ((#:phases phases #~%standard-phases)
        #~(modify-phases #$phases
            (add-after 'unpack 'plan9-driver
              (lambda _
                (invoke "sh" #$(file-append (local-file %sdl-dir "plan9-sdl" #:recursive? #t
                                                        #:select? (lambda (file stat)
                                                                    (not (string-suffix? ".scm" file))))
                                            "/patch.sh")
                        ".")))))))))

(define sdl2-plan9
  (package
    (inherit sdl2-compat)
    (name "sdl2-compat-plan9")
    (inputs (modify-inputs (package-inputs sdl2-compat)
              (replace "sdl3" sdl3-plan9)))))

(list sdl3-plan9 sdl2-plan9)
