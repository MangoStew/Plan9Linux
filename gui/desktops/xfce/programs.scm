;; XFCE as the desktop runs it: its own packages, unmodified.
(use-modules (gnu packages) (guix profiles))
(specifications->manifest
 (list "xfce4-session" "xfce4-panel" "xfdesktop" "xfce4-settings" "xfconf"
       "xfce4-appfinder" "xfce4-notifyd" "xfce4-terminal" "thunar" "garcon" "libxfce4ui" "exo"
       "adwaita-icon-theme" "elementary-xfce-icon-theme" "hicolor-icon-theme"
       "shared-mime-info" "gtk+:bin" "dbus" "glib:bin" "dconf"))
