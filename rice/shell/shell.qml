// The honeycomb shell for ember (p9wm), in Quickshell.
import Quickshell
import QtQuick

ShellRoot {
	Variants {
		model: Quickshell.screens
		Scope {
			required property var modelData
			Wallpaper { screen: modelData }
			Bar { screen: modelData }
		}
	}
	Launcher {}
	Calendar {}
	VolumeOsd {}
	Notifications {}
}
