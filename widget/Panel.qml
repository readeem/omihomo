import QtQuick
import QtQuick.Layouts
import Quickshell.Io
import qs.Commons
import qs.Ui
import "components"
import "views"
import "Model.js" as Model

Panel {
  id: root

  moduleName: "dev.readeem.omixoro"
  ipcTarget: "dev.readeem.omixoro"
  manageIpc: false

  property string view: "configs"
  readonly property var tabViews: ["configs", "subs", "rules", "conns"]

  property bool cursorActive: false
  property int cursor: 0

  property string browseGroup: ""
  property bool exitsChipMode: false
  property bool filterOpen: false
  readonly property string configFilter: filterOpen ? configsView.filterField.text : ""

  property string removeArmed: ""
  property bool uninstallArmed: false
  readonly property Item activePrompt: directPrompt.visible ? directPrompt : null
  property int ruleTypeIndex: 0
  property int editingRule: 0
  property bool ruleFormOpen: false
  property string editingRuleOriginal: ""
  property string savedRuleTarget: ""
  property string ruleParams: ""
  property string ruleCategory: ""
  property string newRuleCategory: ""
  property bool ruleEnabled: true
  property var expandedCategories: ({})
  property string categoryEditing: ""
  property string categoryTarget: ""
  readonly property var categoryChoices: [{ value: "", label: "No category" }].concat(
    omixoro.ruleDocument.filter(function(e) { return !!e.category }).map(function(e) {
      return { value: e.category.id, label: e.category.name }
    })).concat(newRuleCategory !== "" ? [{ value: "new", label: newRuleCategory }] : [])
  property int ruleTargetIndex: 0
  readonly property var activeSelector: rulesView.typeSelector.picking ? rulesView.typeSelector
    : rulesView.categorySelector.picking ? rulesView.categorySelector
    : rulesView.bulkSelector.picking ? rulesView.bulkSelector
    : rulesView.selector.picking ? rulesView.selector
    : settingsView.selector.picking ? settingsView.selector
    : configsView.exitSubSelector.picking ? configsView.exitSubSelector
    : (configsView.exitConfigSelector.picking ? configsView.exitConfigSelector : null)

  readonly property string subFormUrl: subscriptionsView.urlField.text.trim()
  readonly property string ruleFormValue: rulesView.valueField.text
  readonly property string ruleQuery: rulesView.testField.text

  property Item editing: null

  property double nowMs: Date.now()

  readonly property Theme theme: Theme { bar: root.bar; emoji: EmojiImages {} }
  readonly property Service service: omixoro
  readonly property UpdateService updater: updateService
  readonly property color barIconColor: omixoro.coreActive ? barForeground : Qt.darker(barForeground, 1.55)

  readonly property string installerPath: decodeURIComponent(String(Qt.resolvedUrl("../bin/omixoro-install.sh")).replace(/^file:\/\//, ""))
  // Without a daemon to talk to, the panel is one card saying why, and the
  // commands that fix it, run in a terminal since they ask for a password.
  readonly property var setup: {
    switch (omixoro.link) {
    case "absent": return { section: "SETUP", title: "Core not installed",
      text: "Omixoro runs the proxy as a system service that this panel controls. Installing it:",
      steps: ["verifies the latest signed release on GitHub", "installs the omixoro package",
        "claims the core for this account"],
      actions: [{ button: "Install core", tag: "install…", key: "i", hint: "asks for your password in a terminal",
        command: Util.shellQuote(installerPath) + " install" }] }
    case "outdated": return { section: "UPDATE REQUIRED", title: "Core is older than this widget",
      text: "The installed core speaks an older protocol, so this panel cannot use it until it is updated. Updating:",
      steps: ["updates this widget through Omarchy", "verifies the latest signed release on GitHub",
        "updates the omixoro package"],
      actions: [{ button: "Update", tag: "update…", key: "i", hint: "asks for your password in a terminal",
        command: Util.shellQuote(installerPath) + " update" }] }
    case "newer": return { section: "UPDATE REQUIRED", title: "Widget is older than the core",
      text: "The installed core speaks a newer protocol, so this widget cannot use it until it is updated. Updating:",
      steps: ["updates this widget through Omarchy", "updates the core too if a newer release is out"],
      actions: [{ button: "Update widget", tag: "update…", key: "i", hint: "runs in a terminal",
        command: Util.shellQuote(installerPath) + " update" }] }
    // A core whose setup stopped before claim refuses this account just as
    // one owned by another account does, so both ways out are offered.
    case "refused": return { section: "OWNERSHIP", title: "Core not available to this account",
      text: omixoro.lastError || "Setup has not finished, or another account owns the core.",
      steps: [], actions: [
        { button: "Finish setup", tag: "setup…", key: "i",
          hint: "resumes the install; never takes the core from another account",
          command: Util.shellQuote(installerPath) + " install" },
        { button: "Claim core", tag: "claim…", key: "c",
          hint: "moves control of the core to this account",
          command: Util.shellQuote(installerPath) + " claim" }] }
    case "busy": return { section: "CORE", title: "Core busy",
      text: omixoro.lastError, steps: [], actions: [] }
    }
    return { section: "CORE", title: "Connecting…", text: "Waiting for the Omixoro core to answer.",
      steps: [], actions: [] }
  }
  // The key of the setup action handed to the terminal, until the link
  // changes, so a reopened panel says it is under way. A cancelled run leaves
  // the link, and so this, as it was.
  property string setupStarted: ""
  readonly property bool coreAlert: omixoro.pendingDownloads.length > 0 || omixoro.link === "outdated" || omixoro.link === "newer"
    || omixoro.link === "refused"

  readonly property bool configsReady: omixoro.groupsReady
  readonly property bool tunRedirectBlocked: omixoro.coreState === "degraded"
    && omixoro.tunRedirectActive
  readonly property bool compactHeader: view === "rules" || view === "conns" || view === "settings"

  readonly property var visibleGroups: Model.userGroups(omixoro.groups)
  readonly property string browsedGroup: Model.groupByName(visibleGroups, browseGroup)
    ? browseGroup : omixoro.primaryGroup
  readonly property var browsedGroupEntry: Model.groupByName(visibleGroups, browsedGroup)
  readonly property var visibleConfigs: browsedGroupEntry
    ? Model.filterNames(browsedGroupEntry.all, configFilter) : []
  readonly property var delaySpan: Model.delaySpan(browsedGroupEntry
    ? browsedGroupEntry.all.map(function(name) { return omixoro.configDelay(name) }) : [])
  readonly property string testedText: {
    var at = omixoro.groupTestedAt[browsedGroup]
    return at ? "tested " + Model.relativeSince(at, nowMs) : "not tested yet"
  }

  readonly property var ruleTargets: {
    var targets = ruleType === "SUB-RULE"
      ? omixoro.subRules.map(function(name) { return { value: name, label: name, description: "sub-rule" } }) : Model.ruleTargets(visibleGroups, omixoro.exits)
    if (editingRule > 0 && savedRuleTarget !== "" && !targets.some(function(target) { return target.value === savedRuleTarget }))
      targets.push({ value: savedRuleTarget, label: savedRuleTarget, description: "unavailable in this subscription" })
    return targets
  }
  readonly property string ruleType: Model.RULE_TYPES[Math.max(0, Math.min(ruleTypeIndex, Model.RULE_TYPES.length - 1))]
  readonly property string ruleTarget: ruleTargets.length > 0 ? ruleTargets[Math.max(0, Math.min(ruleTargetIndex, ruleTargets.length - 1))].value : ""
  readonly property string ruleFormError: Model.validateRule(ruleType, ruleFormValue, ruleTarget)

  readonly property var effectiveRules: omixoro.effectiveRules
  readonly property var ruleTest: Model.testRules(effectiveRules, ruleQuery, omixoro.routing)
  readonly property string ruleHitTarget: ruleTest.hit >= 0 ? effectiveRules[ruleTest.hit].target : ""
  readonly property var ruleTally: Model.ruleTargetTally(effectiveRules)
  readonly property var rulePresentation: Model.rulePresentation(omixoro.ruleState, expandedCategories, omixoro.activeSubscription)
  readonly property var ruleCategories: rulePresentation.categories
  readonly property var ruleEntries: rulePresentation.rows

  function categorySummary(category) {
    var targets = []
    category.rules.forEach(function(r) { if (r.type !== "SUB-RULE" && targets.indexOf(r.target) === -1) targets.push(r.target) })
    return targets.length === 1 ? targets[0] : targets.length > 1 ? "Mixed targets" : "Set target"
  }

  function expandCategory(id) {
    var expanded = Object.assign({}, expandedCategories)
    expanded[id] = !expanded[id]
    expandedCategories = expanded
  }

  readonly property bool allCategoriesExpanded: ruleCategories.length > 0
    && ruleCategories.every(function(c) { return expandedCategories[c.id] === true })

  function toggleAllCategories() {
    var expanded = {}
    if (!allCategoriesExpanded) ruleCategories.forEach(function(c) { expanded[c.id] = true })
    expandedCategories = expanded
  }

  function toggleCategory(category) {
    if (editingRule > 0 || categoryEditing !== "" || omixoro.ruleSaving) return
    omixoro.categoryAction(category.disabled ? "enable" : "disable", category.id)
  }

  function moveCategory(category, delta) {
    var to = category.top + delta
    if (!category.own || editingRule > 0 || to < 1 || to > omixoro.ruleDocument.length) return
    omixoro.moveRuleEntry(category.top, to, function() {
      root.focusRow("category", root.ruleCategories.findIndex(function(c) { return c.id === category.id }))
      root.scrollCursorIntoView()
    })
  }

  function editCategory(id) {
    cancelRuleEdit()
    categoryEditing = id
    var category = ruleCategories.find(function(c) { return c.id === id })
    rulesView.categoryField.text = category ? category.name : ""
    beginEdit(rulesView.categoryField)
  }

  function saveCategory() {
    var name = rulesView.categoryField.text.trim()
    if (name === "" || omixoro.ruleSaving) return
    omixoro.categoryAction("rename", categoryEditing, name, function() {
      root.categoryEditing = ""
      rulesView.categoryField.text = ""
      root.endEdit()
    })
  }

  function retargetCategory(category) {
    if (!category.own || editingRule > 0 || categoryEditing !== "") return
    categoryTarget = category.id
    rulesView.bulkSelector.openPicker()
  }

  readonly property var flows: omixoro.connectionFlows
  readonly property double largestStack: {
    var most = 0
    for (let i = 0; i < omixoro.connectionStacks.length; i++) {
      const stack = omixoro.connectionStacks[i]
      most = Math.max(most, stack.download + stack.upload)
    }
    return most
  }

  readonly property string statusText: {
    if (!omixoro.streamsReady(["status"]) && omixoro.link === "connecting") return "RECONNECTING"
    var parts = [Model.stateLabel(omixoro.coreState).toUpperCase()]
    if (omixoro.coreRunning) {
      if (omixoro.effectiveMode !== "") parts.push(omixoro.effectiveMode + " mode")
      if (omixoro.tunActive) parts.push("TUN")
    }
    if (omixoro.coreDetail !== "") parts.push(omixoro.coreDetail)
    return parts.join(" · ")
  }
  readonly property string uptimeText: omixoro.startedMs > 0 && omixoro.coreRunning
    ? Model.formatDuration(nowMs - omixoro.startedMs) : "—"
  readonly property string egressText: omixoro.traceTesting ? "testing…"
    : omixoro.traceFailed ? "failed" : omixoro.egressIp || "—"
  readonly property string egressTooltip: {
    const lines = []
    if (!omixoro.traceTesting) {
      if (omixoro.traceFailure !== "") lines.push(omixoro.traceFailure)
      if (omixoro.egressIpv6 !== "") lines.push("IPv6 " + omixoro.egressIpv6)
      if (omixoro.activeExit !== "" && omixoro.hopTrace.ip !== "") {
        const hop = omixoro.hopTrace
        lines.push("Hop " + hop.ip + (hop.ipv6 !== "" && hop.ipv6 !== hop.ip ? " · " + hop.ipv6 : ""))
      }
    }
    return lines.concat("Check again · r").join("\n")
  }
  readonly property string latencyText: omixoro.traceTesting || omixoro.traceFailed ? "—"
    : Model.formatDelay(omixoro.egressLatency)
  readonly property string latencyTooltip: {
    const hop = omixoro.hopTrace.latency
    if (omixoro.traceTesting || omixoro.activeExit === "" || hop <= 0) return "Check again · r"
    const lines = ["Machine to hop · " + Model.formatDelay(hop)]
    if (!omixoro.traceFailed) {
      const difference = omixoro.egressLatency - hop
      lines.push("Through exit vs. hop · " + (difference > 0 ? "+" : "") + difference + " ms")
    }
    return lines.concat("Check again · r").join("\n")
  }

  readonly property bool errorInView: omixoro.lastError !== "" && (view === "subs"
    ? omixoro.errorScope.indexOf("sub:") === 0
    : omixoro.errorScope === view || view === "settings" && omixoro.errorScope === "core-select")
  readonly property bool headerError: omixoro.lastError !== "" && !errorInView
  readonly property string headerMessage: headerError ? omixoro.lastError
    : omixoro.actionStatus
  readonly property bool subscriptionFailed: omixoro.lastError !== "" && omixoro.errorScope.indexOf("sub:") === 0

  function errorAt(scope) {
    return omixoro.lastError !== "" && omixoro.errorScope === scope
  }

  function shortRuleType(type) {
    var t = String(type)
    if (t === "DOMAIN-SUFFIX") return "suffix"
    if (t === "DOMAIN-KEYWORD") return "keyword"
    if (t === "IP-CIDR" || t === "IP-CIDR6") return "cidr"
    if (t === "PROCESS-NAME") return "process"
    return t.toLowerCase()
  }

  function navRowsFor() {
    var rows = []
    var i
    if (!omixoro.installed) {
      for (i = 0; i < setup.actions.length; i++) rows.push({ s: "install", i: i })
      return rows
    }
    if (activeSelector) {
      for (i = 0; i < activeSelector.filtered.length; i++) rows.push({ s: "choice", i: i })
      return rows
    }
    switch (view) {
    case "configs":
      if (configsView.exitFormOpen) {
        rows.push({ s: "exitName" }, { s: "exitSub" })
        if (configsView.exitConfigSelector.visible) rows.push({ s: "exitConfig" })
        return rows
      }
      if (configsReady) {
        for (i = 0; i < visibleGroups.length; i++) rows.push({ s: "group", i: i })
        for (i = 0; i < visibleConfigs.length; i++) rows.push({ s: "config", i: i })
      }
      break
    case "subs":
      for (i = 0; i < omixoro.subscriptions.length; i++) rows.push({ s: "sub", i: i })
      rows.push({ s: "subUrl" }, { s: "subSubmit" })
      break
    case "rules":
      rows.push({ s: "ruleTest" }, { s: "toggleCategories" }, { s: "newRule" })
      for (i = 0; i < ruleEntries.length; i++) if (ruleEntries[i].s) rows.push({ s: ruleEntries[i].s, i: ruleEntries[i].i })
      if (ruleFormOpen) rows.push({ s: "ruleValue" }, { s: "ruleType" }, { s: "ruleCategory" }, { s: "ruleTarget" }, { s: "ruleEnabled" })
      break
    case "conns":
      for (i = 0; i < omixoro.connectionStacks.length; i++) rows.push({ s: "conn", i: i })
      break
    case "settings":
      rows.push({ s: "mode" }, { s: "dns" })
      rows.push({ s: "tun" }, { s: "tunRedirect" })
      if (omixoro.tailscalePresent) rows.push({ s: "tailscale" }, { s: "tailnetProxy" })
      rows.push({ s: "subscriptionUpdates" }, { s: "checkUpdates" })
      if (updater.updateAvailable) rows.push({ s: "update" })
      if (updater.releaseUrl !== "") rows.push({ s: "releaseNotes" })
      rows.push({ s: "uninstall" })
      if (omixoro.coreChoices.length > 1)
        for (i = 0; i < omixoro.coreChoices.length; i++) rows.push({ s: "core", i: i })
      break
    }
    return rows
  }

  readonly property var navRows: navRowsFor()
  readonly property var cursorRow: cursor >= 0 && cursor < navRows.length ? navRows[cursor] : null
  onCursorRowChanged: {
    if (uninstallArmed && (!cursorRow || cursorRow.s !== "uninstall")) uninstallArmed = false
    if (removeArmed !== "") {
      const sub = cursorRow && cursorRow.s === "sub" ? subscriptionAt(cursorRow.i) : null
      if (!sub || sub.name !== removeArmed) removeArmed = ""
    }
  }

  function at(section, index) {
    if (!cursorActive || !cursorRow) return false
    if (cursorRow.s !== section) return false
    return index === undefined || cursorRow.i === index
  }

  function clampCursor() {
    if (navRows.length === 0) {
      cursor = 0
      return
    }
    if (cursor < 0) cursor = 0
    if (cursor > navRows.length - 1) cursor = navRows.length - 1
  }

  function moveCursor(dx, dy) {
    cursorActive = true
    if (dy !== 0) {
      cursor = Math.max(0, Math.min(navRows.length - 1, cursor + dy))
      scrollCursorIntoView()
    } else if (dx !== 0) {
      adjustCursorRow(dx)
    }
  }

  function focusRow(section, index) {
    for (let i = 0; i < navRows.length; i++) {
      if (navRows[i].s === section && (index === undefined || navRows[i].i === index)) {
        cursorActive = true
        cursor = i
        return
      }
    }
  }

  function adjustCursorRow(delta) {
    if (!cursorRow) return
    switch (cursorRow.s) {
    case "group":
    case "config": cycleGroup(delta); break
    case "mode": cycleMode(delta); break
    case "core": focusRow("core", cursorRow.i + delta); break
    case "tun": omixoro.toggleTun(); break
    case "tunRedirect": omixoro.toggleTunRedirect(); break
    case "tailscale": omixoro.toggleTailscale(); break
    case "tailnetProxy": omixoro.toggleTailnetProxy(); break
    case "subscriptionUpdates": omixoro.toggleSubscriptionUpdates(); break
    case "ruleType": cycleRuleType(delta); break
    case "ruleTarget": cycleRuleTarget(delta); break
    }
  }

  function activateCursor() {
    if (!cursorRow) return
    switch (cursorRow.s) {
    case "install": runSetup(setup.actions[cursorRow.i]); break
    case "group": browseGroupAt(cursorRow.i); break
    case "config": chooseConfigAt(cursorRow.i); break
    case "exitName": beginEdit(configsView.exitNameField); break
    case "exitSub": configsView.exitSubSelector.openPicker(); break
    case "exitConfig": configsView.exitConfigSelector.openPicker(); break
    case "sub": activateSubscriptionAt(cursorRow.i); break
    case "subUrl": beginEdit(subscriptionsView.urlField); break
    case "subSubmit": submitSubForm(); break
    case "toggleCategories": toggleAllCategories(); break
    case "newRule": newRule(); break
    case "category": expandCategory(ruleCategories[cursorRow.i].id); break
    case "ruleCategory": rulesView.categorySelector.openPicker(); break
    case "ruleEnabled": ruleEnabled = !ruleEnabled; openRuleForm(); break
    case "ruleTest": beginEdit(rulesView.testField); break
    case "ruleType": rulesView.typeSelector.openPicker(); break
    case "rule": editRule(omixoro.rules[cursorRow.i]); break
    case "ruleValue": beginEdit(rulesView.valueField); break
    case "ruleTarget": rulesView.selector.openPicker(); break
    case "choice": if (activeSelector) activeSelector.pick(cursorRow.i); break
    case "conn": activateConnectionAt(cursorRow.i); break
    case "mode": cycleMode(1); break
    case "dns": settingsView.selector.openPicker(); break
    case "tun": omixoro.toggleTun(); break
    case "tunRedirect": omixoro.toggleTunRedirect(); break
    case "tailscale": omixoro.toggleTailscale(); break
    case "tailnetProxy": omixoro.toggleTailnetProxy(); break
    case "subscriptionUpdates": omixoro.toggleSubscriptionUpdates(); break
    case "checkUpdates": checkUpdates(); break
    case "update": updateOmixoro(); break
    case "releaseNotes": openReleaseNotes(); break
    case "uninstall": uninstallCore(); break
    case "core": omixoro.setCore(omixoro.coreChoices[cursorRow.i]); break
    }
  }

  function deleteCursorRow() {
    if (!cursorRow) return
    if (cursorRow.s === "sub") {
      const sub = subscriptionAt(cursorRow.i)
      if (sub) removeSubscription(sub.name)
    } else if (cursorRow.s === "rule") {
      const rule = omixoro.rules[cursorRow.i]
      if (rule) omixoro.removeRule(rule.index)
    } else if (cursorRow.s === "conn") {
      activateConnectionAt(cursorRow.i)
    }
  }

  function handleTextKey(key) {
    if (!omixoro.installed) {
      const action = setup.actions.find(a => a.key === key.toLowerCase())
      if (action) runSetup(action)
      return
    }
    if (key === "/" && activeSelector) { beginEdit(activeSelector.field); return }
    if (configsView.exitFormOpen) return
    var tab = ["1", "2", "3", "4"].indexOf(key)
    if (tab >= 0) {
      openView(tabViews[tab])
      return
    }
    switch (key) {
    case "M": openView(view === "settings" ? "configs" : "settings"); return
    case "s": omixoro.toggleCore(); return
    case "t": omixoro.toggleTun(); return
    case "m": cycleMode(1); return
    case "c": openView("conns"); return
    case "n": newRule(); return
    case "r": omixoro.refresh(); omixoro.refreshTrace(); return
    }
    if (view === "configs") {
      if (key === "d") testSelectedConfig()
      else if (key === "D") {
        if (omixoro.pingTestsRunning) omixoro.cancelDelayTest()
        else omixoro.testGroup(browsedGroup)
      }
      else if (key === "g") cycleGroup(1)
      else if (key === "p") omixoro.setPrimaryGroup(browsedGroup)
      else if (key === "/") openFilter()
    } else if (view === "subs") {
      if (key === "u") updateSelectedSubscription()
      else if (key === "a") { focusRow("subUrl"); beginEdit(subscriptionsView.urlField) }
    } else if (view === "rules") {
      if (key === "/" && activeSelector) beginEdit(activeSelector.field)
      else if (key === "/") { focusRow("ruleTest"); beginEdit(rulesView.testField) }
    } else if (view === "conns") {
      if (key === "A") omixoro.closeAllConnections()
      else if (key === "L") omixoro.clearConnectionLog()
    } else if (view === "settings") {
      if (key === "A") omixoro.toggleTunRedirect()
      else if (key === "T") omixoro.toggleTailscale()
      else if (key === "P") omixoro.toggleTailnetProxy()
      else if (key === "u") checkUpdates()
      else if (key === "U") updateOmixoro()
    }
  }

  function handleEscape() {
    if (activeSelector) { activeSelector.cancel(); return }
    if (configsView.exitFormOpen) { configsView.closeExitForm(); return }
    if (categoryEditing !== "") { categoryEditing = ""; rulesView.categoryField.text = ""; endEdit(); return }
    if (ruleFormOpen) {
      cancelRuleEdit()
      return
    }
    if (view === "subs" && editing) subscriptionsView.urlField.text = ""
    if (view === "rules" && editing === rulesView.testField) rulesView.testField.text = ""
    if (filterOpen) { closeFilter(); return }
    if (editing) { endEdit(); return }
    if (removeArmed !== "") { removeArmed = ""; return }
    if (uninstallArmed) { uninstallArmed = false; return }
    if (view !== "configs") { openView("configs"); return }
    close()
  }

  function acceptEdit() {
    if (activeSelector) {
      activeSelector.pick(cursorRow && cursorRow.s === "choice" ? cursorRow.i : 0)
    } else if (configsView.exitFormOpen) { configsView.saveExitForm()
    } else if (view === "rules" && categoryEditing !== "") { saveCategory()
    } else if (view === "rules" && ruleFormOpen) {
      submitRuleForm()
    } else if (editing) editing.accepted()
    else { cursorActive = true; activateCursor() }
  }

  function reorderCursor(dy) {
    if (!cursorActive || !cursorRow) return
    if (cursorRow.s === "rule") moveRule(cursorRow.i + 1, dy)
    if (cursorRow.s === "category") moveCategory(ruleCategories[cursorRow.i], dy)
  }

  function runHint(key) {
    if (key === "enter") acceptEdit()
    else if (key === "x") { cursorActive = true; deleteCursorRow() }
    else if (key === "esc") handleEscape()
    else if (key === "j") moveCursor(0, 1)
    else if (key === "reorder" && cursorRow && cursorRow.s === "rule") moveRule(cursorRow.i + 1, -1)
    else handleTextKey(key)
  }

  function hintsFor(name) {
    if (!omixoro.installed) return setup.actions.map(a => ({ keys: a.key, label: a.button.split(" ")[0].toLowerCase(), key: a.key }))
      .concat([{ keys: "esc", label: "close", key: "esc" }])
    if (activeSelector) return [
      { keys: "↵", label: "pick", key: "enter" }, { keys: "/", label: "filter", key: "/" },
      { keys: "j k", label: "move", key: "j" }, { keys: "esc", label: "cancel", key: "esc" }]
    if (editing !== null || ruleFormOpen || configsView.exitFormOpen || categoryEditing !== "") return [
      { keys: "↵", label: "save", key: "enter" }, { keys: "esc", label: "cancel", key: "esc" }]
    switch (name) {
    case "configs": return [
      { keys: "↵", label: "select", key: "enter" }, { keys: "d", label: "test", key: "d" },
      { keys: "D", label: omixoro.pingTestsRunning ? "cancel test" : "test all", key: "D" }, { keys: "g", label: "group", key: "g" },
      { keys: "s", label: "core", key: "s" }].filter(function(hint) {
        return omixoro.coreActive || (hint.key !== "d" && hint.key !== "D")
      })
    case "subs": return [
      { keys: "↵", label: "activate", key: "enter" }, { keys: "u", label: "update", key: "u" },
      { keys: "a", label: "add", key: "a" }, { keys: "x", label: "remove", key: "x" },
      { keys: "j k", label: "move", key: "j" }]
    case "rules": return [
      { keys: "n", label: "new rule", key: "n" },
      { keys: "↵", label: "edit", key: "enter" }, { keys: "ctrl ↑↓", label: "reorder", key: "reorder" },
      { keys: "/", label: "test", key: "/" }, { keys: "esc", label: "back", key: "esc" }]
    case "conns": return [
      { keys: "↵", label: "close", key: "enter" }, { keys: "A", label: "close all", key: "A" },
      { keys: "L", label: "clear log", key: "L" }, { keys: "esc", label: "back", key: "esc" }]
    case "settings": return [
      { keys: "↵", label: "activate", key: "enter" }, { keys: "u", label: "check", key: "u" },
      { keys: "t", label: "TUN", key: "t" }, { keys: "A", label: "accel", key: "A" },
      { keys: "M", label: "back", key: "M" }]
    }
    return []
  }

  function switchPanel(direction) {
    var views = tabViews.concat(["settings"])
    openView(views[(views.indexOf(view) + direction + views.length) % views.length])
  }

  function openView(name) {
    if (activeSelector) activeSelector.cancel()
    if (configsView.exitFormOpen) configsView.closeExitForm()
    cancelRuleEdit()
    subscriptionsView.urlField.text = ""
    rulesView.testField.text = ""
    editing = null
    endEdit()
    categoryEditing = ""
    view = name
    cursor = 0
    cursorActive = false
    removeArmed = ""
    uninstallArmed = false
    if (filterOpen) closeFilter()
    if (name === "configs" && browsedGroupEntry) {
      const at = visibleConfigs.indexOf(browsedGroupEntry.now)
      if (at >= 0) {
        focusRow("config", at)
        cursorActive = false
        Qt.callLater(function() { configsView.list.positionViewAtIndex(at, ListView.Contain) })
      }
    }
  }

  function subscriptionAt(index) {
    var list = omixoro.subscriptions
    return list.length === 0 ? null : list[Math.max(0, Math.min(index, list.length - 1))]
  }

  function connectionAt(index) {
    var list = omixoro.connectionStacks
    return list.length === 0 ? null : list[Math.max(0, Math.min(index, list.length - 1))]
  }

  function activateConnectionAt(index) {
    var stack = connectionAt(index)
    if (!stack) return
    if (stack.open) omixoro.closeStack(stack)
  }

  function activateSubscriptionAt(index) {
    var sub = subscriptionAt(index)
    if (sub && !sub.active) omixoro.activateSubscription(sub.name)
  }

  function updateSelectedSubscription() {
    var sub = cursorRow && cursorRow.s === "sub" ? subscriptionAt(cursorRow.i) : null
    omixoro.updateSubscription(sub ? sub.name : omixoro.activeSubscription)
  }

  function removeSubscription(name) {
    if (removeArmed !== name) {
      removeArmed = name
      return
    }
    removeArmed = ""
    omixoro.removeSubscription(name)
  }

  function browseGroupAt(index) {
    var group = visibleGroups[index]
    if (!group) return
    browseGroup = group.name
    configsView.filterField.text = ""
  }

  function cycleGroup(delta) {
    if (visibleGroups.length === 0) return
    var index = -1
    for (let i = 0; i < visibleGroups.length; i++) if (visibleGroups[i].name === browsedGroup) index = i
    browseGroupAt((index + delta + visibleGroups.length) % visibleGroups.length)
  }

  function cycleMode(delta) {
    var index = Model.MODES.indexOf(omixoro.effectiveMode)
    var next = (index < 0 ? 0 : index + delta + Model.MODES.length) % Model.MODES.length
    omixoro.setMode(Model.MODES[next])
  }

  function cycleRuleType(delta) {
    ruleTypeIndex = (ruleTypeIndex + delta + Model.RULE_TYPES.length) % Model.RULE_TYPES.length
  }

  function cycleRuleTarget(delta) {
    if (ruleTargets.length === 0) return
    ruleTargetIndex = (ruleTargetIndex + delta + ruleTargets.length) % ruleTargets.length
  }

  function chooseConfigAt(index) {
    var name = visibleConfigs[index]
    if (name && browsedGroupEntry && browsedGroupEntry.selectable) omixoro.selectConfig(browsedGroup, name)
  }

  function testSelectedConfig() {
    if (cursorRow && cursorRow.s === "config") omixoro.testConfig(visibleConfigs[cursorRow.i])
    else if (omixoro.currentConfig !== "") omixoro.testConfig(omixoro.currentConfig)
  }

  function runSetup(action) {
    if (!bar) return
    bar.run("omarchy-launch-floating-terminal-with-presentation " + Util.shellQuote(action.command))
    setupStarted = action.key
    close()
  }

  function checkUpdates() {
    updater.check()
  }

  function updateOmixoro() {
    if (!bar || !updater.updateAvailable) return
    bar.run("omarchy-launch-floating-terminal-with-presentation "
      + Util.shellQuote(Util.shellQuote(installerPath) + " update"))
    close()
  }

  function openReleaseNotes() {
    if (/^https:\/\/github\.com\/readeem\/omixoro\/releases\/tag\/v[0-9]+\.[0-9]+\.[0-9]+$/.test(updater.releaseUrl))
      Qt.openUrlExternally(updater.releaseUrl)
  }

  function uninstallCore() {
    if (!bar) return
    if (!uninstallArmed) {
      focusRow("uninstall")
      uninstallArmed = true
      return
    }
    bar.run("omarchy-launch-floating-terminal-with-presentation " + Util.shellQuote("sudo pacman -R omixoro"))
    close()
  }

  function submitSubForm() {
    if (subFormUrl === "") {
      focusRow("subUrl")
      beginEdit(subscriptionsView.urlField)
      return
    }
    omixoro.addSubscription(subFormUrl)
    subscriptionsView.urlField.text = ""
    endEdit()
  }

  function ruleMoveTarget(index, delta) {
    var rule = omixoro.rules[index - 1]
    if (!rule) return 0
    if (!rule.category) {
      var entry = ruleEntries.find(function(e) { return e.kind === "own" && e.rule.index === index })
      return entry && entry.top + delta > 0 && entry.top + delta <= omixoro.ruleDocument.length ? entry.top + delta : 0
    }
    var siblings = omixoro.rules.filter(function(r) { return r.category === rule.category })
    var at = siblings.findIndex(function(r) { return r.index === index })
    return siblings[at + delta] ? siblings[at + delta].index : 0
  }

  function moveRule(index, delta) {
    if (editingRule > 0 || categoryEditing !== "" || omixoro.ruleSaving) return
    var to = ruleMoveTarget(index, delta)
    if (to <= 0) return
    var rule = omixoro.rules[index - 1]
    if (rule.category) omixoro.moveRule(index, to)
    else {
      var entry = ruleEntries.find(function(e) { return e.kind === "own" && e.rule.index === index })
      omixoro.moveRuleEntry(entry.top, to, function() {
        var moved = root.ruleEntries.find(function(e) { return e.kind === "own" && e.top === to })
        if (moved) root.focusRow("rule", moved.i)
        root.scrollCursorIntoView()
      })
    }
  }

  function editRule(rule) {
    if (!rule || omixoro.ruleSaving) return
    editingRule = rule.index
    editingRuleOriginal = JSON.stringify(rule)
    savedRuleTarget = rule.target
    ruleTypeIndex = Model.RULE_TYPES.indexOf(rule.type)
    rulesView.valueField.text = rule.value
    ruleParams = rule.params || ""
    ruleCategory = rule.category || ""
    newRuleCategory = ""
    ruleEnabled = !rule.disabled
    ruleTargetIndex = Math.max(0, ruleTargets.findIndex(function(target) { return target.value === rule.target }))
    openRuleForm()
  }

  function cancelRuleEdit() {
    if (activeSelector && view === "rules") activeSelector.cancel()
    ruleFormOpen = false
    editingRule = 0
    ruleCategory = ""
    newRuleCategory = ""
    ruleEnabled = true
    savedRuleTarget = ""
    ruleParams = ""
    ruleTypeIndex = 0
    ruleTargetIndex = 0
    rulesView.valueField.text = ""
    endEdit()
  }

  function openRuleForm() {
    if (view !== "rules") openView("rules")
    categoryEditing = ""
    ruleFormOpen = true
    omixoro.clearMessages()
    Qt.callLater(function() {
      if (!root.ruleFormOpen) return
      root.focusRow("ruleValue")
      root.beginEdit(rulesView.valueField)
    })
  }

  function newRule() {
    if (omixoro.ruleSaving) return
    if (ruleFormOpen) { cancelRuleEdit(); return }
    cancelRuleEdit()
    openRuleForm()
  }

  function submitRuleForm() {
    if (!ruleFormOpen || omixoro.ruleSaving) return
    if (ruleFormError !== "") {
      focusRow("ruleValue")
      beginEdit(rulesView.valueField)
      return
    }
    omixoro.addRule(ruleType, ruleFormValue.trim(), ruleTarget, ruleParams, editingRule, ruleCategory === "new" ? "" : ruleCategory, ruleEnabled, ruleCategory === "new" ? newRuleCategory : "")
  }

  function openFilter() {
    configsView.filterField.text = ""
    filterOpen = true
    beginEdit(configsView.filterField)
  }

  function closeFilter() {
    filterOpen = false
    configsView.filterField.text = ""
    endEdit()
  }

  function beginEdit(field) {
    if (field) Qt.callLater(function() { field.forceActiveFocus() })
  }

  function endEdit() {
    Qt.callLater(function() { keyCatcher.forceActiveFocus() })
  }

  function fieldFocusChanged(field, focused) {
    if (focused) editing = field
    else if (editing === field) editing = null
  }

  function scrollCursorIntoView() {
    if (!cursorRow) return
    var list = null
    var index = cursorRow.i
    switch (cursorRow.s) {
    case "config": list = configsView.list; break
    case "sub": list = subscriptionsView.list; break
    case "rule":
    case "category":
    case "readonlyRule":
      list = rulesView.ruleList
      index = ruleEntries.findIndex(function(entry) { return entry.s === cursorRow.s && entry.i === cursorRow.i })
      break
    case "conn": list = connectionsView.list; break
    case "choice": if (activeSelector) list = activeSelector.list; break
    }
    if (list) Qt.callLater(function() { list.positionViewAtIndex(index, ListView.Contain) })
    else if (view === "settings") settingsView.reveal(cursorRow.s, cursorRow.i)
  }

  implicitWidth: button.implicitWidth
  implicitHeight: button.implicitHeight

  onOpenedChanged: {
    if (opened) {
      openView("configs")
      rulesView.valueField.text = ""
      editing = null
      omixoro.clearMessages()
      Qt.callLater(focusPrompt)
    }
  }

  function focusPrompt() {
    if (opened) (activePrompt || keyCatcher).forceActiveFocus()
  }

  onActivePromptChanged: Qt.callLater(focusPrompt)
  onNavRowsChanged: clampCursor()

  Connections {
    target: omixoro
    function onPendingDownloadsChanged() {
      if (omixoro.pendingDownloads.length > 0) root.open()
    }
    function onErrorScopeChanged() {
      var scope = omixoro.errorScope
      if (root.view !== "subs" || scope.indexOf("sub:") !== 0 || scope === "sub:") return
      for (let i = 0; i < omixoro.subscriptions.length; i++) {
        if ("sub:" + omixoro.subscriptions[i].name !== scope) continue
        const index = i
        Qt.callLater(function() { subscriptionsView.list.positionViewAtIndex(index, ListView.Contain) })
        return
      }
    }
  }

  UpdateService { id: updateService }

  Connections {
    target: omixoro
    function onRulesChanged() {
      if (root.editingRule > 0 && JSON.stringify(omixoro.rules[root.editingRule - 1]) !== root.editingRuleOriginal)
        root.cancelRuleEdit()
    }
    function onLinkChanged() { root.setupStarted = "" }
    function onDaemonVersionChanged() {
      if (omixoro.daemonVersion !== "") updateService.check()
    }
  }

  Service {
    id: omixoro
    panelOpen: root.opened
    connectionView: root.opened && root.view === "conns"
    onRuleMoved: function(index) {
      root.focusRow("rule", index - 1)
      root.scrollCursorIntoView()
    }
    onRuleAdded: root.cancelRuleEdit()
  }

  Timer {
    interval: 1000
    repeat: true
    running: root.opened
    onTriggered: root.nowMs = Date.now()
  }

  IpcHandler {
    target: root.ipcTarget

    function open(): void { root.open() }
    function close(): void { root.close() }
    function show(): void { root.open() }
    function hide(): void { root.close() }
    function toggle(): void { root.toggle() }
    function refresh(): string { omixoro.refresh(); return "ok" }
    function start(): string { if (!omixoro.coreActive) omixoro.toggleCore(); return "ok" }
    function stop(): string { if (omixoro.coreActive) omixoro.toggleCore(); return "ok" }
    function status(): string { return omixoro.coreState }
  }

  BarIconButton {
    id: button
    anchors.fill: parent
    bar: root.bar
    hasVisualContent: true

    OmixoroIcon {
      anchors.centerIn: parent
      iconSize: Math.min(Style.bar.iconSize * 4 / 3, parent.width, parent.height)
      scale: button.pressScale
      color: root.barIconColor
      dimmed: omixoro.installed && !omixoro.coreActive
      alertColor: root.coreAlert ? root.theme.urgent : "transparent"
    }
    onPressed: function(buttonCode) {
      if (buttonCode === Qt.RightButton) omixoro.toggleCore()
      else if (buttonCode === Qt.MiddleButton) omixoro.refresh()
      else root.toggle()
    }
  }

  KeyboardPanel {
    id: panel
    anchorItem: button
    owner: root
    bar: root.bar
    open: root.opened
    focusTarget: root.activePrompt || keyCatcher
    contentWidth: panel.fittedContentWidth(Style.space(420))
    // Setup is one card, so the panel fits it instead of the views' height.
    contentHeight: panel.cappedContentHeight(omixoro.installed ? Style.space(720) : body.implicitHeight)
    padding: 0
    borderSpec: Border.flat(root.theme.outline, 1)

    PanelKeyCatcher {
      id: keyCatcher
      anchors.fill: parent
      blocked: root.editing !== null
      onMoveRequested: function(dx, dy) {
        if (!root.cursorActive) { root.cursorActive = true; return }
        root.moveCursor(dx, dy)
      }
      onActivateRequested: {
        if (root.cursorRow && ["ruleType", "ruleCategory", "ruleTarget", "ruleEnabled", "exitSub", "exitConfig"].indexOf(root.cursorRow.s) !== -1)
          root.activateCursor()
        else root.acceptEdit()
      }
      onDeleteRequested: if (root.cursorActive) root.deleteCursorRow()
      onCloseRequested: root.handleEscape()
      onTabRequested: function(direction) { root.switchPanel(direction) }
      onTextKey: function(t) { root.handleTextKey(t) }

      Shortcut {
        sequences: ["Ctrl+Up", "Ctrl+K"]
        enabled: root.view === "rules" && root.editing === null
        onActivated: root.reorderCursor(-1)
      }
      Shortcut {
        sequences: ["Ctrl+Down", "Ctrl+J"]
        enabled: root.view === "rules" && root.editing === null
        onActivated: root.reorderCursor(1)
      }

      ColumnLayout {
        id: body
        anchors.fill: parent
        spacing: 0

        ColumnLayout {
          Layout.fillWidth: true
          Layout.margins: Style.space(14)
          Layout.topMargin: Style.space(root.compactHeader ? 10 : 14)
          Layout.bottomMargin: Style.space(10)
          spacing: Style.space(8)

          RowLayout {
            Layout.fillWidth: true
            spacing: Style.space(12)

            Rectangle {
              implicitWidth: Style.space(root.compactHeader ? 26 : 34)
              implicitHeight: implicitWidth
              radius: width / 2
              color: root.theme.soft

              OmixoroIcon {
                anchors.centerIn: parent
                iconSize: Style.space(root.compactHeader ? 20 : 24)
                color: omixoro.coreActive ? root.theme.accent : root.theme.faint
                dimmed: omixoro.installed && !omixoro.coreActive
                showSlash: true
              }
            }

            ColumnLayout {
              Layout.fillWidth: true
              spacing: Style.space(2)

              PanelText {
                theme: root.theme
                Layout.fillWidth: true
                text: omixoro.activeSubscription !== "" ? omixoro.activeSubscription : "Omixoro"
                color: root.theme.foreground
                font.pixelSize: root.compactHeader ? Style.font.subtitle : Style.font.heading
                font.bold: true
                elide: Text.ElideRight
              }

              RowLayout {
                Layout.fillWidth: true
                spacing: Style.space(6)

                Rectangle {
                  implicitWidth: Style.space(6)
                  implicitHeight: Style.space(6)
                  radius: width / 2
                  color: omixoro.coreState === "degraded" ? root.theme.urgent
                    : (omixoro.coreRunning ? root.theme.accent : root.theme.faint)
                }

                PanelText {
                  theme: root.theme
                  Layout.fillWidth: true
                  text: root.compactHeader && omixoro.coreRunning
                    ? Model.stateLabel(omixoro.coreState).toLowerCase() + " · " + omixoro.effectiveMode
                    : root.statusText
                  color: omixoro.coreState === "degraded" ? root.theme.urgent : root.theme.dim
                  elide: Text.ElideRight
                }
              }
            }

            Column {
              opacity: omixoro.coreActive ? 1 : 0.35
              visible: root.compactHeader && omixoro.installed
              spacing: 0

              PanelText {
                theme: root.theme
                text: "↓ " + Model.formatRate(omixoro.downloadRate)
                color: root.theme.foreground
              }

              PanelText {
                theme: root.theme
                text: "↑ " + Model.formatRate(omixoro.uploadRate)
                color: root.theme.accent
              }
            }

            TrafficGraph {
              theme: root.theme
              samples: omixoro.trafficHistory
              capacity: omixoro.trafficHistoryCap
              opacity: omixoro.coreActive ? 1 : 0.35
              visible: root.compactHeader && omixoro.installed
              Layout.preferredWidth: Style.space(70)
              Layout.preferredHeight: Style.space(24)
            }

            PanelSwitch {
              id: powerSwitch
              theme: root.theme
              trackWidth: Style.space(root.compactHeader ? 36 : 44)
              trackHeight: Style.space(root.compactHeader ? 20 : 24)
              visible: omixoro.installed
              checked: omixoro.coreActive
              busy: omixoro.busy
              foreground: root.theme.foreground
              onToggled: omixoro.toggleCore()

              PanelToolTip {
                visible: powerSwitch.containsMouse
                text: (omixoro.coreActive ? "Stop Mixray" : "Start Mixray") + " · s"
                fontFamily: root.theme.fontFamily
              }
            }
          }

          RowLayout {
            visible: !root.compactHeader && omixoro.installed
            opacity: omixoro.coreActive ? 1 : 0.35
            Layout.fillWidth: true
            spacing: Style.space(8)
            Layout.topMargin: Style.space(4)

            PanelText {
              theme: root.theme
              text: "↓ " + Model.formatRate(omixoro.downloadRate)
              color: root.theme.foreground
              font.pixelSize: Style.font.body
            }

            PanelText {
              theme: root.theme
              Layout.fillWidth: true
              text: "↑ " + Model.formatRate(omixoro.uploadRate)
              color: root.theme.accent
              font.pixelSize: Style.font.body
            }
          }

          TrafficGraph {
            theme: root.theme
            samples: omixoro.trafficHistory
            capacity: omixoro.trafficHistoryCap
            opacity: omixoro.coreActive ? 1 : 0.35
            visible: !root.compactHeader && omixoro.installed
            Layout.fillWidth: true
            Layout.preferredHeight: Style.space(44)
            Layout.topMargin: -Style.space(4)
          }

          RowLayout {
            visible: !root.compactHeader && omixoro.installed
            Layout.fillWidth: true
            spacing: Style.space(8)

            Readout { theme: root.theme; live: omixoro.coreActive; Layout.horizontalStretchFactor: 1; label: "UPTIME"; value: root.uptimeText }
            Readout {
              theme: root.theme
              live: omixoro.coreActive
              Layout.horizontalStretchFactor: 1
              label: "EGRESS"
              value: root.egressText
              faded: omixoro.traceFailed && !omixoro.traceTesting
              tooltip: root.egressTooltip
              onActivated: omixoro.refreshTrace()
            }
            Readout {
              theme: root.theme
              live: omixoro.coreActive
              Layout.horizontalStretchFactor: 1
              label: "LATENCY"
              value: root.latencyText
              faded: omixoro.traceFailed && !omixoro.traceTesting
              tooltip: root.latencyTooltip
              onActivated: omixoro.refreshTrace()
            }
          }
        }

        PanelText {
          theme: root.theme
          visible: root.headerMessage !== ""
          Layout.fillWidth: true
          Layout.leftMargin: Style.space(14)
          Layout.rightMargin: Style.space(14)
          Layout.bottomMargin: Style.space(10)
          text: (root.headerError ? "▲ " : "") + root.headerMessage
          color: root.headerError ? root.theme.urgent : root.theme.dim
          wrapMode: Text.WordWrap
        }

        ColumnLayout {
          visible: !omixoro.installed
          Layout.fillWidth: true
          Layout.fillHeight: true
          Layout.margins: Style.space(14)
          spacing: Style.space(10)

          SectionLine {
            theme: root.theme
            Layout.fillWidth: true
            title: root.setup.section
          }

          Rectangle {
            Layout.fillWidth: true
            implicitHeight: setupColumn.implicitHeight + Style.space(6)
            radius: root.theme.cardRadius
            color: root.theme.fill
            border.width: 1
            border.color: root.theme.line

            ColumnLayout {
              id: setupColumn
              anchors.left: parent.left
              anchors.right: parent.right
              anchors.verticalCenter: parent.verticalCenter
              anchors.margins: Style.space(3)
              spacing: 0

              RowLayout {
                Layout.fillWidth: true
                Layout.margins: Style.space(8)
                spacing: Style.space(12)

                OmixoroIcon {
                  Layout.alignment: Qt.AlignTop
                  Layout.topMargin: Style.space(2)
                  iconSize: Style.space(24)
                  color: root.theme.dim
                  alertColor: root.coreAlert ? root.theme.urgent : "transparent"
                }

                ColumnLayout {
                  Layout.fillWidth: true
                  spacing: Style.space(4)

                  PanelText {
                    theme: root.theme
                    Layout.fillWidth: true
                    text: root.setup.title
                    color: root.coreAlert ? root.theme.urgent : root.theme.foreground
                    font.pixelSize: Style.font.body
                    wrapMode: Text.WordWrap
                  }

                  PanelText {
                    theme: root.theme
                    Layout.fillWidth: true
                    text: root.setup.text
                    color: root.theme.dim
                    wrapMode: Text.WordWrap
                  }

                  Repeater {
                    model: root.setup.steps

                    RowLayout {
                      required property string modelData
                      required property int index
                      Layout.fillWidth: true
                      Layout.topMargin: index === 0 ? Style.space(2) : 0
                      spacing: Style.space(8)

                      PanelText {
                        theme: root.theme
                        Layout.alignment: Qt.AlignTop
                        text: String(index + 1)
                        color: root.theme.accent
                      }

                      PanelText {
                        theme: root.theme
                        Layout.fillWidth: true
                        text: modelData
                        color: root.theme.dim
                        wrapMode: Text.WordWrap
                      }
                    }
                  }
                }
              }

              Rectangle {
                visible: root.setup.actions.length > 0
                Layout.fillWidth: true
                Layout.leftMargin: Style.space(5)
                Layout.rightMargin: Style.space(5)
                implicitHeight: 1
                color: root.theme.line
              }

              Repeater {
                model: root.setup.actions

                SettingRow {
                  required property var modelData
                  required property int index
                  Layout.fillWidth: true
                  Layout.topMargin: index === 0 ? Style.space(3) : 0
                  panel: root
                  section: "install"
                  rowIndex: index
                  title: modelData.button + (root.updater.availableVersion !== ""
                    && (omixoro.link === "absent" || omixoro.link === "outdated" && root.updater.updateAvailable)
                    ? " " + Model.releaseLabel(root.updater.availableVersion) : "")
                  keyHint: modelData.key
                  subtitle: root.setupStarted === modelData.key
                    ? "started in a terminal; " + modelData.key + " runs it again" : modelData.hint
                  tag: modelData.tag
                  tagTint: root.theme.accent
                  tagFilled: index === 0
                  onActivated: root.runSetup(modelData)
                }
              }
            }
          }

          Item { Layout.fillHeight: true }
        }

        Rectangle {
          visible: root.compactHeader
          Layout.fillWidth: true
          implicitHeight: 1
          color: root.theme.line
        }

        Rectangle {
          visible: omixoro.installed
          Layout.fillWidth: true
          Layout.leftMargin: Style.space(14)
          Layout.rightMargin: Style.space(14)
          Layout.topMargin: Style.space(2)
          implicitHeight: Style.space(54)
          radius: root.theme.cardRadius
          color: root.theme.fill
          border.width: 1
          border.color: root.theme.line

          RowLayout {
            anchors.fill: parent
            anchors.margins: Style.space(4)
            spacing: Style.space(4)

          ViewTab { panel: root; target: "configs"; number: 1; label: "Configs"; count: root.browsedGroupEntry ? String(root.browsedGroupEntry.all.length) : "" }
          ViewTab { panel: root; target: "subs"; number: 2; label: "Subs"; count: root.subscriptionFailed && root.view !== "subs" ? "!" : String(omixoro.subscriptions.length); alert: root.subscriptionFailed && root.view !== "subs" }
          ViewTab { panel: root; target: "rules"; number: 3; label: "Rules"; count: String(root.effectiveRules.length) }
          ViewTab { panel: root; target: "conns"; number: 4; label: "Conns"; count: String(omixoro.openConnectionCount) }

          ViewTab {
            panel: root
            target: "settings"
            Layout.fillWidth: false
            Layout.preferredWidth: Style.space(40)
            label: "󰒓"
            gear: true
          }
          }
        }

        Item {
          visible: omixoro.installed
          Layout.fillWidth: true
          Layout.fillHeight: true

          Layout.leftMargin: Style.space(14)
          Layout.rightMargin: Style.space(14)
          Layout.topMargin: Style.space(12)
          Layout.bottomMargin: Style.space(10)

          ConfigsView {
            id: configsView
            panel: root
            anchors.fill: parent
            visible: root.view === "configs"
          }

          SubscriptionsView {
            id: subscriptionsView
            panel: root
            anchors.fill: parent
            visible: root.view === "subs"
          }

          RulesView {
            id: rulesView
            panel: root
            anchors.fill: parent
            visible: root.view === "rules"
          }

          ConnectionsView {
            id: connectionsView
            panel: root
            anchors.fill: parent
            visible: root.view === "conns"
          }

          SettingsView {
            id: settingsView
            panel: root
            anchors.fill: parent
            visible: root.view === "settings"
          }
        }

        Rectangle {
          visible: root.hintsFor(root.view).length > 0
          Layout.fillWidth: true
          implicitHeight: Style.space(36)
          color: "transparent"
          clip: true

          Rectangle {
            anchors.top: parent.top
            width: parent.width
            height: 1
            color: root.theme.line
          }

          Row {
            anchors.verticalCenter: parent.verticalCenter
            anchors.left: parent.left
            anchors.leftMargin: Style.space(14)
            spacing: Style.space(11)

            Repeater {
              model: root.hintsFor(root.view)
              HintButton {
                required property var modelData
                theme: root.theme
                keys: modelData.keys
                label: modelData.label
                onClicked: root.runHint(modelData.key)
              }
            }
          }
        }
      }
    }
    PanelPrompt {
      id: directPrompt
      objectName: "directDownloadPrompt"
      anchors.fill: parent
      theme: root.theme
      readonly property var download: omixoro.pendingDownloads.length > 0 ? omixoro.pendingDownloads[0] : null
      title: "Download without your proxy?"
      acceptText: "Allow once · y"
      messages: download ? [download.label,
        "Your proxy could not connect. A direct download exposes your IP to the server and the destination to your network provider. HTTPS still protects the contents.",
        "Allow only this download. Permission expires after use."] : []
      onDecided: function(allow) { omixoro.decideDownload(download.id, allow) }
    }

  }
}
