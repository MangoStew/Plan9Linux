;; Guix package for all of Plan9Linux, built from this checkout: p9wm, p9wl,
;; p9way, p9mcp, p9msg, p9panel, p9ui, p9desk and p9run, with links to the tools of guix-tools.scm.
;;   guix build -f guix.scm          build
;;   guix package -f guix.scm        install into your profile
;; For /net, mounts and namespaces alone, use guix-tools.scm instead.
(use-modules (guix packages)
             (guix gexp)
             (guix build-system go)
             ((guix licenses) #:prefix license:)
             (gnu packages golang)
             (gnu packages admin)
             (gnu packages freedesktop)
             (gnu packages gl)
             (gnu packages linux)
             (gnu packages lua)
             (gnu packages pkg-config)
             (gnu packages plan9)
             (gnu packages wm)
             (gnu packages xdisorg)
             (gnu packages xorg))

(define %source-dir (dirname (current-filename)))

(define plan9linux-tools
  (load (string-append %source-dir "/guix-tools.scm")))

;; kitty with p9wm windows of its own (gui/ports/kitty/)
(define kitty-plan9
  (cadr (load (string-append %source-dir "/gui/ports/guix.scm"))))

(define (source-file? file stat)
  ;; Only what the build needs: no bin/, no editor or VCS litter, no docs.
  (let ((rel (string-drop file (string-length %source-dir))))
    (not (or (string-prefix? "/bin" rel)
             (string-prefix? "/out" rel)
             (string-prefix? "/." rel)          ; .git, .claude, .#lock files
             (string-prefix? "/#" rel)
             (string-suffix? ".md" rel)
             (and (string-suffix? ".org" rel)    ; not vendor/golang.org
                  (eq? 'regular (stat:type stat)))
             (string-suffix? "~" rel)))))

(package
  (name "plan9linux")
  (version "0.0.1")
  (source (local-file %source-dir "plan9linux-checkout"
                      #:recursive? #t
                      #:select? source-file?))
  (build-system go-build-system)
  (arguments
   (list
    #:go go-1.27
    #:import-path "plan9linux"
    #:install-source? #f
    #:phases
    #~(modify-phases %standard-phases
        (replace 'build
          (lambda* (#:key import-path #:allow-other-keys)
            (with-directory-excursion (string-append "src/" import-path)
              (setenv "CGO_ENABLED" "0")
              (invoke "go" "install" "-trimpath" "./gui/tools/p9mcp" "./gui/tools/p9msg" "./gui/panel/p9panel" "./gui/panel/p9ui" "./gui/session/p9session" "./gui/session/p9desk" "./gui/session/p9greet")
              ;; p9wm: cgo, linking plan9port's libraries; KMS and
              ;; headless backends (nested is for development only).
              (let ((plan9 #$(file-append plan9port "/plan9")))
                (setenv "CGO_ENABLED" "1")
                (setenv "CGO_CFLAGS" (string-append "-I" plan9 "/include -O2"))
                (setenv "CGO_LDFLAGS" (string-append "-L" plan9 "/lib"))
                (invoke "go" "install" "-trimpath" "./gui/p9wm")
                (invoke "sh" "gui/p9wl/build.sh" "gui/p9wl/p9wl")
                (invoke "sh" "gui/ports/build.sh" "gui/ports/p9way")
                (invoke "sh" "9p/p9view/build.sh" "9p/p9view/p9view")
                (invoke "sh" "gui/session/p9auth/build.sh" "gui/session/p9auth/p9auth")
                (setenv "CGO_ENABLED" "0")))))
        (replace 'check
          (lambda* (#:key tests? import-path #:allow-other-keys)
            (when tests?
              (with-directory-excursion (string-append "src/" import-path)
                (setenv "CGO_ENABLED" "0")
                (invoke "go" "test" "./...")))))
        (add-after 'install 'install-rest
          (lambda _
            ;; p9run and p9wm look for these next to themselves.
            (for-each (lambda (f)
                        (symlink (string-append #$plan9linux-tools "/bin/" f)
                                 (string-append #$output "/bin/" f)))
                      '("p9" "p9d" "p9mountd" "9"))
            (install-file "src/plan9linux/gui/p9wl/p9wl" (string-append #$output "/bin"))
            (install-file "src/plan9linux/gui/ports/p9way" (string-append #$output "/bin"))
            ;; of no use until it is setuid root: etc/p9mountd-service.scm
            (install-file "src/plan9linux/9p/p9view/p9view" (string-append #$output "/bin"))
            (install-file "src/plan9linux/gui/session/p9auth/p9auth" (string-append #$output "/bin"))
            ;; p9run: starts p9d and p9wm on a VT (see run.sh)
            (let ((run (string-append #$output "/bin/p9run")))
              (copy-file "src/plan9linux/gui/session/p9run" run)
              (substitute* run
                (("@PLAN9@") #$(file-append plan9port "/plan9"))
                (("@KITTY@") #$(file-append kitty-plan9 "/bin:"))
                (("@WLBIN@") (string-append #$(file-append xwayland-satellite "/bin") ":"
                                            #$(file-append xorg-server-xwayland "/bin") ":"
                                            ;; for the volume and brightness keys (p9ui :osd)
                                            #$(file-append wireplumber "/bin") ":"
                                            #$(file-append brightnessctl "/bin"))))
              (chmod run #o555)
              ;; p9wm in the list of gdm, sddm and other login managers
              (let ((desktop (string-append #$output "/share/wayland-sessions/p9wm.desktop")))
                (mkdir-p (dirname desktop))
                (copy-file "src/plan9linux/etc/p9wm.desktop" desktop)
                (substitute* desktop
                  (("/usr/local/bin/p9run") run)))))))))
  (native-inputs (list pkg-config wayland wayland-protocols wlr-protocols))
  (inputs (list plan9linux-tools plan9port linux-pam pixman lua-5.4 libdrm mesa libseat libinput eudev libxkbcommon
                wayland kitty-plan9 xwayland-satellite xorg-server-xwayland wireplumber brightnessctl))
  (home-page "https://example.invalid/plan9linux")
  (synopsis "Plan 9 namespaces and file servers on top of Linux")
  (description
   "p9d serves Plan 9 style devices (/net) over 9P, p9mountd lets users
mount them inside their own namespaces, and p9 provides rfork, bind, mount,
unmount, ns and newns. p9wm is a rio-style window system on KMS that runs
plan9port programs (acme, sam, 9term) and, through p9wl, Wayland ones.")
  (license license:expat))
