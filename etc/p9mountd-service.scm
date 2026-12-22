;; Shepherd service for p9mountd, for a Guix System config.
;; Nothing here is applied automatically. To use it, in
;; ~/.config/guix/config.scm:
;;
;;   (load "/home/gunter/Projects/Plan9Linux/etc/p9mountd-service.scm")
;;   ...
;;   (operating-system
;;     ...
;;     (groups (cons (user-group (name "p9") (system? #t)) %base-groups))
;;     ;; and add "p9" to your user-account's supplementary-groups
;;     (services (cons p9mountd-service ...)))
;;
;; then `sudo guix system reconfigure ~/.config/guix/config.scm` and log in
;; again (for the group). Users then run p9d from the same package
;; (`guix package -f guix.scm`, or guix-tools.scm), which p9mountd's strict rule trusts because
;; it is root-owned in /gnu/store; no -p9d flag is needed.

(use-modules (gnu services)
             (gnu services shepherd)
             (guix gexp))

;; the full package, for configs that also run p9wm
(define plan9linux
  (load (string-append (dirname (dirname (current-filename))) "/guix.scm")))

;; what the root daemon runs from: no graphics libraries
(define plan9linux-tools
  (load (string-append (dirname (dirname (current-filename)))
                       "/guix-tools.scm")))

(define p9mountd-service
  (simple-service
   'p9mountd shepherd-root-service-type
   (list (shepherd-service
          (provision '(p9mountd))
          (requirement '(file-systems))
          (documentation
           "Create 9p mounts for users inside their own namespaces (Plan9Linux).")
          (start #~(make-forkexec-constructor
                    (list #$(file-append plan9linux-tools "/bin/p9mountd")
                          "-group" "p9")
                    #:log-file "/var/log/p9mountd.log"))
          (stop #~(make-kill-destructor))))))
