import QtQuick
import QtQuick.Layouts
import qs.Commons
import "../components"
import "../Model.js" as Model

ColumnLayout {
  id: view

  required property var panel
  readonly property var service: panel.service
  readonly property Theme theme: panel.theme
  readonly property alias filterField: configFilterField
  readonly property alias list: configList
  readonly property alias exitSubSelector: exitSubPicker
  readonly property alias exitConfigSelector: exitConfigPicker
  readonly property alias exitNameField: exitForm.field
  readonly property real protocolLabelWidth: Math.ceil(Math.max(groupTypeMetrics.advanceWidth, proxyTypeMetrics.advanceWidth))
  readonly property real latencyColumnWidth: Math.max(Style.space(52),
    Math.ceil(Math.max(delayMetrics.advanceWidth, timeoutMetrics.advanceWidth)) + Style.space(12))

  property bool exitFormOpen: false
  property string exitFormOriginal: ""
  property string exitFormSub: ""
  property string exitFormConfig: ""
  property var exitFormConfigs: []
  property bool exitFormLoading: false
  property string exitFormError: ""
  property int exitFormRequest: 0

  function openExitForm(exit) {
    exitActivation.stop()
    if (!service.ready || service.busy || (!exit && service.subscriptions.length === 0)) return
    if (exitFormOpen) closeExitForm()
    panel.closeFilter()
    service.clearMessages()
    exitFormOriginal = exit ? exit.name : ""
    exitFormOpen = true
    exitNameField.text = exitFormOriginal
    loadExitConfigs(exit ? exit.subscription : service.subscriptions[0].name, exit ? exit.config : "")
    panel.focusRow("exitName")
    panel.beginEdit(exitNameField)
  }

  function closeExitForm() {
    if (exitSubPicker.picking) exitSubPicker.cancel()
    if (exitConfigPicker.picking) exitConfigPicker.cancel()
    exitFormOpen = false
    exitFormRequest++
    exitFormError = ""
    view.panel.endEdit()
  }

  function loadExitConfigs(name, selected) {
    exitFormSub = name
    exitFormConfig = selected
    exitFormConfigs = []
    exitFormError = ""
    exitFormLoading = true
    const request = ++exitFormRequest
    const call = service.loadSubscriptionConfigs(exitFormSub, function(configs, error) {
      if (view.exitFormRequest !== request) return
      view.exitFormLoading = false
      if (error) {
        view.exitFormError = Model.daemonError(error)
      }
      if (selected !== "" && !configs.some(config => config.name === selected))
        configs = [{ name: selected, label: "Unavailable" }].concat(configs)
      view.exitFormConfigs = configs
      if (selected === "" && configs.length > 0) view.exitFormConfig = configs[0].name
    })
    if (call === 0) exitFormLoading = false
  }

  function saveExitForm() {
    var name = exitNameField.text.trim()
    if (exitFormLoading || name === "" || exitFormSub === "" || exitFormConfig === "") return
    const request = exitFormRequest
    view.service.saveExit(exitFormOriginal, name, exitFormSub, exitFormConfig, function(ok) {
      if (ok && view.exitFormRequest === request) view.closeExitForm()
    })
  }

  spacing: Style.space(8)

  Timer {
    id: exitActivation
    property string exitName: ""
    interval: Application.styleHints.mouseDoubleClickInterval
    onTriggered: {
      if (view.visible && view.panel.exitsChipMode && view.service.exits.some(exit => exit.name === exitName))
        view.service.setActiveExit(exitName)
    }
  }

  TextMetrics {
    id: groupTypeMetrics
    font.family: view.theme.fontFamily
    font.pixelSize: Style.font.bodySmall
    renderType: Text.NativeRendering
    text: "Load Balance"
  }

  TextMetrics {
    id: proxyTypeMetrics
    font: groupTypeMetrics.font
    renderType: groupTypeMetrics.renderType
    text: "Shadowsocks"
  }

  TextMetrics {
    id: delayMetrics
    font: groupTypeMetrics.font
    renderType: groupTypeMetrics.renderType
    text: "00000 ms"
  }

  TextMetrics {
    id: timeoutMetrics
    font: groupTypeMetrics.font
    renderType: groupTypeMetrics.renderType
    text: "timeout"
  }

  PanelText {
    theme: view.theme
    visible: view.service.activeSubscription === "" || !view.panel.configsReady
      || (view.service.proxiesLoaded && view.panel.visibleGroups.length === 0)
    Layout.fillWidth: true
    text: view.service.activeSubscription === "" ? "Add and activate a subscription in Subs to browse its configs."
      : (!view.panel.configsReady ? "Loading configs…" : "This subscription declares no groups.")
    color: view.theme.dim
    font.pixelSize: Style.font.body
    wrapMode: Text.WordWrap
  }

  RowLayout {
    visible: view.panel.configsReady
    Layout.fillWidth: true
    spacing: Style.space(6)

    Flickable {
      id: chipScroll
      Layout.fillWidth: true
      implicitHeight: chipsRow.implicitHeight
      Layout.preferredHeight: chipsRow.implicitHeight
      contentWidth: chipsRow.implicitWidth
      contentHeight: chipsRow.implicitHeight
      flickableDirection: Flickable.HorizontalFlick
      boundsBehavior: Flickable.StopAtBounds
      clip: true
      interactive: contentWidth > width

      WheelHandler {
        enabled: chipScroll.contentWidth > chipScroll.width
        onWheel: function(event) {
          var delta = Math.abs(event.angleDelta.x) > Math.abs(event.angleDelta.y)
            ? event.angleDelta.x : event.angleDelta.y
          var maxX = Math.max(0, chipScroll.contentWidth - chipScroll.width)
          chipScroll.contentX = Math.max(0, Math.min(maxX, chipScroll.contentX - delta / 2))
          event.accepted = true
        }
      }

      Row {
        id: chipsRow
        spacing: Style.space(6)

        Repeater {
          model: view.panel.configsReady && !view.panel.exitsChipMode ? view.panel.visibleGroups : []
          GroupChip {
            required property var modelData
            required property int index
            panel: view.panel
            group: modelData
            rowIndex: index
          }
        }

        ExitChip {
          visible: view.panel.configsReady && view.panel.exitsChipMode
          panel: view.panel
          exitEntry: null
          rowIndex: 0
          onActivated: {
            exitActivation.stop()
            view.service.setActiveExit("")
          }
        }

        Repeater {
          model: view.panel.configsReady && view.panel.exitsChipMode ? view.service.exits : []
          ExitChip {
            required property var modelData
            required property int index
            panel: view.panel
            exitEntry: modelData
            rowIndex: index + 1
            onActivated: {
              exitActivation.exitName = exitName
              exitActivation.restart()
            }
            onDoubleActivated: view.openExitForm(modelData)
          }
        }

        InlineAction {
          objectName: "addExit"
          theme: view.theme
          visible: view.panel.configsReady && view.panel.exitsChipMode
          anchors.verticalCenter: parent.verticalCenter
          iconText: "+"
          foreground: view.exitFormOpen ? view.theme.accent : view.theme.dim
          hoverColor: view.theme.foreground
          enabled: view.service.ready && !view.service.busy && view.service.subscriptions.length > 0
          tooltipText: view.exitFormOpen ? "Cancel exit form" : "Add exit"
          onClicked: view.exitFormOpen ? view.closeExitForm() : view.openExitForm()
        }
      }
    }

    InlineAction {
      objectName: "showExits"
      theme: view.theme
      Layout.alignment: Qt.AlignVCenter
      iconText: "󰌷"
      foreground: view.panel.exitsChipMode || view.service.effectiveActiveExit !== ""
        ? view.theme.accent : view.theme.dim
      hoverColor: view.theme.foreground
      tooltipText: view.panel.exitsChipMode
        ? "Show groups"
        : (view.service.effectiveActiveExit !== "" ? "Exits · " + view.service.effectiveActiveExit : "Show exits")
      onClicked: {
        view.panel.exitsChipMode = !view.panel.exitsChipMode
        if (!view.panel.exitsChipMode && view.exitFormOpen) view.closeExitForm()
        chipScroll.contentX = 0
      }
    }
  }

  RowLayout {
    visible: view.panel.browsedGroupEntry !== null
    Layout.fillWidth: true
    Layout.topMargin: Style.space(4)
    spacing: Style.space(8)

    SectionLine {
      theme: view.theme
      Layout.fillWidth: true
      title: view.panel.browsedGroup.toUpperCase() + (view.panel.browsedGroupEntry ? " · " + view.panel.browsedGroupEntry.type.toUpperCase() : "")
      note: view.panel.browsedGroupEntry && !view.panel.browsedGroupEntry.selectable ? "picks its own config"
        : view.panel.visibleConfigs.length + (view.panel.browsedGroupEntry && view.panel.visibleConfigs.length !== view.panel.browsedGroupEntry.all.length
          ? " of " + view.panel.browsedGroupEntry.all.length : "") + " configs"
    }

    SmallButton {
      theme: view.theme
      visible: view.panel.browsedGroup !== view.service.primaryGroup
      text: "make primary"
      tooltipText: "The primary group's config is the current config · p"
      onClicked: view.service.setPrimaryGroup(view.panel.browsedGroup)
    }
  }

  PanelField {
      panel: view.panel
    id: configFilterField
    theme: view.theme
    visible: view.panel.filterOpen
    Layout.fillWidth: true
    foreground: view.theme.foreground
    placeholderText: "Filter configs"
    verticalPadding: Style.space(4)
    onAccepted: view.panel.endEdit()
    onActiveFocusChanged: view.panel.fieldFocusChanged(configFilterField, activeFocus)
    Keys.onEscapePressed: view.panel.closeFilter()
  }

  ScrollList {
    id: configList
    theme: view.theme
    Layout.fillWidth: true
    Layout.fillHeight: true
    Layout.maximumWidth: view.width
    spacing: Style.space(1)
    model: view.panel.configsReady ? view.panel.visibleConfigs : []

    delegate: ConfigRow {
      required property var modelData
      required property int index
      panel: view.panel
      width: configList.rowWidth
      configName: String(modelData)
      protocolLabelWidth: view.protocolLabelWidth
      latencyColumnWidth: view.latencyColumnWidth
      rowIndex: index
    }
  }

  RowLayout {
    visible: view.panel.browsedGroupEntry !== null && view.service.coreActive
    Layout.fillWidth: true
    spacing: Style.space(6)

    PanelText {
      theme: view.theme
      visible: !view.service.pingTestsRunning
      text: view.panel.testedText
      color: view.theme.dim
    }

    SmallButton {
      theme: view.theme
      visible: view.service.pingTestsRunning
      text: "cancel test"
      tooltipText: "Cancel latency test · D"
      onClicked: view.service.cancelDelayTest()
    }

    Item { Layout.fillWidth: true }

    PanelText {
      theme: view.theme
      text: "fast"
      color: view.theme.faint
    }

    Repeater {
      model: [0, 1 / 3, 2 / 3, 1]
      Rectangle {
        required property var modelData
        implicitWidth: Style.space(16)
        implicitHeight: Style.space(8)
        radius: Math.min(Style.cornerRadius, 2)
        color: view.theme.latencyFill(modelData)
      }
    }

    Rectangle {
      implicitWidth: Style.space(14)
      implicitHeight: Style.space(8)
      radius: Math.min(Style.cornerRadius, 2)
      color: view.theme.urgent
    }

    PanelText {
      theme: view.theme
      text: "slow"
      color: view.theme.faint
    }
  }
  CreationPrompt {
    id: exitForm
    objectName: "exitForm"
    panel: view.panel
    section: "exitName"
    visible: view.exitFormOpen && !exitPickerDock.visible
    field.placeholderText: "Exit name"
    onAccepted: view.saveExitForm()

    RowLayout {
      Layout.fillWidth: true
      uniformCellSizes: true
      spacing: Style.space(3)

      Selector {
        id: exitSubPicker
        objectName: "exitSubscription"
        panel: view.panel
        section: "exitSub"
        pickerHost: exitPickerDock
        placeholderText: "Filter subscriptions"
        choices: view.service.subscriptions.map(function(s) {
          return { value: s.name, label: s.name, description: s.active ? "active" : "" }
        })
        value: view.exitFormSub
        Layout.fillWidth: true
        onSelected: function(value) {
          if (value !== view.exitFormSub) view.loadExitConfigs(value, "")
        }
      }

      PanelText {
        theme: view.theme
        visible: !exitConfigPicker.visible
        Layout.fillWidth: true
        horizontalAlignment: Text.AlignHCenter
        text: view.exitFormLoading ? "Loading configs…" : "No configs"
        color: view.theme.dim
      }

      Selector {
        id: exitConfigPicker
        objectName: "exitConfig"
        visible: !view.exitFormLoading && view.exitFormConfigs.length > 0
        panel: view.panel
        section: "exitConfig"
        pickerHost: exitPickerDock
        placeholderText: "Filter configs"
        choices: view.exitFormConfigs.map(function(c) {
          return { value: c.name, label: c.name, description: c.label }
        })
        value: view.exitFormConfig
        Layout.fillWidth: true
        onSelected: function(value) { view.exitFormConfig = value }
      }
    }
  }

  ColumnLayout {
    id: exitPickerDock
    Layout.fillWidth: true
    visible: exitSubPicker.picking || exitConfigPicker.picking
  }

  PanelText {
    theme: view.theme
    readonly property string message: view.exitFormError || (view.panel.errorAt("configs") ? view.service.lastError : "")
    visible: message !== ""
    Layout.fillWidth: true
    text: "▲ " + message
    color: view.theme.urgent
    wrapMode: Text.WordWrap
  }
}
