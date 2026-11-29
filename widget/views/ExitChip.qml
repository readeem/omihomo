import QtQuick
import qs.Commons
import qs.Ui
import "../components"

NavRow {
  id: chip

  property var exitEntry: null
  readonly property string exitName: exitEntry ? String(exitEntry.name) : ""
  readonly property string label: exitEntry ? exitName : "Direct"
  readonly property bool available: !exitEntry || exitEntry.available === true
  readonly property bool failClosed: !!exitEntry && exitEntry.failClosed === true

  section: "exit"
  current: panel.service.effectiveActiveExit === exitName
  bordered: true
  implicitWidth: chipRow.implicitWidth + Style.space(20)
  implicitHeight: chipRow.implicitHeight + Style.space(8)
  radius: Style.cornerRadius > 0 ? height / 2 : 0
  gradient: null
  color: current ? Util.alpha(available ? theme.accent : theme.urgent, hasCursor ? 0.24 : 0.16)
    : (hasCursor ? Util.alpha(theme.foreground, 0.09) : "transparent")
  borderSpec: Border.flat(current ? Util.alpha(available ? theme.accent : theme.urgent, 0.5)
    : (!available ? Util.alpha(theme.urgent, 0.45) : theme.outline), 1)
  onActivated: panel.service.setActiveExit(chip.exitName)

  Row {
    id: chipRow
    anchors.centerIn: parent
    spacing: Style.space(6)

    PanelText {
      theme: chip.theme
      anchors.verticalCenter: parent.verticalCenter
      text: chip.label
      color: !chip.available ? chip.theme.urgent
        : (chip.current || chip.hasCursor ? chip.theme.foreground : chip.theme.dim)
    }

    Rectangle {
      visible: (chip.current || !chip.available) && !removeButton.visible
      anchors.verticalCenter: parent.verticalCenter
      width: Style.space(5)
      height: width
      radius: width / 2
      color: chip.available ? chip.theme.accent : chip.theme.urgent
    }

    InlineAction {
      id: removeButton
      theme: chip.theme
      visible: chip.exitEntry !== null && (chip.hovered || hovered)
      anchors.verticalCenter: parent.verticalCenter
      iconText: "×"
      size: Style.space(16)
      foreground: chip.theme.dim
      hoverColor: chip.theme.urgent
      tooltipText: "Remove " + chip.exitName
      onClicked: chip.panel.service.removeExit(chip.exitName)
    }
  }

  PanelToolTip {
    visible: chip.hovered
    text: {
      if (!chip.exitEntry) return "No default exit · route normally"
      var base = chip.exitEntry.subscription + " · " + chip.exitEntry.config
      if (!chip.available) return base + " · " + (chip.exitEntry.error || "unavailable") + (chip.failClosed ? " (rejecting)" : "")
      return chip.current ? base + " · active exit" : base
    }
    fontFamily: chip.theme.fontFamily
  }
}
