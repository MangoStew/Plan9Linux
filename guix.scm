;; Guix package for Plan9Linux, built from this checkout.
;;   guix build -f guix.scm          build (binaries land in /gnu/store, root-owned)
;;   guix package -f guix.scm        install into your profile
;; A store build is what p9mountd's strict rule trusts: p9d owned by root,
;; in root-owned directories, unmodifiable. It also gives the Shepherd
;; service (etc/p9mountd-service.scm) a binary no user can replace.
(use-modules (guix packages)
             (guix gexp)
             (guix build-system go)
             ((guix licenses) #:prefix license:)
             (gnu packages golang)
             (gnu packages admin)
             (gnu packages freedesktop)
             (gnu packages linux)
             (gnu packages lua)
             (gnu packages pkg-config)
             (gnu packages plan9)
             (gnu packages terminals)
             (gnu packages wm)
             (gnu packages xdisorg))

(define %source-dir (dirname (current-filename)))

(define (source-file? file stat)
  ;; Only what the build needs: no bin/, no editor or VCS litter.
  (let ((rel (string-drop file (string-length %source-dir))))
    (not (or (string-prefix? "/bin" rel)
             (string-prefix? "/.git" rel)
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
              (invoke "go" "install" "-trimpath" "./cmd/...")
              ;; p9wm: cgo, linking plan9port's libraries; KMS and
              ;; headless backends (nested is for development only).
              (let ((plan9 #$(file-append plan9port "/plan9")))
                (setenv "CGO_ENABLED" "1")
                (setenv "CGO_CFLAGS" (string-append "-I" plan9 "/include -O2"))
                (setenv "CGO_LDFLAGS" (string-append "-L" plan9 "/lib"))
                (invoke "go" "install" "-trimpath" "./cmd/p9wm")
                (invoke "sh" "p9wl/build.sh" "p9wl/p9wl")
                (setenv "CGO_ENABLED" "0")))))
        (replace 'check
          (lambda* (#:key tests? import-path #:allow-other-keys)
            (when tests?
              (with-directory-excursion (string-append "src/" import-path)
                (setenv "CGO_ENABLED" "0")
                (invoke "go" "test" "./...")))))
        (add-after 'install 'install-plan9-links
          ;; bin/9/{bind,mount,...} -> ../p9, for a Plan 9 style PATH entry.
          (lambda _
            (let ((nine (string-append #$output "/bin/9")))
              (mkdir-p nine)
              (for-each (lambda (c) (symlink "../p9" (string-append nine "/" c)))
                        '("rfork" "newns" "bind" "mount" "unmount" "ns")))
            (install-file "src/plan9linux/p9wl/p9wl" (string-append #$output "/bin"))
            ;; p9run: starts p9d and p9wm on a VT (see run.sh)
            (let ((run (string-append #$output "/bin/p9run")))
              (copy-file "src/plan9linux/etc/p9run" run)
              (substitute* run
                (("@PLAN9@") #$(file-append plan9port "/plan9"))
                (("@FOOT@") #$foot)
                (("@WLBIN@") (string-append #$(file-append foot "/bin") ":"
                                            #$(file-append wmenu "/bin"))))
              (chmod run #o555))
            ;; spike/test helpers are not part of the installed set
            (for-each (lambda (f)
                        (let ((p (string-append #$output "/bin/" f)))
                          (when (file-exists? p) (delete-file p))))
                      '("spikemount" "hello9p" "union9p" "errmap")))))))
  (native-inputs (list pkg-config wayland wayland-protocols wlr-protocols))
  (inputs (list plan9port pixman lua-5.4 libdrm libseat libinput eudev libxkbcommon
                wayland foot wmenu))
  (home-page "https://example.invalid/plan9linux")
  (synopsis "Plan 9 namespaces and file servers on top of Linux")
  (description
   "p9d serves Plan 9 style devices (/net) over 9P, p9mountd lets users
mount them inside their own namespaces, and p9 provides rfork, bind, mount,
unmount, ns and newns. p9wm is a rio-style window system on KMS that runs
plan9port programs (acme, sam, 9term) and, through p9wl, Wayland ones.")
  (license license:expat))
