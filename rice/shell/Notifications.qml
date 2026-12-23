// Notifications, under the bar at the right: those of /wm/notify (p9notify),
// and those that programs send by D-Bus.
import Quickshell
import Quickshell.Services.Notifications
import Quickshell.Wayland
import QtQuick

PanelWindow {
	id: root
	readonly property int most: 6	// of each at a time; the oldest first
	property var notes: []
	screen: Quickshell.screens.find(s => s.name === Wm.state.monitor) ?? Quickshell.screens[0]
	visible: notes.length + server.trackedNotifications.values.length > 0
	anchors { top: true; right: true }
	margins { top: 8; right: 10 }
	implicitWidth: 380
	implicitHeight: Math.max(1, column.height)
	color: "transparent"
	WlrLayershell.namespace: "notifications"

	Follow {
		file: "notify/event"
		onLine: text => {
			if (text.startsWith("new ")) {
				try { root.notes = [...root.notes, JSON.parse(text.slice(4))] } catch (e) { }
			} else if (text.startsWith("gone ")) {
				const id = Number(text.slice(5))
				root.notes = root.notes.filter(n => n.id !== id)
			}
		}
		onLost: root.notes = []
	}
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
			model: root.notes.slice(0, root.most)
			Card {
				required property var modelData
				width: column.width
				title: modelData.title
				body: modelData.body
				urgent: modelData.urgent
				onDismissed: Quickshell.execDetached(["p9msg", "-w", "notify/ctl", "dismiss " + modelData.id])
			}
		}
		Repeater {
			model: server.trackedNotifications
			Card {
				id: card
				required property var modelData
				width: column.width
				title: modelData.summary
				body: modelData.body
				urgent: modelData.urgency === NotificationUrgency.Critical
				onDismissed: modelData.dismiss()
				Timer {
					running: !card.urgent
					interval: card.modelData.expireTimeout > 0 ? card.modelData.expireTimeout : 6000
					onTriggered: card.modelData.expire()
				}
			}
		}
	}
}
