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
  readonly property real protocolLabelWidth: Math.ceil(Math.max(groupTypeMetrics.advanceWidth, proxyTypeMetrics.advanceWidth))
  readonly property real latencyColumnWidth: Math.max(Style.space(52),
    Math.ceil(Math.max(delayMetrics.advanceWidth, timeoutMetrics.advanceWidth)) + Style.space(12))

  property bool exitFormOpen: false
  property string exitFormSub: ""
  property string exitFormConfig: ""
  property var exitFormConfigs: []
  property bool exitFormLoading: false
  property string exitFormError: ""

  function openExitForm() {
    exitFormOpen = true
    exitFormError = ""
    exitNameField.text = ""
    exitFormConfig = ""
    exitFormConfigs = []
    var firstSub = view.service.subscriptions.length > 0 ? view.service.subscriptions[0].name : ""
    selectExitSub(firstSub)
  }

  function closeExitForm() {
    if (exitSubPicker.picking) exitSubPicker.cancel()
    if (exitConfigPicker.picking) exitConfigPicker.cancel()
    exitFormOpen = false
    exitFormError = ""
    view.panel.endEdit()
  }

  function selectExitSub(name) {
    exitFormSub = name || ""
    exitFormConfig = ""
    exitFormConfigs = []
    exitFormError = ""
    if (exitFormSub === "") return
    exitFormLoading = true
    var requested = exitFormSub
    view.service.loadSubscriptionConfigs(requested, function(configs, error) {
      if (view.exitFormSub !== requested) return
      view.exitFormLoading = false
      if (error) {
        view.exitFormError = Model.daemonError(error)
        return
      }
      view.exitFormConfigs = configs
      if (configs.length > 0) view.exitFormConfig = configs[0].name
    })
  }

  function saveExitForm() {
    var name = exitNameField.text.trim()
    if (name === "" || exitFormSub === "" || exitFormConfig === "") return
    view.service.addExit(name, exitFormSub, exitFormConfig, function(ok) {
      if (ok) view.closeExitForm()
    })
  }

  spacing: Style.space(8)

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
        }

        Repeater {
          model: view.panel.configsReady && view.panel.exitsChipMode ? view.service.exits : []
          ExitChip {
            required property var modelData
            required property int index
            panel: view.panel
            exitEntry: modelData
            rowIndex: index + 1
          }
        }

        InlineAction {
          theme: view.theme
          visible: view.panel.configsReady && view.panel.exitsChipMode
          anchors.verticalCenter: parent.verticalCenter
          iconText: "+"
          foreground: view.exitFormOpen ? view.theme.accent : view.theme.dim
          hoverColor: view.theme.foreground
          enabled: view.service.ready && !view.service.busy && view.service.subscriptions.length > 0
          tooltipText: view.exitFormOpen ? "Cancel adding exit" : "Add exit"
          onClicked: view.exitFormOpen ? view.closeExitForm() : view.openExitForm()
        }
      }
    }

    InlineAction {
      theme: view.theme
      Layout.alignment: Qt.AlignVCenter
      iconText: "⇄"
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

  Rectangle {
    visible: view.panel.configsReady && view.panel.exitsChipMode && view.exitFormOpen
    Layout.fillWidth: true
    implicitHeight: exitFormColumn.implicitHeight + Style.space(16)
    radius: view.theme.cardRadius
    color: view.theme.fill
    border.width: 1
    border.color: view.theme.line

    ColumnLayout {
      id: exitFormColumn
      anchors.left: parent.left
      anchors.right: parent.right
      anchors.verticalCenter: parent.verticalCenter
      anchors.margins: Style.space(8)
      spacing: Style.space(6)

      PanelField {
        id: exitNameField
        panel: view.panel
        theme: view.theme
        Layout.fillWidth: true
        foreground: view.theme.foreground
        placeholderText: "Exit name (e.g. Work)"
        verticalPadding: Style.space(4)
        onAccepted: view.saveExitForm()
        onActiveFocusChanged: view.panel.fieldFocusChanged(exitNameField, activeFocus)
        Keys.onEscapePressed: view.closeExitForm()
      }

      RowLayout {
        Layout.fillWidth: true
        spacing: Style.space(6)

        PanelText {
          theme: view.theme
          text: "Subscription"
          color: view.theme.dim
        }

        Item { Layout.fillWidth: true }

        Selector {
          id: exitSubPicker
          panel: view.panel
          section: "exitSub"
          pickerHost: exitPickerDock
          placeholderText: "Filter subscriptions"
          choices: view.service.subscriptions.map(function(s) {
            return { value: s.name, label: s.name, description: s.active ? "active" : "" }
          })
          value: view.exitFormSub
          onSelected: function(value) { view.selectExitSub(value) }
        }
      }

      RowLayout {
        Layout.fillWidth: true
        spacing: Style.space(6)

        PanelText {
          theme: view.theme
          text: "Config"
          color: view.theme.dim
        }

        Item { Layout.fillWidth: true }

        PanelText {
          theme: view.theme
          visible: view.exitFormLoading
          text: "loading…"
          color: view.theme.faint
        }

        Selector {
          id: exitConfigPicker
          visible: !view.exitFormLoading
          panel: view.panel
          section: "exitConfig"
          pickerHost: exitPickerDock
          placeholderText: "Filter configs"
          choices: view.exitFormConfigs.map(function(c) {
            return { value: c.name, label: c.name, description: c.label }
          })
          value: view.exitFormConfig
          onSelected: function(value) { view.exitFormConfig = value }
        }
      }

      PanelText {
        theme: view.theme
        visible: view.exitFormError !== ""
        Layout.fillWidth: true
        text: "▲ " + view.exitFormError
        color: view.theme.urgent
        wrapMode: Text.WordWrap
      }

      RowLayout {
        Layout.fillWidth: true
        spacing: Style.space(6)

        SmallButton {
          theme: view.theme
          text: "save"
          primary: true
          enabled: view.service.ready && !view.service.busy
            && exitNameField.text.trim() !== ""
            && view.exitFormSub !== ""
            && view.exitFormConfig !== ""
          onClicked: view.saveExitForm()
        }

        SmallButton {
          theme: view.theme
          text: "cancel"
          onClicked: view.closeExitForm()
        }
      }
    }
  }

  ColumnLayout {
    id: exitPickerDock
    Layout.fillWidth: true
    visible: exitSubPicker.picking || exitConfigPicker.picking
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

  PanelText {
    theme: view.theme
    visible: view.panel.errorAt("configs")
    Layout.fillWidth: true
    text: "▲ " + view.service.lastError
    color: view.theme.urgent
    wrapMode: Text.WordWrap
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
}
