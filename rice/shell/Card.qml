// One notification. A click dismisses it.
import QtQuick

Rectangle {
	id: card
	property string title
	property string body
	property bool urgent: false
	signal dismissed()
	height: column.height + 26
	radius: 14
	color: Qt.alpha(Theme.bg, 0.72)
	border { width: 1; color: urgent ? Theme.urgent : Qt.alpha(Theme.fg, 0.12) }
	Column {
		id: column
		x: 18; y: 13
		width: parent.width - 36
		spacing: 4
		Text {
			width: parent.width
			text: card.title
			textFormat: Text.PlainText
			elide: Text.ElideRight
			color: Theme.fg
			font { family: Theme.font; pixelSize: 17; weight: Font.DemiBold }
		}
		Text {
			visible: text !== ""
			width: parent.width
			text: card.body
			textFormat: Text.PlainText
			wrapMode: Text.Wrap
			maximumLineCount: 5
			elide: Text.ElideRight
			color: Theme.dim
			font { family: Theme.font; pixelSize: 15 }
		}
	}
	TapHandler { onTapped: card.dismissed() }
}
