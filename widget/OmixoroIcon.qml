import QtQuick
import qs.Commons
import qs.Commons as Commons

Item {
  id: root

  property real iconSize: Style.font.icon
  property color color: Commons.Color.foreground
  property bool dimmed: false
  property bool showSlash: false
  property color alertColor: "transparent"

  width: iconSize
  height: iconSize
  implicitWidth: iconSize
  implicitHeight: iconSize
  opacity: color.a

  Image {
    anchors.fill: parent
    source: Qt.resolvedUrl("../assets/logo.svg")
    sourceSize.width: Math.ceil(width * 3)
    sourceSize.height: Math.ceil(height * 3)
    fillMode: Image.PreserveAspectFit
    mipmap: true
    opacity: root.dimmed ? 0.4 : 1
  }

  Rectangle {
    anchors.centerIn: parent
    visible: root.dimmed && root.showSlash
    width: parent.width * 0.95
    height: Math.max(1, parent.width * 0.13)
    radius: height / 2
    rotation: -45
    color: root.color
  }

  Rectangle {
    anchors.right: parent.right
    anchors.top: parent.top
    visible: root.alertColor.a > 0
    width: Math.max(3, parent.width * 0.34)
    height: width
    radius: width / 2
    color: root.alertColor
  }
}
