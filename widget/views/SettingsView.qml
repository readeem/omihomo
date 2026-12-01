import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import qs.Commons
import "../components"
import "../Model.js" as Model

Item {
  id: view

  required property var panel
  readonly property var service: panel.service
  readonly property Theme theme: panel.theme
  readonly property var rows: ({
    mode: modeRow, dns: dnsSelector, tun: tunRow, tunRedirect: tunRedirectRow,
    exitFailClosed: exitFailClosedRow,
    tailscale: tailscaleRow, tailnetProxy: tailnetProxyRow, uninstall: maintenanceCard,
    checkUpdates: checkRow, update: updateRow, releaseNotes: releaseNotesRow,
    core: coreControl, subscriptionUpdates: subscriptionUpdatesRow
  })

  readonly property var updater: panel.updater
  readonly property bool checked: updater.availableVersion !== ""

  readonly property alias selector: dnsSelector

  function reveal(section, index) {
    var item = rows[section]
    if (!item) return
    Qt.callLater(function() {
      var top = item.mapToItem(settingsScroll.contentItem, 0, 0).y
      var bottom = top + item.height
      var maxY = Math.max(0, settingsScroll.contentHeight - settingsScroll.height)
      if (top < settingsScroll.contentY) settingsScroll.contentY = Math.max(0, top)
      else if (bottom > settingsScroll.contentY + settingsScroll.height)
        settingsScroll.contentY = Math.min(maxY, bottom - settingsScroll.height)
    })
  }

  Flickable {
    id: settingsScroll
    anchors.top: parent.top
    anchors.left: parent.left
    anchors.right: parent.right
    anchors.bottom: pickerDock.top
    anchors.bottomMargin: pickerDock.visible ? Style.space(8) : 0
    contentWidth: width
    contentHeight: settingsColumn.implicitHeight
    onContentHeightChanged: {
      if (panel.uninstallArmed) view.reveal("uninstall")
      else if (panel.at("core")) view.reveal("core")
    }
    clip: true
    boundsBehavior: Flickable.StopAtBounds
    interactive: contentHeight > height
    ScrollBar.vertical: ScrollBar { policy: settingsScroll.interactive ? ScrollBar.AlwaysOn : ScrollBar.AsNeeded }

    ColumnLayout {
      id: settingsColumn
      width: settingsScroll.width - (settingsScroll.interactive ? Style.space(10) : 0)
      spacing: Style.space(6)

      PanelText {
        theme: view.theme
        visible: view.panel.errorAt("settings")
        Layout.fillWidth: true
        text: "▲ " + view.service.lastError
        color: view.theme.urgent
        wrapMode: Text.WordWrap
      }

      SectionLine {
        theme: view.theme
        Layout.fillWidth: true
        title: "ROUTING"
        note: "applies immediately"
      }

      Rectangle {
        Layout.fillWidth: true
        implicitHeight: routingColumn.implicitHeight + Style.space(6)
        radius: view.theme.cardRadius
        color: view.theme.fill
        border.width: 1
        border.color: view.theme.line
        ColumnLayout {
          id: routingColumn
          anchors.left: parent.left
          anchors.right: parent.right
          anchors.verticalCenter: parent.verticalCenter
          anchors.margins: Style.space(3)
          spacing: 0
          SettingRow {
            id: modeRow
            panel: view.panel
            Layout.fillWidth: true
            section: "mode"
            title: "Mode"
            keyHint: "m"
            subtitle: "global sends everything to " + (view.service.primaryGroup || "the proxy")
            modeControl: true
          }

          RowLayout {
            Layout.fillWidth: true
            Layout.margins: Style.space(8)
            spacing: Style.space(8)

            ColumnLayout {
              Layout.fillWidth: true
              spacing: Style.space(4)
              PanelText {
                theme: view.theme
                Layout.fillWidth: true
                text: "DNS destination"
                color: view.theme.foreground
                font.pixelSize: Style.font.body
                wrapMode: Text.WordWrap
              }
              PanelText {
                theme: view.theme
                Layout.fillWidth: true
                text: "public DNS over HTTPS"
                color: view.theme.faint
                wrapMode: Text.WordWrap
              }
            }

            Selector {
              id: dnsSelector
              panel: view.panel
              section: "dns"
              pickerHost: pickerDock
              placeholderText: "Filter destinations"
              choices: Model.dnsDestinations(view.service.groups, view.service.effectiveDNSDestination, view.service.exits)
              value: view.service.effectiveDNSDestination
              onSelected: function(value) { view.service.setDNSDestination(value) }
            }
          }

          SettingRow {
            id: tunRow
            panel: view.panel
            Layout.fillWidth: true
            section: "tun"
            title: "TUN"
            keyHint: "t"
            subtitle: "capture every app, not just the proxy port"
            checked: view.service.tunActive
            onActivated: view.service.toggleTun()
          }
          SettingRow {
            id: tunRedirectRow
            panel: view.panel
            Layout.fillWidth: true
            section: "tunRedirect"
            title: "TUN acceleration"
            keyHint: "A"
            subtitle: view.panel.tunRedirectBlocked ? "blocking TUN on this machine: turn it off" : "faster; turn off if TUN fails to start"
            urgentSubtitle: view.panel.tunRedirectBlocked
            checked: view.service.tunRedirectActive
            onActivated: view.service.toggleTunRedirect()
          }

          SettingRow {
            id: exitFailClosedRow
            panel: view.panel
            Layout.fillWidth: true
            section: "exitFailClosed"
            title: "Fail closed on missing exit"
            subtitle: "reject traffic instead of falling back when an exit is unavailable"
            checked: view.service.exitFailClosedActive
            onActivated: view.service.toggleExitFailClosed()
          }
        }
      }

      SectionLine {
        theme: view.theme
        visible: view.service.tailscalePresent
        Layout.fillWidth: true
        Layout.topMargin: Style.space(8)
        title: "TAILSCALE"
      }

      Rectangle {
        visible: view.service.tailscalePresent
        Layout.fillWidth: true
        implicitHeight: systemColumn.implicitHeight + Style.space(6)
        radius: view.theme.cardRadius
        color: view.theme.fill
        border.width: 1
        border.color: view.theme.line
        ColumnLayout {
          id: systemColumn
          anchors.left: parent.left
          anchors.right: parent.right
          anchors.verticalCenter: parent.verticalCenter
          anchors.margins: Style.space(3)
          spacing: 0
          SettingRow {
            id: tailscaleRow
            panel: view.panel
            Layout.fillWidth: true
            visible: view.service.tailscalePresent
            section: "tailscale"
            title: "Tailscale integration"
            keyHint: "T"
            subtitle: "keep the tailnet reachable under TUN"
            checked: view.service.tailscaleActive
            onActivated: view.service.toggleTailscale()
          }

          SettingRow {
            id: tailnetProxyRow
            panel: view.panel
            Layout.fillWidth: true
            visible: view.service.tailscalePresent
            section: "tailnetProxy"
            title: "Route tailnet through proxy"
            keyHint: "P"
            subtitle: "the proxy server must be on the tailnet"
            checked: view.service.tailnetProxyActive
            opacity: view.service.tailscaleActive ? 1 : 0.45
            onActivated: view.service.toggleTailnetProxy()
          }
        }
      }

      SectionLine {
        theme: view.theme
        Layout.fillWidth: true
        Layout.topMargin: Style.space(8)
        title: "UPDATES"
        note: "app checked every 12 hours"
      }

      Rectangle {
        Layout.fillWidth: true
        implicitHeight: updatesColumn.implicitHeight + Style.space(6)
        radius: view.theme.cardRadius
        color: view.theme.fill
        border.width: 1
        border.color: view.theme.line
        ColumnLayout {
          id: updatesColumn
          anchors.left: parent.left
          anchors.right: parent.right
          anchors.verticalCenter: parent.verticalCenter
          anchors.margins: Style.space(3)
          spacing: 0
          SettingRow {
            id: subscriptionUpdatesRow
            panel: view.panel
            Layout.fillWidth: true
            section: "subscriptionUpdates"
            title: "Automatic subscription updates"
            subtitle: "refresh subscriptions while the proxy is on"
            checked: view.service.subscriptionUpdatesActive
            onActivated: view.service.toggleSubscriptionUpdates()
          }
          SettingRow {
            id: checkRow
            panel: view.panel
            Layout.fillWidth: true
            section: "checkUpdates"
            title: "Check for updates"
            keyHint: "u"
            subtitle: view.updater.error !== "" ? "▲ " + view.updater.error
              : (view.checked ? (view.updater.installedVersion !== "" ? "core " + Model.releaseLabel(view.updater.installedVersion) : "core not installed")
                + (view.updater.pluginVersion !== view.updater.availableVersion.split("-")[0]
                  ? " · widget " + view.updater.pluginVersion : "") + " · latest " + Model.releaseLabel(view.updater.availableVersion)
                : (view.updater.checking ? "asking GitHub for the latest release" : "not checked yet"))
            urgentSubtitle: view.updater.error !== ""
            tag: view.updater.checking ? "checking…"
              : (view.checked && !view.updater.updateAvailable && view.updater.installedVersion !== ""
                && view.updater.error === "" ? "up to date" : "check")
            onActivated: view.panel.checkUpdates()
          }

          SettingRow {
            id: updateRow
            panel: view.panel
            Layout.fillWidth: true
            visible: view.updater.updateAvailable
            section: "update"
            title: "Update to " + Model.releaseLabel(view.updater.availableVersion)
            keyHint: "U"
            subtitle: "widget and core, in a terminal"
            tag: "update…"
            tagTint: view.theme.accent
            tagFilled: true
            onActivated: view.panel.updateOmixoro()
          }

          SettingRow {
            id: releaseNotesRow
            panel: view.panel
            Layout.fillWidth: true
            visible: view.updater.releaseUrl !== ""
            section: "releaseNotes"
            title: "Release notes"
            subtitle: "what changed in " + view.updater.availableVersion.split("-")[0] + ", on GitHub"
            tag: "↗"
            tagIcon: true
            onActivated: view.panel.openReleaseNotes()
          }
        }
      }

      SectionLine {
        theme: view.theme
        Layout.fillWidth: true
        Layout.topMargin: Style.space(8)
        title: "MAINTENANCE"
      }

      Rectangle {
        id: maintenanceCard
        Layout.fillWidth: true
        implicitHeight: maintenanceColumn.implicitHeight + Style.space(22)
        radius: view.theme.cardRadius
        color: view.theme.fill
        border.width: 1
        border.color: view.theme.line
        ColumnLayout {
          id: maintenanceColumn
          anchors.left: parent.left
          anchors.right: parent.right
          anchors.verticalCenter: parent.verticalCenter
          anchors.rightMargin: Style.space(8)
          spacing: Style.space(6)
          PanelText {
            theme: view.theme
            Layout.fillWidth: true
            Layout.leftMargin: Style.space(8)
            text: "core " + Model.stateLabel(view.service.coreState).toLowerCase()
              + (view.service.daemonVersion !== "" ? " · " + view.service.daemonVersion : "")
              + " · starts at boot"
            color: view.theme.dim
            wrapMode: Text.WordWrap
          }

          RowLayout {
            Layout.fillWidth: true
            Layout.leftMargin: Style.space(8)
            spacing: Style.space(6)

            SmallButton {
              theme: view.theme
              text: view.panel.uninstallArmed ? "confirm uninstall" : "uninstall…"
              danger: true
              hasCursor: view.panel.at("uninstall")
              onHovered: function(on) { if (on) view.panel.focusRow("uninstall") }
              onClicked: view.panel.uninstallCore()
            }

            SmallButton {
              theme: view.theme
              visible: view.panel.uninstallArmed
              text: "cancel"
              onClicked: view.panel.uninstallArmed = false
            }
          }

          PanelText {
            theme: view.theme
            visible: view.panel.uninstallArmed
            Layout.fillWidth: true
            Layout.leftMargin: Style.space(8)
            text: "Removes the omixoro package and stops the service. Subscriptions and settings stay in /var/lib/omixoro."
            color: view.theme.dim
            wrapMode: Text.WordWrap
          }
        }
      }
      SectionLine {
        theme: view.theme
        visible: coreControl.visible
        Layout.fillWidth: true
        Layout.topMargin: Style.space(8)
        title: "TRANSPORT"
      }

      ColumnLayout {
        id: coreControl
        visible: view.service.coreChoices.length > 1
        Layout.fillWidth: true
        spacing: Style.space(6)

        Rectangle {
          id: coreTrack
          readonly property real inset: Style.space(3)
          Layout.fillWidth: true
          implicitHeight: coreSegments.implicitHeight + 2 * inset
          radius: view.theme.controlRadius + inset
          color: view.theme.fill
          border.width: 1
          border.color: view.theme.line

          RowLayout {
            id: coreSegments
            anchors.fill: parent
            anchors.margins: coreTrack.inset
            spacing: coreTrack.inset
            uniformCellSizes: true

            Repeater {
              model: view.service.coreChoices

              SmallButton {
                required property string modelData
                required property int index
                theme: view.theme
                Layout.fillWidth: true
                text: modelData
                primary: view.service.coreName === modelData
                ghost: true
                enabled: view.service.ready && !view.service.busy
                hasCursor: view.panel.at("core", index)
                onHovered: function(on) { if (on) view.panel.focusRow("core", index) }
                onClicked: view.service.setCore(modelData)
              }
            }
          }
        }

        PanelText {
          theme: view.theme
          Layout.fillWidth: true
          text: view.service.pendingCore !== "" ? view.service.actionStatus
            : (view.panel.errorAt("core-select") ? view.service.lastError : "")
          color: view.panel.errorAt("core-select") ? view.theme.urgent : view.theme.dim
          visible: text !== ""
          wrapMode: Text.Wrap
        }
      }
    }
  }

  ColumnLayout {
    id: pickerDock
    anchors.left: parent.left
    anchors.right: parent.right
    anchors.bottom: parent.bottom
    visible: dnsSelector.picking
    height: visible ? implicitHeight : 0
  }
}
