import QtQuick
import qs.Commons
import qs.Ui
import "../Model.js" as Model

Canvas {
  id: diagram

  required property Theme theme
  property var flows: ({ sources: [], hops: [], targets: [], links: [] })
  // The displayed link for the stack under the cursor, or null.
  property var hot: null

  readonly property real pad: Style.space(14)
  readonly property real sourceX: Style.space(86)
  readonly property real targetX: width - Style.space(96)
  readonly property real hopX: (sourceX + targetX) / 2

  function rowY(index, count) {
    return count < 2 ? height / 2 : pad + index * (height - pad * 2) / (count - 1)
  }

  function isHot(source, target) {
    return hot !== null && (source === undefined || source === hot.source)
      && (target === undefined || target === hot.target)
  }

  PanelText {
    theme: diagram.theme
    visible: diagram.flows.sources.length === 0
    anchors.verticalCenter: parent.verticalCenter
    text: "No connection flows yet."
    color: diagram.theme.dim
  }

  Repeater {
    model: diagram.flows.sources
    NameText {
      required property var modelData
      required property int index
      theme: diagram.theme
      width: Math.min(implicitWidth, diagram.sourceX - Style.space(8))
      x: diagram.sourceX - Style.space(6) - width
      y: diagram.rowY(index, diagram.flows.sources.length) - height / 2
      text: modelData.name || "other"
      color: diagram.isHot(modelData.name, undefined) ? diagram.theme.accent : diagram.theme.foreground
    }
  }

  Repeater {
    model: diagram.flows.hops
    Item {
      id: hop
      required property var modelData
      required property int index
      width: Style.space(16)
      height: 14
      x: diagram.hopX - width / 2
      y: diagram.rowY(index, diagram.flows.hops.length) - height / 2

      Rectangle {
        anchors.centerIn: parent
        width: 4
        height: parent.height
        color: hover.hovered || (diagram.hot && diagram.hot.hop === hop.modelData.name)
          ? diagram.theme.accent : diagram.theme.foreground
      }

      HoverHandler { id: hover }
      PanelToolTip {
        visible: hover.hovered
        text: hop.modelData.name
        fontFamily: diagram.theme.fontFamily
      }
    }
  }

  Repeater {
    model: diagram.flows.targets
    Item {
      id: target
      required property var modelData
      required property int index
      x: diagram.targetX + Style.space(6)
      y: diagram.rowY(index, diagram.flows.targets.length)
      width: diagram.width - x - Style.space(2)

      NameText {
        theme: diagram.theme
        width: parent.width
        y: -Style.space(5) - height / 2
        text: target.modelData.name || "other"
        color: diagram.isHot(undefined, target.modelData.name) ? diagram.theme.accent : diagram.theme.foreground
      }
      PanelText {
        theme: diagram.theme
        y: Style.space(7) - height / 2
        text: Model.formatBytes(target.modelData.bytes)
        color: diagram.theme.dim
      }
    }
  }

  onFlowsChanged: requestPaint()
  onHotChanged: requestPaint()
  onWidthChanged: requestPaint()
  onHeightChanged: requestPaint()
  onVisibleChanged: if (visible) requestPaint()

  onPaint: {
    var ctx = getContext("2d")
    ctx.reset()
    var sources = flows.sources
    var targets = flows.targets
    var hops = flows.hops
    function indexOf(nodes, name) {
      for (let n = 0; n < nodes.length; n++) if (nodes[n].name === name) return n
      return -1
    }
    function bend(x1, y1, x2, y2) {
      const middle = (x1 + x2) / 2
      ctx.bezierCurveTo(middle, y1, middle, y2, x2, y2)
    }
    function layer(link) {
      return isHot(link.source, link.target) ? 2 : (link.hop ? 1 : 0)
    }
    function stroke(amount) {
      const blend = Qt.tint(theme.surface, Util.alpha(theme.foreground, amount))
      return Qt.rgba(blend.r, blend.g, blend.b, 1)
    }
    var i
    var links = flows.links.slice().sort((a, b) => layer(a) - layer(b))
    const normal = stroke(0.22)
    const subdued = hops.length > 0 ? stroke(0.15) : normal
    for (i = 0; i < links.length; i++) {
      const link = links[i]
      const y1 = rowY(indexOf(sources, link.source), sources.length)
      const y2 = rowY(indexOf(targets, link.target), targets.length)
      ctx.beginPath()
      ctx.moveTo(sourceX + 4, y1)
      if (link.hop) {
        const hy = rowY(indexOf(hops, link.hop), hops.length)
        bend(sourceX + 4, y1, hopX - 2, hy)
        ctx.moveTo(hopX + 2, hy)
        bend(hopX + 2, hy, targetX - 4, y2)
      } else {
        bend(sourceX + 4, y1, targetX - 4, y2)
      }
      ctx.lineWidth = Math.max(1.5, Math.min(12, 3.5 * Math.log(Math.max(1, link.bytes / 2e4)) / Math.LN10))
      ctx.strokeStyle = theme.css(isHot(link.source, link.target) ? theme.accent : (link.hop ? normal : subdued))
      ctx.stroke()
    }

    for (i = 0; i < sources.length; i++) {
      const sy = rowY(i, sources.length)
      ctx.fillStyle = theme.css(isHot(sources[i].name, undefined) ? theme.accent : theme.foreground)
      ctx.fillRect(sourceX, sy - 7, 4, 14)
    }

    for (i = 0; i < targets.length; i++) {
      const ty = rowY(i, targets.length)
      ctx.fillStyle = theme.css(isHot(undefined, targets[i].name) ? theme.accent : theme.foreground)
      ctx.fillRect(targetX - 4, ty - 7, 4, 14)
    }
  }
}
