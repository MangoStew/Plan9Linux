// The wallpaper; it shifts a little as you go from workspace to workspace.
import Quickshell
import Quickshell.Wayland
import QtQuick

PanelWindow {
	id: root
	anchors { top: true; bottom: true; left: true; right: true }
	exclusionMode: ExclusionMode.Ignore
	WlrLayershell.layer: WlrLayer.Background
	WlrLayershell.namespace: "wallpaper"
	color: Theme.bg

	Image {
		readonly property real spare: width - root.width
		width: root.width * 1.06
		height: root.height * 1.06
		y: -(height - root.height) / 2
		x: -spare * (Wm.monitor(root.screen?.name ?? "").workspace - 1) / 8
		source: "file://" + (Quickshell.env("RICE_WALLPAPER") || Quickshell.env("HOME") + "/.config/theme/wallpaper")
		fillMode: Image.PreserveAspectCrop
		asynchronous: true
		opacity: status === Image.Ready ? 1 : 0
		Behavior on opacity { NumberAnimation { duration: 500 } }
		Behavior on x { NumberAnimation { duration: 320; easing.type: Easing.OutCubic } }
	}
}
