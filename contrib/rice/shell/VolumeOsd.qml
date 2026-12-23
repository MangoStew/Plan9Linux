// The volume, for a moment, when it changes.
import Quickshell
import Quickshell.Services.Pipewire
import Quickshell.Wayland
import QtQuick

PanelWindow {
	id: root
	readonly property var audio: Pipewire.defaultAudioSink?.audio ?? null
	property bool ready: false	// not for the value it starts with
	function flash() { if (ready) { visible = true; hide.restart() } }
	screen: Quickshell.screens.find(s => s.name === Wm.state.monitor) ?? Quickshell.screens[0]
	visible: false
	anchors.bottom: true
	margins.bottom: 60
	implicitWidth: 300
	implicitHeight: 52
	color: "transparent"
	exclusionMode: ExclusionMode.Ignore
	WlrLayershell.namespace: "volume"

	Connections {
		target: root.audio
		function onVolumeChanged() { root.flash() }
		function onMutedChanged() { root.flash() }
	}
	Timer { id: hide; interval: 1200; onTriggered: root.visible = false }
	Timer { interval: 2000; running: true; onTriggered: root.ready = true }

	Rectangle {
		anchors.fill: parent
		radius: 16
		color: Qt.alpha(Theme.bg, 0.72)
		border { width: 1; color: Qt.alpha(Theme.fg, 0.12) }
		Row {	// ten cells, filled as far as it is loud
			anchors.centerIn: parent
			spacing: 5
			Repeater {
				model: 10
				Hex {
					required property int index
					readonly property bool on: root.audio && !root.audio.muted && root.audio.volume * 10 > index + 0.25
					r: 11
					light: on ? Theme.accentLight : "transparent"
					deep: on ? Theme.accent : "transparent"
					edge: on ? "transparent" : Qt.alpha(Theme.fg, 0.25)
				}
			}
		}
	}
}
