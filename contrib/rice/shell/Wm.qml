pragma Singleton
// p9wm: what ember says (/wm/status, and "tell" events), and asking it.
import Quickshell
import Quickshell.Io
import QtQuick

Singleton {
	id: root
	property var state: ({ monitor: "", window: 0, title: "", monitors: {} })
	signal told(string text)

	function monitor(name) {
		return state.monitors[name] ?? { workspace: 1, layout: "", windows: [] }
	}
	function ask(monitor, text) {
		const s = monitor && monitor !== state.monitor ? ["p9msg do monitor '" + monitor + "'; "] : [""]
		Quickshell.execDetached(["sh", "-c", s + "p9msg do " + text])
	}
	function take(s) {
		try { root.state = JSON.parse(s) } catch (e) { }	// another window manager's
	}

	Process {
		id: events
		running: true
		command: ["p9msg", "-f", "event"]
		stdout: SplitParser {
			onRead: line => {
				if (line.startsWith("status ")) root.take(line.slice(7))
				else if (line.startsWith("tell ")) root.told(line.slice(5))
			}
		}
		onStarted: first.running = true
		onExited: again.start()
	}
	Timer { id: again; interval: 1000; onTriggered: events.running = true }
	Process {
		id: first
		command: ["p9msg", "-r", "status"]
		stdout: StdioCollector { onStreamFinished: if (text) root.take(text) }
	}
}
