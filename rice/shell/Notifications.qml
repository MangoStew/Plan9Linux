// Notifications, under the bar at the right. A click dismisses one.
import Quickshell
import Quickshell.Services.Notifications
import Quickshell.Wayland
import QtQuick

PanelWindow {
	id: root
	screen: Quickshell.screens.find(s => s.name === Wm.state.monitor) ?? Quickshell.screens[0]
	visible: server.trackedNotifications.values.length > 0
	anchors { top: true; right: true }
	margins { top: 8; right: 10 }
	implicitWidth: 380
	implicitHeight: Math.max(1, column.height)
	color: "transparent"
	WlrLayershell.namespace: "notifications"

	NotificationServer {
		id: server
		bodySupported: true
		onNotification: n => n.tracked = true
	}
	Column {
		id: column
		width: parent.width
		spacing: 8
		Repeater {
			model: server.trackedNotifications
			Rectangle {
				id: card
				required property var modelData
				readonly property bool critical: modelData.urgency === NotificationUrgency.Critical
				width: column.width
				height: text.height + 26
				radius: 14
				color: Qt.alpha(Theme.bg, 0.72)
				border { width: 1; color: critical ? Theme.urgent : Qt.alpha(Theme.fg, 0.12) }
				Column {
					id: text
					x: 18; y: 13
					width: parent.width - 36
					spacing: 4
					Text {
						width: parent.width
						text: card.modelData.summary
						textFormat: Text.PlainText
						elide: Text.ElideRight
						color: Theme.fg
						font { family: Theme.font; pixelSize: 17; weight: Font.DemiBold }
					}
					Text {
						visible: text !== ""
						width: parent.width
						text: card.modelData.body
						textFormat: Text.PlainText
						wrapMode: Text.Wrap
						maximumLineCount: 5
						elide: Text.ElideRight
						color: Theme.dim
						font { family: Theme.font; pixelSize: 15 }
					}
				}
				TapHandler { onTapped: card.modelData.dismiss() }
				Timer {
					running: !card.critical
					interval: card.modelData.expireTimeout > 0 ? card.modelData.expireTimeout : 6000
					onTriggered: card.modelData.expire()
				}
			}
		}
	}
}
