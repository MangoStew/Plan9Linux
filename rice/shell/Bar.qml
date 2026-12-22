import Quickshell
import Quickshell.Io
import Quickshell.Services.Pipewire
import Quickshell.Wayland
import QtQuick
import QtQuick.Layouts

PanelWindow {
	id: bar
	readonly property string name: screen?.name ?? ""
	readonly property var here: Wm.monitor(name)
	readonly property bool current: Wm.state.monitor === name
	anchors { top: true; left: true; right: true }
	margins { top: 8; left: 10; right: 10 }
	implicitHeight: 48
	color: "transparent"
	WlrLayershell.namespace: "bar"

	component Label: Text {
		color: Theme.fg
		font { family: Theme.font; pixelSize: 16 }
		verticalAlignment: Text.AlignVCenter
	}
	component Icon: Text {
		color: Theme.dim
		font { family: Theme.icons; pixelSize: 16 }
		verticalAlignment: Text.AlignVCenter
	}
	component Meter: RowLayout {	// an icon and a number that doesn't jump about
		property alias icon: i.text
		property alias text: l.text
		property bool hot: false
		spacing: 6
		Icon { id: i; color: parent.hot ? Theme.urgent : Theme.dim }
		Label { id: l; Layout.preferredWidth: 34 }
	}

	Rectangle {
		anchors.fill: parent
		radius: 14
		color: Theme.glass
		border { width: 1; color: Qt.alpha(Theme.fg, 0.10) }
	}

	RowLayout {
		anchors { fill: parent; leftMargin: 14; rightMargin: 16 }
		spacing: 16

		Comb {
			monitor: bar.name
			Layout.alignment: Qt.AlignVCenter
		}
		Label {
			text: bar.here.layout
			color: Theme.dim
			TapHandler { onTapped: Wm.ask(bar.name, "layout") }
			HoverHandler { cursorShape: Qt.PointingHandCursor }
		}
		Item { Layout.fillWidth: true }

		Meter { icon: "\uf4bc"; text: Stats.cpu + "%"; hot: Stats.cpu > 90 }
		Meter { icon: "\uefc5"; text: Stats.memory + "%"; hot: Stats.memory > 90 }
		Meter {
			id: volume
			readonly property var audio: Pipewire.defaultAudioSink?.audio ?? null
			visible: audio !== null
			icon: !audio || audio.muted ? "\uf466" : "\uf028"
			text: audio ? Math.round(audio.volume * 100) + "%" : ""
			TapHandler { onTapped: volume.audio.muted = !volume.audio.muted }
			WheelHandler {
				acceptedDevices: PointerDevice.Mouse | PointerDevice.TouchPad
				onWheel: e => volume.audio.volume = Math.max(0, Math.min(1, volume.audio.volume + (e.angleDelta.y > 0 ? 0.05 : -0.05)))
			}
		}
		Label {
			text: Qt.formatDateTime(clock.date, "ddd d MMM")
			color: Theme.dim
		}
		Label {
			text: Qt.formatDateTime(clock.date, "HH:mm")
			font { pixelSize: 20; weight: Font.DemiBold }
			TapHandler { onTapped: Wm.told("calendar " + bar.name) }
			HoverHandler { cursorShape: Qt.PointingHandCursor }
		}
	}

	Label {		// the title, in the middle of the bar, not of what is left
		anchors.centerIn: parent
		width: Math.min(implicitWidth, bar.width * 0.36)
		elide: Text.ElideMiddle
		text: bar.current ? Wm.state.title : ""
	}

	SystemClock { id: clock; precision: SystemClock.Minutes }
	PwObjectTracker { objects: [Pipewire.defaultAudioSink] }
}
