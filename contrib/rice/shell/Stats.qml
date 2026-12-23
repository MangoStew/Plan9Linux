pragma Singleton
// Processor and memory use, in percent, every other second.
import Quickshell
import Quickshell.Io
import QtQuick

Singleton {
	id: root
	property int cpu: 0
	property int memory: 0
	property var last: [0, 0]

	FileView {
		id: stat
		path: "/proc/stat"
		onLoaded: {
			const n = text().split("\n")[0].split(/\s+/).slice(1, 9).map(Number)
			const all = n.reduce((a, b) => a + b, 0), idle = n[3] + n[4]
			const d = all - root.last[0]
			if (root.last[0] && d > 0) root.cpu = Math.round(100 * (1 - (idle - root.last[1]) / d))
			root.last = [all, idle]
		}
	}
	FileView {
		id: mem
		path: "/proc/meminfo"
		onLoaded: {
			const get = k => Number(text().match(new RegExp(k + ":\\s+(\\d+)"))[1])
			root.memory = Math.round(100 * (1 - get("MemAvailable") / get("MemTotal")))
		}
	}
	Timer {
		interval: 2000; running: true; repeat: true
		onTriggered: { stat.reload(); mem.reload() }
	}
}
