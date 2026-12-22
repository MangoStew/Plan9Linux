// Workspaces, as cells of the comb: odd ones above, even ones in between
// below. Full cells have windows; the gold one is on the screen.
import QtQuick

Item {
	id: root
	required property string monitor
	readonly property var here: Wm.monitor(monitor)
	readonly property real r: 11
	readonly property real step: r * 0.866 + 1.2
	width: 10 * step
	height: r * 3.5 + 2

	Repeater {
		model: 9
		Hex {
			id: cell
			required property int index
			readonly property bool active: root.here.workspace === index + 1
			readonly property int count: root.here.windows[index] ?? 0
			r: root.r
			x: index * root.step
			y: index % 2 ? r * 1.5 + 2 : 0
			scale: active ? 1.08 : over.hovered ? 1.04 : 1
			z: active ? 1 : 0
			light: active ? Theme.accentLight : count ? Qt.alpha(Theme.fg, 0.2) : "transparent"
			deep: active ? Theme.accent : light
			edge: active ? "transparent" : Qt.alpha(Theme.fg, over.hovered ? 0.6 : 0.22)
			Behavior on scale { NumberAnimation { duration: 180; easing.type: Easing.OutBack } }
			Behavior on light { ColorAnimation { duration: 180 } }
			Text {
				anchors.centerIn: parent
				text: cell.index + 1
				color: cell.active ? Theme.onAccent : cell.count ? Theme.fg : Qt.alpha(Theme.dim, 0.6)
				font { family: Theme.font; pixelSize: 12; weight: cell.active ? Font.Bold : Font.Medium }
			}
			HoverHandler { id: over }
			TapHandler { onTapped: Wm.ask(root.monitor, "view " + (cell.index + 1)) }
		}
	}
}
