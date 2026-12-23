// The lines of an event file in /wm, as they come. If there is no such file
// (its service isn't running) it asks again, less and less.
import Quickshell.Io
import QtQuick

Item {
	id: root
	required property string file
	readonly property alias running: follow.running
	signal line(string text)
	signal lost()

	Process {
		id: follow
		running: true
		command: ["p9msg", "-f", root.file]
		stdout: SplitParser { onRead: text => { again.interval = 1000; root.line(text) } }
		onExited: { root.lost(); again.start() }
	}
	Timer {
		id: again
		interval: 1000
		onTriggered: { interval = Math.min(interval * 2, 60000); follow.running = true }
	}
}
