pragma Singleton
// Colours: ~/.config/theme/current.sh (key=RRGGBB) over these defaults.
import Quickshell
import Quickshell.Io
import QtQuick

Singleton {
	id: root
	property var c: ({ bg: "222222", bg_alt: "333333", border: "444444", accent: "d4a017",
		on_accent: "1c1b19", fg: "eeeeee", fg_dim: "bbbbbb", urgent: "ff0000" })
	function get(k) { return "#" + c[k] }

	readonly property color bg: get("bg")
	readonly property color raised: get("bg_alt")
	readonly property color line: get("border")
	readonly property color accent: get("accent")
	readonly property color accentLight: Qt.tint(accent, "#73ffffff")
	readonly property color onAccent: get("on_accent")
	readonly property color fg: get("fg")
	readonly property color dim: get("fg_dim")
	readonly property color urgent: get("urgent")
	readonly property color glass: Qt.alpha(bg, 0.62)	// p9wm blurs what is behind
	readonly property string font: "Iosevka Term"
	readonly property string icons: "Symbols Nerd Font"

	FileView {
		id: file
		property string fallback: Quickshell.env("RICE_PALETTE") ?? ""
		path: fallback || Quickshell.env("HOME") + "/.config/theme/current.sh"
		watchChanges: true
		printErrors: false
		onFileChanged: reload()
		onLoaded: {
			const t = Object.assign({}, root.c)
			for (const l of String(text()).split("\n")) {
				const m = l.match(/^(\w+)=([0-9a-fA-F]{6})$/)
				if (m) t[m[1]] = m[2]
			}
			root.c = t
		}
	}
}
