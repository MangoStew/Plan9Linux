// A hexagon, a corner up.
import QtQuick
import QtQuick.Shapes

Shape {
	id: root
	property real r: 11
	property color light: "transparent"
	property color deep: light
	property color edge: "transparent"
	property real edgeWidth: 1
	readonly property real a: r * 0.866
	width: 2 * a
	height: 2 * r
	preferredRendererType: Shape.CurveRenderer
	ShapePath {
		strokeColor: root.edge
		strokeWidth: root.edgeWidth
		joinStyle: ShapePath.RoundJoin
		fillGradient: LinearGradient {
			x1: 0; y1: 0; x2: root.width; y2: root.height
			GradientStop { position: 0; color: root.light }
			GradientStop { position: 1; color: root.deep }
		}
		startX: root.a; startY: 0
		PathLine { x: 2 * root.a; y: root.r / 2 }
		PathLine { x: 2 * root.a; y: root.r * 1.5 }
		PathLine { x: root.a; y: 2 * root.r }
		PathLine { x: 0; y: root.r * 1.5 }
		PathLine { x: 0; y: root.r / 2 }
		PathLine { x: root.a; y: 0 }
	}
}
