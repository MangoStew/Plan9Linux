// The month, under the clock: click the clock. The wheel turns the pages.
import Quickshell
import Quickshell.Wayland
import QtQuick
import QtQuick.Layouts

PanelWindow {
	id: root
	property bool open: false
	property string monitor: ""
	property int months: 0
	readonly property date first: new Date(clock.date.getFullYear(), clock.date.getMonth() + months, 1)
	readonly property int lead: (first.getDay() - Qt.locale().firstDayOfWeek + 7) % 7
	screen: Quickshell.screens.find(s => s.name === monitor) ?? Quickshell.screens[0]
	visible: open
	anchors { top: true; right: true }
	margins { top: 8; right: 10 }
	implicitWidth: 312
	implicitHeight: 300
	color: "transparent"
	WlrLayershell.namespace: "calendar"

	Connections {
		target: Wm
		function onTold(text) {
			if (!text.startsWith("calendar")) return
			root.monitor = text.slice(9) || Wm.state.monitor
			root.months = 0
			root.open = !root.open
		}
	}
	SystemClock { id: clock; precision: SystemClock.Minutes }

	Rectangle {
		anchors.fill: parent
		radius: 14
		color: Qt.alpha(Theme.bg, 0.72)
		border { width: 1; color: Qt.alpha(Theme.fg, 0.12) }
		WheelHandler { onWheel: e => root.months += e.angleDelta.y > 0 ? -1 : 1 }
		Text {
			id: title
			x: 20; y: 14
			text: Qt.formatDate(root.first, "MMMM yyyy")
			color: Theme.fg
			font { family: Theme.font; pixelSize: 19; weight: Font.DemiBold }
		}
		Grid {
			x: 16; y: 50
			columns: 7
			Repeater {
				model: 49
				Item {
					id: day
					required property int index
					readonly property date date: new Date(root.first.getFullYear(), root.first.getMonth(), index - 6 - root.lead)
					readonly property bool today: index >= 7 && date.toDateString() === clock.date.toDateString()
					width: 40; height: 34
					Hex { visible: day.today; anchors.centerIn: parent; r: 17; light: Theme.accentLight; deep: Theme.accent }
					Text {
						anchors.centerIn: parent
						text: day.index < 7 ? Qt.locale().dayName((day.index + Qt.locale().firstDayOfWeek) % 7, Locale.ShortFormat).slice(0, 2) : day.date.getDate()
						color: day.today ? Theme.onAccent : day.index < 7 ? Theme.dim
							: day.date.getMonth() === root.first.getMonth() ? Theme.fg : Qt.alpha(Theme.dim, 0.35)
						font { family: Theme.font; pixelSize: 15 }
					}
				}
			}
		}
	}
}
