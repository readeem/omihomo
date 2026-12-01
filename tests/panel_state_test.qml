import QtQuick
import QtTest
import Quickshell
import qs.Commons
import qs.Ui
import "omixoro/widget" as Omixoro
import "omixoro/widget/components" as Components
import "omixoro/widget/Model.js" as Model

ShellRoot {
  id: testRoot

  function key(name, modifiers) { events.keyClick(name, modifiers || 0, -1) }
  function parkPointer() { events.mouseMove(panel, 0, 0, -1, Qt.NoButton, Qt.NoModifier) }
  function type(text) {
    for (var i = 0; i < text.length; i++) events.keyClickChar(text[i], 0, -1)
  }

  function checkNameFits(item) {
    if (item.truncated !== undefined && item.visible && item.text !== "")
      t.check(item.truncated, false, "fitting names retain all text: " + item.text)
    for (var i = 0; i < item.children.length; i++) checkNameFits(item.children[i])
  }

  function checkEmojiRuns(item) {
    if (item.textFormat !== undefined) {
      var parts = Model.nameParts(item.text)
      if (parts.some(function(part) { return part.emoji }))
        t.check(parts.length === 1 && parts[0].emoji, true, "emoji are isolated from destination text: " + item.text)
    }
    for (var i = 0; i < item.children.length; i++) checkEmojiRuns(item.children[i])
  }

  property string categoryId: ""

  function findRuleRow(item, index) {
    if (item.visible && item.section === "rule" && item.rule && item.rule.index === index) return item
    for (var i = 0; i < item.children.length; i++) {
      var found = findRuleRow(item.children[i], index)
      if (found) return found
    }
    return null
  }

  function ruleValueX(row) {
    function find(item) {
      if (item.text === row.rule.value) return item
      for (var i = 0; i < item.children.length; i++) {
        var found = find(item.children[i])
        if (found) return found
      }
      return null
    }
    var value = find(row)
    return value ? value.mapToItem(row, 0, 0).x : -1
  }

  function clickObject(name) {
    var item = findObject(panel, name)
    if (!item) return false
    events.mouseClick(item, item.width / 2, item.height / 2, Qt.LeftButton, 0, -1)
    return true
  }

  function findButton(item, text) {
    if (!item.visible) return null
    if (item.text === text && typeof item.clicked === "function") return item
    for (var i = 0; i < item.children.length; i++) {
      var found = findButton(item.children[i], text)
      if (found) return found
    }
    return null
  }

  function clickButton(text) {
    var button = findButton(panel, text)
    if (!button) return false
    events.mouseClick(button, button.width / 2, button.height / 2, Qt.LeftButton, 0, -1)
    return true
  }

  function findObject(item, name) {
    if (item.visible && item.objectName === name) return item
    for (var i = 0; i < item.children.length; i++) {
      var found = findObject(item.children[i], name)
      if (found) return found
    }
    return null
  }

  function visibleText(item, text) {
    if (!item.visible) return null
    if (item.textFormat !== undefined && item.text === text) return item
    for (var i = 0; i < item.children.length; i++) {
      var found = visibleText(item.children[i], text)
      if (found) return found
    }
    return null
  }

  property real savedScroll: 0
  property string savedConnection: ""
  property int openBeforeClear: 0
  property int savedFontSize: 0
  property bool savedSpacingScaleWithFont: true
  readonly property Item popup: Array.prototype.find.call(panel.children, function(item) {
    return item.contentHeight !== undefined
  }) || null
  property bool narrowConfigs: false

  Binding { target: testRoot.popup; property: "width"; value: 350; when: testRoot.narrowConfigs }

  function settingsScroll(item) {
    if (item.visible && item.contentY !== undefined && item.flickableDirection !== undefined && item.model === undefined)
      return item
    for (var i = 0; i < item.children.length; i++) {
      var scroll = settingsScroll(item.children[i])
      if (scroll) return scroll
    }
    return null
  }

  function clickHint(label) {
    function find(item) {
      if (item.keys !== undefined && item.label === label && item.visible) return item
      for (var i = 0; i < item.children.length; i++) {
        var match = find(item.children[i])
        if (match) return match
      }
      return null
    }
    var hint = find(panel)
    if (!hint) return false
    events.mouseClick(hint, hint.width / 2, hint.height / 2, Qt.LeftButton, 0, -1)
    return true
  }

  PluginBarApi { id: bar; pluginId: "dev.readeem.omixoro" }

  FloatingWindow {
    implicitWidth: 422
    implicitHeight: 722
    Omixoro.Panel {
      id: panel
      width: 420
      height: 720
      bar: bar
      Component.onCompleted: {
        service.cliPath = Quickshell.env("OMIXORO_TEST_CLI")
        open()
      }
    }
    Column {
      id: nameFixtures
      x: -1000
      Repeater {
        model: ["DIRECT", "🇺🇸 Example 🦅LA", "🇯🇵Node🚀→ X", "👨‍💻 Dev👍🏽X"]
        Components.NameText {
          required property string modelData
          theme: panel.theme
          text: modelData
          width: implicitWidth
        }
      }
    }
    Column {
      id: destinationFixtures
      x: -1000
      Components.Selector {
        panel: panel
        section: "ruleTarget"
        choices: [{ value: "destination", label: "🇺🇸 Example 🦅LA" }]
        value: "destination"
        pickerHost: destinationFixtures
      }
      Components.NameButton {
        theme: panel.theme
        label: "🇯🇵Node🚀→ X ▾"
      }
      Components.FlowDiagram {
        theme: panel.theme
        width: 420
        height: 80
        flows: ({ sources: [{ name: "browser", bytes: 1000 }],
          hops: [{ name: "Proxy", bytes: 1000 }],
          targets: [{ name: "🇯🇵Node🚀→ X", bytes: 1000 }],
          links: [{ source: "browser", hop: "Proxy", target: "🇯🇵Node🚀→ X", bytes: 1000 }] })
      }
    }
    TestEvent { id: events }
  }

  StateTest {
    id: t
    name: "PANEL"
    steps: [
      { name: "panel ready", until: function() { return panel.service.proxiesLoaded && panel.service.rules.length === 4
          && !panel.service.traceTesting && panel.service.egressIpv6 !== "" }, then: function() {
          t.check(panel.egressText, "203.0.113.47", "dual-stack egress keeps IPv4 in the row")
          t.check(panel.egressTooltip.split("\n")[0], "IPv6 2001:db8:1234:abcd:5678:ef01:2345:6789",
            "hover includes the complete IPv6 address")
          testRoot.checkNameFits(nameFixtures)
          testRoot.checkNameFits(destinationFixtures)
          testRoot.checkEmojiRuns(destinationFixtures)
        } },
      { then: function() { panel.openView("conns") } },
      { name: "flow highlighting", until: function() {
          return testRoot.visibleText(panel, "marketplace.visualstudio.com:443")
            && testRoot.visibleText(panel, "example.net:443")
            && testRoot.visibleText(panel, "ads.example:443")
            && testRoot.visibleText(panel, "other")
        }, then: function() {
          var list = testRoot.findObject(panel, "connectionList")
          var stacks = panel.service.connectionStacks
          var viaExit = list.itemAtIndex(stacks.findIndex(stack => stack.host === "marketplace.visualstudio.com:443"))
          var ordinary = list.itemAtIndex(stacks.findIndex(stack => stack.host === "example.net:443"))
          t.check(viaExit.opacity, 1, "open connections routed through an exit keep their usual brightness")
          t.check(ordinary.opacity < viaExit.opacity, true, "other open connections are darker")
          for (const [host, label] of [["marketplace.visualstudio.com:443", "other"],
              ["example.net:443", "unknown"], ["ads.example:443", "REJECT"]]) {
            var rowText = testRoot.visibleText(panel, host)
            events.mouseMove(rowText, rowText.width / 2, rowText.height / 2, -1, Qt.NoButton, Qt.NoModifier)
            var group = testRoot.visibleText(panel, label)
            t.check(group && group.color.toString(), panel.theme.accent.toString(), "hover highlights " + label)
          }
          var zero = testRoot.visibleText(panel, "pending.example:443")
          events.mouseMove(zero, zero.width / 2, zero.height / 2, -1, Qt.NoButton, Qt.NoModifier)
          t.check(testRoot.visibleText(panel, "other").color.toString(), panel.theme.foreground.toString(),
            "a pending connection does not highlight unrelated traffic")
          testRoot.parkPointer()
          panel.openView("configs")
        } },
      { name: "config types", then: function() {
          var labels = ["URL Test", "REALITY", "XHTTP", "WebSocket", "gRPC", "Hysteria2", "Trojan", "Shadowsocks", "Direct"]
          var positions = labels.map(function(label) {
            var item = testRoot.visibleText(panel, label)
            t.check(item !== null, true, "Configs shows " + label)
            return item ? item.mapToItem(panel, 0, 0).x : NaN
          })
          t.check(positions.every(function(x) { return x === positions[0] }), true,
            "config types share a column")
          testRoot.type("/")
        } },
      { until: function() { return panel.editing !== null }, then: function() {
          testRoot.type("Singapore")
          testRoot.savedFontSize = Style.fontBaseSize
          testRoot.savedSpacingScaleWithFont = Style.spacingScaleWithFont
          Style.spacingScaleWithFont = false
          Style.fontBaseSize = 16
        } },
      { name: "config types with larger font", until: function() { return panel.visibleConfigs.length === 1 }, then: function() {
          var label = testRoot.visibleText(panel, "Shadowsocks")
          t.check(label !== null, true, "the filtered config still shows its protocol")
          t.check(label && !label.truncated, true, "protocol names fit when the font scales independently")
          testRoot.narrowConfigs = true
          Style.spacingScaleWithFont = true
          Style.fontBaseSize = 20
        } },
      { name: "narrow configs with larger font", then: function() {
          var name = testRoot.visibleText(panel, "Singapore 03")
          var action = testRoot.visibleText(panel, "󰓅")
          t.check(testRoot.visibleText(panel, "Shadowsocks"), null, "an unreadable protocol pill is hidden")
          t.check(name && name.width > 0, true, "a narrow config row still shows its name")
          t.check(action && action.parent.mapToItem(testRoot.popup, action.parent.width, 0).x <= testRoot.popup.width,
            true, "a narrow config row keeps its latency button on screen")
          testRoot.narrowConfigs = false
          Style.fontBaseSize = testRoot.savedFontSize
          Style.spacingScaleWithFont = testRoot.savedSpacingScaleWithFont
        } },
      { then: function() { testRoot.key(Qt.Key_Escape) } },
      { name: "open the exit form", until: function() {
          return panel.editing === null && panel.service.subscriptions.length > 0
        }, then: function() {
          testRoot.findObject(panel, "showExits").clicked()
          testRoot.findObject(panel, "addExit").clicked()
        } },
      { name: "exit form selectors", until: function() {
          return testRoot.findObject(panel, "exitConfig") !== null
        }, then: function() {
          var form = testRoot.findObject(panel, "exitForm")
          var sub = testRoot.findObject(panel, "exitSubscription")
          var config = testRoot.findObject(panel, "exitConfig")
          var gap = config.x - sub.x - sub.width
          t.check(Math.abs(sub.width - config.width) <= 1, true, "both selectors share the available width equally")
          t.check(sub.x === 0 && Math.abs(config.x + config.width - form.width) <= 1 && gap <= Style.space(4),
            true, "selectors reach both edges with a small gap")
          panel.focusRow("exitSub")
          panel.activateCursor()
        } },
      { name: "exit subscription picker", then: function() {
          t.check(panel.activeSelector && panel.activeSelector.section, "exitSub", "subscription picker is active")
          t.check(testRoot.findObject(panel, "exitForm"), null, "the subscription picker replaces the form")
          testRoot.key(Qt.Key_Escape)
        } },
      { name: "exit config picker", then: function() {
          t.check(testRoot.findObject(panel, "exitForm") !== null, true, "Escape restores the form")
          panel.focusRow("exitConfig")
          panel.activateCursor()
          t.check(panel.activeSelector && panel.activeSelector.section, "exitConfig", "config picker is active")
          t.check(testRoot.findObject(panel, "exitForm"), null, "the config picker replaces the form")
          var labels = panel.activeSelector ? panel.activeSelector.filtered.map(choice => choice.description) : []
          t.check(["REALITY", "WebSocket", "XHTTP"].every(label => labels.includes(label)), true,
            "config choices retain the same transport labels as Configs")
          panel.activeSelector.pick(1)
          panel.focusRow("exitName")
          panel.activateCursor()
        } },
      { name: "create an exit to edit", until: function() {
          return panel.editing && panel.editing.activeFocus
        }, then: function() {
          testRoot.type("Work exit")
          testRoot.key(Qt.Key_Return)
        } },
      { name: "double-click the inactive exit", until: function() {
          return !panel.service.busy && testRoot.visibleText(panel, "Work exit")
        }, then: function() {
          var pillText = testRoot.visibleText(panel, "Work exit")
          t.check(events.mouseDoubleClickSequence(pillText, pillText.width / 2, pillText.height / 2,
            Qt.LeftButton, Qt.NoModifier, -1), true, "double-click reaches the exit pill")
        } },
      { name: "the edit form pre-fills the saved exit", until: function() {
          return panel.editing && panel.editing.activeFocus && testRoot.findObject(panel, "exitConfig")
        }, then: function() {
          var saved = panel.service.exits.find(exit => exit.name === "Work exit")
          var config = testRoot.findObject(panel, "exitConfig")
          t.check(panel.service.effectiveActiveExit, "", "editing an exit does not activate it")
          t.check(panel.editing.text, saved.name, "the form keeps the original name")
          t.check(testRoot.findObject(panel, "exitSubscription").value, saved.subscription, "the form keeps the saved subscription")
          t.check(config.value, saved.config, "the form keeps the saved config")
          t.check(config.value !== config.choices[0].value, true, "the form preserves a config other than the first")
          testRoot.key(Qt.Key_A, Qt.ControlModifier)
          testRoot.type("Office exit")
          t.check(panel.editing.text, "Office exit", "the edit form accepts a new name")
          panel.focusRow("exitConfig")
          panel.activateCursor()
          panel.activeSelector.pick(0)
          panel.focusRow("exitName")
          panel.activateCursor()
        } },
      { name: "save the edited exit", until: function() {
          return !panel.activeSelector && panel.editing && panel.editing.activeFocus
        }, then: function() {
          testRoot.key(Qt.Key_Return)
        } },
      { name: "a single click still activates the edited exit", until: function() {
          return !panel.service.busy && (testRoot.visibleText(panel, "Office exit") || panel.service.lastError !== "")
        }, then: function() {
          t.check(panel.service.lastError, "", "saving the edited exit succeeds")
          t.check(panel.service.exits.length, 1, "the edit replaces the original exit")
          t.check(panel.service.effectiveActiveExit, "", "saving an inactive exit leaves the active route alone")
          var pillText = testRoot.visibleText(panel, "Office exit")
          if (pillText) events.mouseClick(pillText, pillText.width / 2, pillText.height / 2, Qt.LeftButton, Qt.NoModifier, -1)
        } },
      { name: "single-click activation finishes", until: function() {
          return panel.service.activeExit === "Office exit" && !panel.service.busy
        }, then: function() {
          panel.service.removeExit("Office exit")
        } },
      { until: function() { return panel.service.exits.length === 0 && !panel.service.busy }, then: function() {
          testRoot.parkPointer()
          panel.openView("rules")
        } },
      { then: function() {
          panel.focusRow("ruleTest")
          panel.activateCursor()
        } },
      { until: function() { return panel.editing && panel.editing.activeFocus }, then: function() { testRoot.type("unmatched.example") } },
      { then: function() {
          t.check(panel.ruleTest.unknown > 0, true, "the query passes rules needing runtime context")
          var result = testRoot.findObject(panel, "ruleTestResult")
          t.check(result.text, "→ " + panel.ruleHitTarget, "the tester shows only the destination hit")
          testRoot.key(Qt.Key_Escape)
        } },
      { then: function() {
          t.check(testRoot.findObject(panel, "ruleForm"), null, "the rule form starts hidden")
          t.check(panel.navRows.some(function(r) { return r.s === "ruleValue" }), false, "hidden rule fields are excluded from navigation")
          t.check(testRoot.clickObject("newRule"), true, "the plus button opens a new rule")
        } },
      { until: function() { return panel.editing !== null }, then: function() {
          testRoot.type("discard.example")
          t.check(testRoot.clickObject("newRule"), true, "the plus button can cancel a new rule")
        } },
      { then: function() {
          t.check(panel.ruleFormOpen, false, "pressing plus again hides the rule form")
          t.check(panel.ruleFormValue, "", "pressing plus again discards the draft")
          t.check(panel.view, "rules", "pressing plus again stays on the rules tab")
          testRoot.clickObject("newRule")
        } },
      { name: "new rule focused", until: function() { return panel.editing !== null }, then: function() {
          t.check(panel.ruleFormOpen, true, "creating a rule reveals the form")
          t.check(panel.hintsFor("rules")[0].label, "save", "the footer offers save while editing")
          t.check(panel.hintsFor("rules")[1].label, "cancel", "the footer offers cancel while editing")
          testRoot.type("discard.example")
          testRoot.key(Qt.Key_Escape)
        } },
      { then: function() {
          t.check(panel.ruleFormValue, "", "Escape discards the draft")
          t.check(panel.ruleFormOpen, false, "Escape hides the rule form")
          t.check(panel.view, "rules", "Escape stays on the rules tab")
          testRoot.type("n")
        } },
      { until: function() { return panel.editing !== null }, then: function() {
          testRoot.type("tab.example")
          testRoot.key(Qt.Key_Tab)
        } },
      { then: function() {
          t.check(panel.view, "conns", "Tab switches views while typing")
          t.check(panel.ruleFormValue, "", "switching views discards the draft")
          t.check(panel.ruleFormOpen, false, "switching views hides the rule form")
          testRoot.type("3")
        } },
      { then: function() { testRoot.type("n") } },
      { until: function() { return panel.editing !== null }, then: function() {
          testRoot.type("cancel.example")
          t.check(testRoot.clickHint("cancel"), true, "the footer cancel button is clickable")
        } },
      { then: function() {
          t.check(panel.ruleFormValue, "", "the footer cancels the draft")
          testRoot.key(Qt.Key_Tab)
          testRoot.key(Qt.Key_Backtab)
        } },
      { then: function() { panel.focusRow("rule", 0); testRoot.key(Qt.Key_Return) } },
      { name: "owner rule focused", until: function() { return panel.editingRule === 1 && panel.editing !== null }, then: function() {
          t.check(panel.ruleFormOpen, true, "editing reveals the rule form")
          t.check(panel.ruleFormValue, "github.com", "editing starts from the saved value")
          testRoot.key(Qt.Key_A, Qt.ControlModifier)
          testRoot.type("saved.example")
          testRoot.key(Qt.Key_Return)
        } },
      { name: "saved rule", until: function() { return !panel.service.ruleSaving && panel.service.rules[0].value === "saved.example" }, then: function() {
          t.check(panel.editingRule, 0, "Enter finishes editing")
          t.check(panel.ruleFormOpen, false, "saving hides the rule form")
          t.check(panel.service.rules.length, 4, "saving replaces the rule")
          testRoot.type("M")
        } },
      { then: function() { testRoot.key(Qt.Key_Down); testRoot.key(Qt.Key_Down); testRoot.key(Qt.Key_Return) } },
      { name: "DNS picker", until: function() { return panel.activeSelector !== null && panel.activeSelector.field.activeFocus }, then: function() {
          t.check(panel.activeSelector.value, "", "DNS starts with the confirmed default")
          t.check(panel.activeSelector.choices.some(function(c) { return c.value === "REJECT" }), false,
            "DNS excludes rule-only destinations")
          t.check(panel.hintsFor("settings")[0].label, "pick", "the footer offers selection in the picker")
          var scroll = testRoot.settingsScroll(panel)
          t.check(scroll !== null, true, "the settings page has a scrollable body")
          if (scroll) {
            var field = panel.activeSelector.field
            var top = field.mapToItem(panel, 0, 0).y
            var oldScroll = scroll.contentY
            scroll.contentY = Math.min(scroll.contentHeight - scroll.height, oldScroll + 60)
            t.check(scroll.contentY > oldScroll, true, "settings content scrolls while choosing DNS")
            t.check(field.mapToItem(panel, 0, 0).y, top, "the DNS picker stays pinned while settings scroll")
          }
          testRoot.type("Proxy")
          testRoot.key(Qt.Key_Return)
          t.check(panel.service.effectiveDNSDestination, "Proxy", "DNS selection displays immediately")
        } },
      { name: "DNS saved", until: function() { return !panel.service.busy && panel.service.dnsDestination === "Proxy" }, then: function() {
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return panel.activeSelector !== null && panel.activeSelector.field.activeFocus }, then: function() {
          t.check(panel.activeSelector.label, "Proxy", "reopening shows the saved DNS destination")
          testRoot.type("Streaming")
          testRoot.key(Qt.Key_Escape)
          t.check(panel.service.effectiveDNSDestination, "Proxy", "Escape leaves DNS unchanged")
          testRoot.type("3")
        } },
      { then: function() { testRoot.type("n") } },
      { until: function() { return panel.ruleFormOpen && panel.editing !== null }, then: function() {
          panel.focusRow("ruleTarget")
          panel.activateCursor()
        } },
      { name: "rule picker", until: function() { return panel.activeSelector !== null && panel.activeSelector.field.activeFocus }, then: function() {
          t.check(panel.activeSelector.choices.some(function(c) { return c.value === "REJECT" }), true,
            "rules include their built-in destinations")
          testRoot.type("Streaming")
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return panel.activeSelector === null && panel.editing !== null }, then: function() {
          t.check(panel.ruleTarget, "Streaming", "filtered selection changes the rule target")
          testRoot.key(Qt.Key_Escape)
        } },
      { then: function() { testRoot.type("n") } },
      { until: function() { return panel.ruleFormOpen && panel.editing !== null }, then: function() {
          panel.focusRow("ruleType")
          panel.activateCursor()
        } },
      { name: "rule type picker", until: function() { return panel.activeSelector !== null && panel.activeSelector.field.activeFocus }, then: function() {
          t.check(panel.activeSelector.section, "ruleType", "rule types open through the shared picker")
          t.check(panel.hintsFor("rules")[0].label, "pick", "rule types use the same selection hints")
          testRoot.type("GEOSITE")
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return panel.activeSelector === null && panel.editing !== null }, then: function() {
          t.check(panel.ruleType, "GEOSITE", "filtering and choosing changes the rule type")
          t.check(panel.service.rules.length, 4, "choosing a type does not save the rule")
          testRoot.key(Qt.Key_Backtab)
        } },
      { then: function() {
          t.check(panel.view, "subs", "Shift+Tab switches back while editing")
          t.check(panel.ruleFormValue, "", "switching back also discards the draft")
          testRoot.type("3")
        } },
      { then: function() { testRoot.type("n") } },
      { until: function() { return panel.editing !== null }, then: function() {
          testRoot.type("discard-category.example")
          panel.focusRow("ruleCategory")
          panel.activateCursor()
        } },
      { until: function() { return panel.activeSelector !== null && panel.activeSelector.field.activeFocus }, then: function() {
          testRoot.type("Discarded")
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return panel.activeSelector === null && panel.editing !== null }, then: function() {
          t.check(panel.newRuleCategory, "Discarded", "a new category stays in the rule draft")
          t.check(panel.service.ruleDocument.length, 4, "selecting a new category does not persist an empty category")
          testRoot.key(Qt.Key_Escape)
        } },
      { then: function() {
          t.check(panel.newRuleCategory, "", "cancel discards the draft category")
          testRoot.type("n")
        } },
      { until: function() { return panel.editing !== null }, then: function() {
          testRoot.type("categorized.example")
          panel.focusRow("ruleCategory")
          panel.activateCursor()
        } },
      { name: "category selector", until: function() { return panel.activeSelector !== null && panel.activeSelector.field.activeFocus }, then: function() {
          t.check(panel.activeSelector.section, "ruleCategory", "categories use the shared selector")
          testRoot.type("tttttttooooppppAAAA")
          var field = panel.activeSelector.field
          t.check(field.height >= field.contentHeight + field.topPadding + field.bottomPadding, true,
            "category search fits its text: height=" + field.height + ", content=" + field.contentHeight + ", padding=" + (field.topPadding + field.bottomPadding))
          testRoot.key(Qt.Key_A, Qt.ControlModifier)
          testRoot.type("Work")
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return panel.activeSelector === null && panel.editing !== null }, then: function() {
          t.check(panel.newRuleCategory, "Work", "Enter chooses the category creation option")
          t.check(panel.service.ruleDocument.length, 4, "the category is saved together with its first rule")
          t.check(testRoot.clickObject("ruleEnabled"), true, "the individual rule toggle is clickable")
        } },
      { then: function() { testRoot.key(Qt.Key_Return) } },
      { name: "disabled categorized rule saved", until: function() { return !panel.service.ruleSaving && panel.service.rules.length === 5 }, then: function() {
          var rule = panel.service.rules[4]
          testRoot.categoryId = rule.category
          t.check(panel.categoryChoices[1].label, "Work", "saving creates the named category")
          t.check(panel.expandedCategories[testRoot.categoryId] === true, false, "new categories start collapsed")
          t.check(rule.category, testRoot.categoryId, "the saved rule belongs to the category")
          t.check(rule.disabled, true, "the individual toggle is persisted")
          t.check(rule.inactive, true, "a disabled rule cannot match traffic")
          panel.focusRow("toggleCategories")
          testRoot.key(Qt.Key_Return)
        } },
      { then: function() {
          t.check(panel.ruleEntries.some(function(e) { return e.kind === "own" && e.rule.index === 5 }), true, "expand all reveals categorized rules")
          panel.newRule()
        } },
      { until: function() { return panel.ruleFormOpen && panel.editing !== null }, then: function() {
          testRoot.type("Discord")
          panel.ruleTypeIndex = Model.RULE_TYPES.indexOf("PROCESS-NAME")
          t.check(panel.ruleCategory, "", "new rules default to no category after a categorized rule")
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return !panel.service.ruleSaving && panel.service.rules.length === 6 }, then: function() {
          t.check(panel.service.rules[5].category, "", "Discord is saved outside the preceding category")
          t.check(panel.service.ruleDocument[4].category.rules.length, 1, "Discord does not join the preceding category")
        } },
      { then: function() {
          var categorized = testRoot.findRuleRow(panel, 5)
          var standalone = testRoot.findRuleRow(panel, 6)
          t.check(categorized !== null && standalone !== null, true, "both rule rows are rendered")
          if (categorized && standalone)
            t.check(testRoot.ruleValueX(categorized) > testRoot.ruleValueX(standalone), true, "category contents are indented relative to standalone rules")
          panel.expandCategory(testRoot.categoryId)
        } },
      { then: function() {
          t.check(panel.ruleEntries.some(function(e) { return e.kind === "own" && e.rule.index === 5 }), false, "collapsing hides the categorized rule")
          t.check(panel.ruleEntries.some(function(e) { return e.kind === "own" && e.rule.index === 6 }), true, "collapsing keeps Discord visible outside the category")
          panel.service.removeRule(6)
        } },
      { until: function() { return !panel.service.ruleSaving && panel.service.rules.length === 5 }, then: function() {
          panel.expandCategory(testRoot.categoryId)
          panel.focusRow("rule", 4)
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return panel.editingRule === 5 && panel.editing !== null }, then: function() {
          t.check(panel.ruleEnabled, false, "reopening preserves the individual toggle")
          t.check(testRoot.clickObject("ruleEnabled"), true, "the rule can be enabled again")
        } },
      { then: function() { testRoot.key(Qt.Key_Return) } },
      { until: function() { return !panel.service.ruleSaving && !panel.service.rules[4].inactive }, then: function() {
          var category = panel.ruleCategories.find(function(c) { return c.id === testRoot.categoryId })
          panel.toggleCategory(category)
        } },
      { until: function() { return !panel.service.ruleSaving && panel.service.rules[4].inactive }, then: function() {
          t.check(panel.service.rules[4].disabled, false, "disabling a category preserves the rule's own toggle")
          panel.focusRow("toggleCategories")
          testRoot.key(Qt.Key_Return)
        } },
      { then: function() {
          t.check(panel.ruleEntries.some(function(e) { return e.kind === "own" && e.rule.index === 5 }), false, "collapse all hides category contents")
          var category = panel.ruleCategories.find(function(c) { return c.id === "subscription" })
          t.check(category.own, false, "the subscription category is read-only")
          panel.toggleCategory(category)
        } },
      { until: function() { return !panel.service.ruleSaving && panel.service.ruleState.subscriptionDisabled }, then: function() {
          t.check(panel.service.subscriptionRules.every(function(r) { return r.inactive }), true, "the read-only subscription category can be disabled")
          t.check(testRoot.clickObject("categoryTarget-" + testRoot.categoryId), true, "the category target action is clickable")
        } },
      { name: "bulk destination picker", until: function() { return panel.activeSelector !== null && panel.activeSelector.field.activeFocus }, then: function() {
          t.check(panel.activeSelector.section, "categoryTarget", "bulk targeting uses the shared bottom picker")
          testRoot.type("REJECT")
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return !panel.service.ruleSaving && panel.service.rules[4].target === "REJECT" }, then: function() {
          t.check(panel.service.rules[4].disabled, false, "retargeting preserves the rule toggle")
          t.check(testRoot.clickObject("categoryRename-" + testRoot.categoryId), true, "the category rename action is clickable")
        } },
      { until: function() { return panel.categoryEditing === testRoot.categoryId && panel.editing !== null }, then: function() {
          var list = testRoot.findObject(panel, "ruleList")
          var fieldY = panel.editing.mapToItem(list.parent, 0, 0).y
          t.check(fieldY >= list.y + list.height, true, "category renaming appears below the rules list")
          testRoot.key(Qt.Key_A, Qt.ControlModifier)
          testRoot.type("Renamed")
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return !panel.service.ruleSaving && panel.categoryEditing === "" && panel.editing === null }, then: function() {
          t.check(panel.categoryChoices[1].label, "Renamed", "Enter saves a category rename")
          t.check(panel.categoryChoices[1].value, testRoot.categoryId, "rename preserves category identity")
          panel.focusRow("category", 0)
          testRoot.key(Qt.Key_Up, Qt.ControlModifier)
        } },
      { until: function() { return !panel.service.ruleSaving && panel.service.ruleDocument[3].category !== undefined }, then: function() {
          t.check(panel.service.ruleDocument[3].category.id, testRoot.categoryId, "Ctrl+Up reorders the category")
          t.check(panel.cursorRow.s, "category", "the cursor follows the moved category")
          panel.expandCategory(testRoot.categoryId)
        } },
      { then: function() { panel.focusRow("rule", 3); testRoot.key(Qt.Key_Return) } },
      { until: function() { return panel.editingRule === 4 && panel.editing !== null }, then: function() {
          panel.focusRow("ruleCategory")
          panel.activateCursor()
        } },
      { until: function() { return panel.activeSelector !== null && panel.activeSelector.field.activeFocus }, then: function() {
          testRoot.type("Moved")
          t.check(panel.activeSelector.field.text, "Moved", "the category picker receives the complete name")
          t.check(panel.ruleFormValue, panel.service.rules[panel.editingRule - 1].value,
            "typing in the picker leaves the rule value unchanged")
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return panel.activeSelector === null && panel.editing !== null }, then: function() {
          t.check(panel.newRuleCategory, "Moved", "editing an existing rule can create a category")
          testRoot.key(Qt.Key_Return)
        } },
      { until: function() { return !panel.service.ruleSaving && panel.editingRule === 0 && panel.service.ruleDocument[4].category !== undefined }, then: function() {
          t.check(panel.service.ruleDocument[4].category.name, "Moved", "editing saves the new category with the existing rule")
          t.check(panel.categoryChoices.some(function(c) { return c.value === testRoot.categoryId }), false, "moving the last rule removes the old category")
          t.check(panel.service.rules.length, 5, "moving between categories preserves the rule")
          var state = panel.service.ruleState
          var rules = state.own.slice(), document = state.document.slice()
          for (var i = 0; i < 20; i++) {
            var rule = Object.assign({}, rules[0], { index: rules.length + 1, value: "scroll-" + i + ".example", category: "" })
            rules.push(rule)
            document.push({ type: rule.type, value: rule.value, target: rule.target })
          }
          panel.service.ruleState = Object.assign({}, state, { own: rules, document: document })
          panel.toggleAllCategories()
        } },
      { then: function() {
          var list = testRoot.findObject(panel, "ruleList")
          t.check(list.contentHeight > list.height + 45, true, "the rules fixture is scrollable")
          list.contentY = 45
          testRoot.savedScroll = list.contentY
          panel.expandCategory(panel.service.ruleDocument[4].category.id)
        } },
      { then: function() {
          var list = testRoot.findObject(panel, "ruleList")
          t.check(Math.round(list.contentY), Math.round(testRoot.savedScroll), "category collapse retains the scrolled viewport")
          panel.openView("conns")
          var connections = panel.service.openConnections.slice()
          for (var i = 0; i < 15; i++) connections.push(Object.assign({}, connections[0], {
            id: "scroll-" + i, host: "scroll-" + i + ".example", open: false, closedAtMs: Date.now()
          }))
          panel.service.openConnections = connections
        } },
      { then: function() {
          var list = testRoot.findObject(panel, "connectionList")
          t.check(list.contentHeight > list.height + 40, true, "the connections fixture is scrollable")
          list.contentY = 40
          testRoot.savedScroll = list.contentY
          panel.service.openConnections = panel.service.openConnections.map(function(c) { return Object.assign({}, c, { upload: c.upload + 1 }) })
        } },
      { then: function() {
          var list = testRoot.findObject(panel, "connectionList")
          t.check(Math.round(list.contentY), Math.round(testRoot.savedScroll), "connection refresh retains the scrolled viewport")
          var index = list.indexAt(1, list.contentY + 1)
          testRoot.savedConnection = panel.service.connectionStacks[index].key
          testRoot.savedScroll = list.itemAtIndex(index).y - list.contentY
          panel.service.openConnections = panel.service.openConnections.concat([Object.assign({}, panel.service.openConnections[0], {
            id: "new-connection", host: "new.example", startMs: Date.now(), open: true
          })])
        } },
      { then: function() {
          var list = testRoot.findObject(panel, "connectionList")
          var index = panel.service.connectionStacks.findIndex(function(c) { return c.key === testRoot.savedConnection })
          t.check(Math.round(list.itemAtIndex(index).y - list.contentY), Math.round(testRoot.savedScroll), "a new connection preserves the visible row's position")
        } },
      { name: "clear log footer action", until: function() { return panel.service.connectionHistory.length > 0 }, then: function() {
          testRoot.openBeforeClear = panel.service.openConnectionCount
          t.check(testRoot.clickHint("clear log"), true, "Conns has a clear log button")
        } },
      { name: "cleared log updates the whole tab", until: function() { return panel.service.connectionSummary.cleared_at > 0 }, then: function() {
          t.check(panel.service.connectionStacks.every(row => row.open), true, "the list keeps only open connections")
          t.check(panel.service.openConnectionCount, testRoot.openBeforeClear, "the button keeps open connections")
          t.check(panel.service.connectionSummary.closed, 0, "the closed count is cleared")
          t.check(panel.service.connectionSummary.blocked, 0, "the blocked count is cleared")
          t.check(panel.flows.targets.some(target => target.name === "REJECT"), false, "the rejection flow is cleared")
          panel.service.call("test.direct-fallback", null, function() { panel.service.updateSubscription(panel.service.activeSubscription) })
        } },
      { until: function() { return panel.service.pendingDownloads.length === 1 }, then: function() {
          t.check(testRoot.findObject(panel, "directDownloadPrompt") !== null, true, "a failed proxy opens the direct warning")
          key(Qt.Key_Escape)
        } },
      { until: function() { return !panel.service.busy && panel.service.pendingDownloads.length === 0 }, then: function() {
          t.check(panel.service.lastError.indexOf("declined") >= 0, true, "escape declines the pending download")
          panel.openView("subs")
        } },
      { then: function() {
          t.check(testRoot.clickButton("retry"), true, "retry is available after declining direct recovery")
        } },
      { name: "retry asks for direct approval again", until: function() { return panel.service.pendingDownloads.length === 1 }, then: function() {
          type("y")
        } },
      { until: function() { return !panel.service.busy && panel.service.pendingDownloads.length === 0 }, then: function() {
          t.check(panel.service.lastError, "", "one approval completes the download")
          panel.service.updateSubscription(panel.service.activeSubscription)
        } },
      { until: function() { return panel.service.pendingDownloads.length === 1 }, then: function() {
          key(Qt.Key_Return)
        } },
      { until: function() { return !panel.service.busy && panel.service.pendingDownloads.length === 0 }, then: function() {
          t.check(panel.service.lastError.indexOf("declined") >= 0, true, "a later download asks again with cancel selected")
          panel.service.call("test.direct-fallback", { enabled: false }, function() { panel.service.updateSubscription(panel.service.activeSubscription) })
        } },
      { until: function() { return !panel.service.busy && panel.service.pendingDownloads.length === 0 }, then: function() {
          t.check(panel.service.lastError, "", "a recovered proxy completes the update without requesting direct access")
          panel.openView("settings")
          testRoot.parkPointer()
          panel.focusRow("core", 1)
          panel.scrollCursorIntoView()
        } },
      { name: "select xray", until: function() {
          const button = testRoot.findButton(panel, "xray")
          if (!button || !button.enabled) return false
          const scroll = testRoot.settingsScroll(panel)
          const top = button.mapToItem(scroll, 0, 0).y
          return top >= 0 && top + button.height <= scroll.height
        }, then: function() {
          var xray = testRoot.findButton(panel, "xray")
          var mihomo = testRoot.findButton(panel, "mihomo")
          t.check(xray && mihomo && Math.abs(xray.width - mihomo.width) <= 1, true, "core choices share the track equally")
          t.check(testRoot.clickButton("xray"), true, "select the preferred outbound engine")
        } },
      { name: "switch to xray", until: function() { return !panel.service.busy && panel.service.coreName === "xray" }, then: function() {
          t.check(panel.service.coreState, "on", "the proxy keeps running after switching")
          panel.focusRow("core", 1)
          key(Qt.Key_Left)
          t.check(panel.at("core", 0), true, "move focus to mihomo")
          key(Qt.Key_Return)
        } },
      { name: "switch back to mihomo", until: function() { return !panel.service.busy && panel.service.coreName === "mihomo" }, then: function() {
          t.check(panel.service.coreState, "on", "the proxy keeps running after switching back")
          panel.focusRow("subscriptionUpdates")
          panel.scrollCursorIntoView()
          key(Qt.Key_Return)
        } },
      { name: "pause automatic subscription updates", until: function() { return !panel.service.busy && !panel.service.subscriptionUpdates }, then: function() {
          t.check(panel.at("subscriptionUpdates"), true, "Enter toggles the focused update setting")
          panel.service.toggleCore()
        } },
      { name: "paused preference while stopped", until: function() { return !panel.service.busy && !panel.service.coreRunning }, then: function() {
          t.check(panel.service.subscriptionUpdatesActive, false, "stopping retains the paused preference")
          panel.service.toggleCore()
        } },
      { name: "paused preference after start", until: function() { return !panel.service.busy && panel.service.coreRunning }, then: function() {
          t.check(panel.service.subscriptionUpdatesActive, false, "starting retains the paused preference")
          testRoot.parkPointer()
          panel.focusRow("subscriptionUpdates")
          key(Qt.Key_Right)
        } },
      { name: "resume automatic subscription updates", until: function() { return !panel.service.busy && panel.service.subscriptionUpdates }, then: function() {
          t.check(panel.service.subscriptionUpdatesActive, true, "arrow keys toggle the update setting")
          panel.service.receive(JSON.stringify({ type: "event", stream: "status",
            data: { state: "stopped", active_subscription: "", mode: "rule" } }))
          panel.service.receive(JSON.stringify({ type: "event", stream: "groups", data: { groups: [] } }))
          panel.openView("configs")
        } },
      { name: "fresh installation", then: function() {
          t.check(testRoot.visibleText(panel, "Add and activate a subscription in Subs to browse its configs.") !== null,
            true, "an empty installation explains how to get configs")
        } }
    ]
  }
}
