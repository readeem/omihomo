import QtQuick
import QtQuick.Layouts
import qs.Commons

ColumnLayout {
  id: prompt

  required property var panel
  required property string section
  property alias field: valueField
  signal accepted()

  Layout.fillWidth: true
  spacing: Style.space(8)

  PanelField {
    id: valueField
    panel: prompt.panel
    theme: prompt.panel.theme
    Layout.fillWidth: true
    foreground: theme.foreground
    hasCursor: prompt.panel.at(prompt.section)
    verticalPadding: Style.space(4)
    onHoveredChanged: if (hovered) prompt.panel.focusRow(prompt.section)
    onAccepted: prompt.accepted()
    onActiveFocusChanged: prompt.panel.fieldFocusChanged(valueField, activeFocus)
    Keys.onEscapePressed: prompt.panel.handleEscape()
  }
}
