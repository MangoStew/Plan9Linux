;; Guix package for the 9P half of Plan9Linux: p9d, p9mountd and p9 (/net,
;; mounts, namespaces). Static Go, no graphics; guix.scm adds p9wm to it.
;;   guix build -f guix-tools.scm
;;   guix package -f guix-tools.scm
;; A store build is what p9mountd's strict rule trusts: p9d owned by root,
;; in root-owned directories, unmodifiable. It also gives the Shepherd
;; service (etc/p9mountd-service.scm) a binary no user can replace.
(use-modules (guix packages)
             (guix gexp)
             (guix build-system go)
             ((guix licenses) #:prefix license:)
             (gnu packages golang))

(define plan9linux-tools
  (let* ((dir (dirname (current-filename)))
         ;; Only these, so that work on p9wm doesn't rebuild the root daemon.
         (select? (lambda (file stat)
                    (let ((rel (string-drop file (string-length dir))))
                      (or (member rel '("/go.mod" "/9p" "/vendor" "/vendor/modules.txt"
                                        "/vendor/golang.org" "/vendor/golang.org/x"))
                          ;; what 9p/ imports, and what that needs
                          (string-prefix? "/vendor/golang.org/x/crypto" rel)
                          (string-prefix? "/vendor/golang.org/x/sys" rel)
                          (and (string-prefix? "/9p/" rel)
                               (not (string-prefix? "/9p/examples" rel))))))))
    (package
      (name "plan9linux-tools")
      (version "0.0.1")
      (source (local-file dir "plan9linux-tools-checkout"
                          #:recursive? #t
                          #:select? select?))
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
                  (invoke "go" "install" "-trimpath" "./9p/..."))))
            (replace 'check
              (lambda* (#:key tests? import-path #:allow-other-keys)
                (when tests?
                  (with-directory-excursion (string-append "src/" import-path)
                    (invoke "go" "test" "./...")))))
            (add-after 'install 'install-plan9-links
              ;; bin/9/{bind,mount,...} -> ../p9, for a Plan 9 style PATH entry.
              (lambda _
                (let ((nine (string-append #$output "/bin/9")))
                  (mkdir-p nine)
                  (for-each (lambda (c)
                              (symlink "../p9" (string-append nine "/" c)))
                            '("rfork" "newns" "bind" "mount" "import" "rexport" "rcpu"
                              "unmount" "ns"))))))))
      (home-page "https://example.invalid/plan9linux")
      (synopsis "Plan 9 namespaces and file servers on top of Linux")
      (description
       "p9d serves Plan 9 style devices (/net, sound, camera, screen, processes, disks) over 9P, p9mountd lets users
mount them inside their own namespaces, and p9 provides rfork, bind, mount,
unmount, ns and newns.")
      (license license:expat))))

plan9linux-tools
