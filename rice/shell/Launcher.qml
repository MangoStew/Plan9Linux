// Programs: super-p. Type, Return; Escape or super-p again to leave.
import Quickshell
import Quickshell.Wayland
import QtQuick
import QtQuick.Layouts

PanelWindow {
	id: root
	property bool open: false
	readonly property var found: {
		const q = input.text.toLowerCase().trim()
		const score = e => {
			const n = e.name.toLowerCase()
			if (n.startsWith(q)) return 0
			if (n.split(/\s+/).some(w => w.startsWith(q))) return 1
			if (n.includes(q)) return 2
			return (e.genericName + " " + e.comment).toLowerCase().includes(q) ? 3 : 9
		}
		return DesktopEntries.applications.values
			.map(e => [score(e), e]).filter(p => p[0] < 9)
			.sort((a, b) => a[0] - b[0] || a[1].name.localeCompare(b[1].name)).map(p => p[1])
	}
	function run() {
		const e = found[list.currentIndex]
		if (e) {
			if (e.runInTerminal) Quickshell.execDetached(["foot"].concat([...e.command]))
			else e.execute()
		} else if (input.text.trim())
			Quickshell.execDetached(["sh", "-c", input.text])
		open = false
	}
	screen: Quickshell.screens.find(s => s.name === Wm.state.monitor) ?? Quickshell.screens[0]
	visible: open
	implicitWidth: 560
	implicitHeight: 472
	color: "transparent"
	exclusionMode: ExclusionMode.Ignore
	WlrLayershell.layer: WlrLayer.Overlay
	WlrLayershell.keyboardFocus: WlrKeyboardFocus.Exclusive
	WlrLayershell.namespace: "launcher"
	onOpenChanged: if (open) { input.text = ""; list.currentIndex = 0; input.forceActiveFocus() }

	Connections {
		target: Wm
		function onTold(text) { if (text === "launcher") root.open = !root.open }
	}

	Rectangle {
		anchors.fill: parent
		radius: 18
		color: Qt.alpha(Theme.bg, 0.72)
		border { width: 1; color: Qt.alpha(Theme.fg, 0.12) }

		ColumnLayout {
			anchors { fill: parent; margins: 16 }
			spacing: 12
			RowLayout {
				spacing: 12
				Layout.leftMargin: 6
				Hex { r: 12; light: Theme.accentLight; deep: Theme.accent }
				TextInput {
					id: input
					Layout.fillWidth: true
					focus: true
					color: Theme.fg
					selectionColor: Theme.accent
					selectedTextColor: Theme.onAccent
					font { family: Theme.font; pixelSize: 22 }
					onTextChanged: list.currentIndex = 0
					Keys.onEscapePressed: root.open = false
					Keys.onReturnPressed: root.run()
					Keys.onEnterPressed: root.run()
					Keys.onUpPressed: list.decrementCurrentIndex()
					Keys.onDownPressed: list.incrementCurrentIndex()
					Keys.onTabPressed: list.incrementCurrentIndex()
					Text {
						visible: input.text === ""
						text: "Run a program or command"
						color: Qt.alpha(Theme.dim, 0.6)
						font: input.font
					}
				}
			}
			ListView {
				id: list
				Layout.fillWidth: true
				Layout.fillHeight: true
				clip: true
				model: root.found
				highlightMoveDuration: 90
				highlight: Rectangle { radius: 10; color: Qt.alpha(Theme.accent, 0.24) }
				delegate: Item {
					id: row
					required property var modelData
					required property int index
					width: list.width
					height: 44
					RowLayout {
						anchors { fill: parent; leftMargin: 10; rightMargin: 12 }
						spacing: 12
						Image {
							Layout.preferredWidth: 26
							Layout.preferredHeight: 26
							sourceSize { width: 26; height: 26 }
							source: Quickshell.iconPath(row.modelData.icon, true)
						}
						Text {
							text: row.modelData.name
							color: Theme.fg
							font { family: Theme.font; pixelSize: 17 }
						}
						Text {
							Layout.fillWidth: true
							horizontalAlignment: Text.AlignRight
							elide: Text.ElideRight
							text: row.modelData.genericName
							color: Qt.alpha(Theme.dim, 0.7)
							font { family: Theme.font; pixelSize: 14 }
						}
					}
					HoverHandler { onHoveredChanged: if (hovered) list.currentIndex = row.index }
					TapHandler { onTapped: root.run() }
				}
				Text {
					visible: list.count === 0
					anchors { left: parent.left; leftMargin: 10; top: parent.top; topMargin: 10 }
					text: "No program has that name. Return runs it as a command."
					color: Theme.dim
					font { family: Theme.font; pixelSize: 16 }
				}
			}
		}
	}
}
