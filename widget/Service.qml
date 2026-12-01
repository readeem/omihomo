import QtQuick
import Quickshell
import Quickshell.Io
import "Model.js" as Model

// State for the Omixoro panel. Reads use one connection to the daemon's socket
// (internal/protocol): requests carry an id and get one reply
// each, and the daemon pushes every change on the streams this panel
// subscribed to, whoever made it. Settings edits use the CLI to save the
// owner's files. Nothing here polls.
//
// The `status` stream is always on, since the bar icon needs it. The panel's
// streams — groups, rules, subscriptions, traffic, and connections — run only
// while the panel is open, and cost the daemon nothing otherwise.
Item {
  id: root

  // `OMIXORO_SOCKET` points the panel at another daemon, as it does the CLI.
  property string socketPath: Quickshell.env("OMIXORO_SOCKET") || "/run/omixoro/omixoro.sock"
  property string cliPath: "/usr/bin/omixoro"
  property bool panelOpen: false

  // The protocol this widget speaks. A daemon that greets with another one is
  // never sent a request.
  readonly property int protocolVersion: 12

  // "connecting" until the daemon greets this panel, then "ready". The rest
  // are why there is nothing to talk to:
  //   "absent"    no daemon answers on the socket: the core is not installed
  //   "refused"   the daemon serves another account
  //   "busy"      the daemon has reached its client limit; reconnect later
  //   "outdated"  the daemon speaks an older protocol than this widget
  //   "newer"     the daemon speaks a newer protocol than this widget
  property string link: "connecting"
  property string daemonVersion: ""
  readonly property bool ready: link === "ready"

  property string coreName: ""
  property var coreChoices: []
  property string pendingCore: ""
  property string coreState: "unknown"
  property string coreDetail: ""
  property string activeSubscription: ""
  property string configuredPrimaryGroup: ""
  property string dnsDestination: ""
  property string mode: ""
  property bool tunEnabled: false
  // Whether TUN uses the nftables-backed fast pairing. Off is the fallback that
  // needs no firewall rules, which is the repair when sing-tun cannot install
  // its nftables rules.
  property bool tunRedirect: false
  property bool tailscaleEnabled: false
  // Whether tailscaled is on this machine at all. The panel hides the row
  // rather than offering a toggle that can only fail.
  property bool tailscalePresent: false
  property bool tailnetProxy: false
  property bool subscriptionUpdates: true
  property var exits: []
  property string activeExit: ""
  property bool exitFailClosed: true
  property double startedMs: 0
  // What the rule tester needs to know about TUN routing.
  property var routing: ({})

  // Confirmed state follows the status stream. While a change is in flight,
  // these desired values override it for rendering, so a push that left the
  // daemon before the change landed cannot repaint over the user's click. -1
  // means there is no pending boolean. The change's own reply clears them.
  property int _desiredCoreRunning: -1
  property int _desiredTunEnabled: -1
  property int _desiredTunRedirect: -1
  property int _desiredTailscaleEnabled: -1
  property int _desiredTailnetProxy: -1
  property int _desiredSubscriptionUpdates: -1
  property int _desiredExitFailClosed: -1
  property var _desiredActiveExit: null
  property string _desiredMode: ""
  property var _desiredDNSDestination: null

  // Keep the last installation status across socket activation, but wait for
  // a fresh status before showing the proxy as running or accepting commands.
  readonly property bool installed: coreState !== "unknown" && coreState !== "not-installed"
    && link !== "absent" && link !== "refused" && link !== "outdated" && link !== "newer"
  property bool _statusKnown: false
  readonly property bool coreRunning: _statusKnown && (coreState === "on" || coreState === "degraded")
  readonly property bool coreActive: _desiredCoreRunning === -1 ? coreRunning : _desiredCoreRunning === 1
  readonly property bool tunActive: _desiredTunEnabled === -1 ? tunEnabled : _desiredTunEnabled === 1
  readonly property bool tunRedirectActive: _desiredTunRedirect === -1
    ? tunRedirect : _desiredTunRedirect === 1
  readonly property bool tailscaleActive: _desiredTailscaleEnabled === -1
    ? tailscaleEnabled : _desiredTailscaleEnabled === 1
  readonly property bool tailnetProxyActive: _desiredTailnetProxy === -1
    ? tailnetProxy : _desiredTailnetProxy === 1
  readonly property bool subscriptionUpdatesActive: _desiredSubscriptionUpdates === -1
    ? subscriptionUpdates : _desiredSubscriptionUpdates === 1
  readonly property bool exitFailClosedActive: _desiredExitFailClosed === -1
    ? exitFailClosed : _desiredExitFailClosed === 1
  readonly property string effectiveActiveExit: _desiredActiveExit === null ? activeExit : _desiredActiveExit
  readonly property string exitRouteKey: JSON.stringify([
    activeExit, exits.find(exit => exit.name === activeExit) || null
  ])
  readonly property string effectiveDNSDestination: _desiredDNSDestination === null ? dnsDestination : _desiredDNSDestination
  readonly property string effectiveMode: _desiredMode !== "" ? _desiredMode : mode
  // Whether live state — groups, traffic, connections — can be read now.
  readonly property bool apiReady: streamsReady(["status"]) && coreRunning
  readonly property bool groupsReady: streamsReady(["status", "groups"])
  // One run of one subscription. Anything read from the core belongs to the
  // runtime it was read from, and is dropped when this changes.
  readonly property string runtimeKey: coreName + "|" + activeSubscription + "|" + startedMs

  property var pendingDownloads: []

  property var subscriptions: []
  property var ruleSets: []
  property var subRules: []
  property var ruleState: Model.readRules(null)
  readonly property var rules: ruleState.own
  readonly property var injectedRules: ruleState.injected
  readonly property var subscriptionRules: ruleState.subscription
  readonly property var effectiveRules: ruleState.effective
  readonly property var ruleDocument: ruleState.document
  signal ruleAdded()
  signal ruleMoved(int index)
  property var groups: []
  property var configEntries: ({})     // config name -> { name, type, alive, history }
  // Whether the groups stream has answered for this run of the core. An empty
  // `groups` means "not read yet" until it has, and "this subscription
  // declares none" after — two states the panel has to word differently.
  property bool proxiesLoaded: false
  property var openConnections: []
  property var connectionHistory: []
  property var connectionSummary: ({})
  property bool connectionView: false
  property int _clearLogCall: 0
  property var _historySnapshot: null
  property double _historyRevision: 0
  property int _historyCall: 0
  readonly property var connectionStacks: Model.stackConnections(openConnections).concat(connectionHistory)
  readonly property bool connectionHistoryLoading: _historyCall !== 0
  property int openConnectionCount: 0
  readonly property double connectionsDownload: connectionSummary.download || 0
  readonly property double connectionsUpload: connectionSummary.upload || 0
  readonly property var connectionFlows: Model.connectionFlows(connectionSummary.flows || [])

  property double downloadRate: 0
  property double uploadRate: 0
  // The last minute of traffic, oldest first, one { down, up } per push.
  property var trafficHistory: []
  readonly property int trafficHistoryCap: 60
  property string egressIp: ""
  property string egressIpv6: ""
  property int egressLatency: 0
  property var hopTrace: Model.readEgress(null)
  property bool traceTesting: false
  property bool traceFailed: false
  property string traceFailure: ""
  property bool _traceQueued: false

  // Widget probe results sit above the groups stream. A push may have left the
  // daemon before the click, so it must not repaint an old latency over the
  // test that the user is watching.
  property var configTestResults: ({}) // config name -> { state, delay, revision }
  property var groupTestedAt: ({})     // group name -> ms of its last whole-group test
  property string pendingConfig: ""
  property string pendingSubscription: ""

  property var streamErrors: ({})

  property string actionStatus: ""
  property string lastError: ""
  property string lastErrorCode: ""
  // Where the failed action lives, so the panel can show the error next to it:
  // "core", "configs", "rules", "conns", "settings", or "sub:<name>" ("sub:"
  // for an add).
  property string errorScope: ""

  // The call in flight on each lane, 0 for none. A lane runs one call at a
  // time, the way a button cannot be pressed twice.
  property int _coreCall: 0
  property int _settingsCall: 0
  property int _subCall: 0
  property int _ruleCall: 0
  property int _selectCall: 0
  property int _delayCall: 0
  property var _testingConfigs: []
  property string _testingGroup: ""
  property var _groupTestError: null
  property int _egressCall: 0
  property bool _manualTrace: false
  property int _closeCall: 0

  readonly property string primaryGroup: Model.primaryGroupName(groups, configuredPrimaryGroup)
  readonly property var primaryGroupEntry: Model.groupByName(groups, primaryGroup)
  readonly property string currentConfig: primaryGroupEntry ? primaryGroupEntry.now : ""
  readonly property bool busy: _coreCall !== 0 || _settingsCall !== 0 || _subCall !== 0
    || _ruleCall !== 0 || _selectCall !== 0 || _closeCall !== 0
  readonly property bool ruleSaving: _ruleCall !== 0
  readonly property bool pingTestsRunning: _delayCall !== 0 || _manualTrace

  function reportError(error, scope) {
    lastError = Model.daemonError(error)
    lastErrorCode = error && error.code ? String(error.code) : ""
    errorScope = scope || "core"
    actionStatus = ""
    statusClearTimer.restart()
  }

  function streamScope(stream) {
    var scopes = { status: "core", groups: "configs", rules: "rules",
      subscriptions: "sub:", traffic: "core", connections: "conns" }
    return scopes[stream] || "core"
  }

  function streamsReady(streams) {
    return ready && streams.every(function(stream) {
      return !root.streamErrors[stream] && (stream !== "status" || root._statusKnown)
    })
  }

  function reportDone(message) {
    var failed = Object.keys(streamErrors)
    if (failed.length > 0) return reportError(streamErrors[failed[0]], streamScope(failed[0]))
    lastError = ""
    lastErrorCode = ""
    errorScope = ""
    actionStatus = message || ""
    if (actionStatus !== "") statusClearTimer.restart()
  }

  function clearMessages() {
    reportDone("")
  }

  property int _nextId: 1
  // id -> function(result, error), for every call awaiting its reply.
  property var _pending: ({})

  // Sends one request. `done` gets the result, or null and the error; it is
  // always called exactly once, with a "disconnected" error if the connection
  // drops first. Returns the call's id, or 0 when there is no daemon to ask.
  function call(op, args, done) {
    if (!ready) return 0
    var id = _nextId++
    _pending[id] = done || null
    var request = { id: id, op: op }
    if (args !== undefined && args !== null) request.args = args
    socket.write(JSON.stringify(request) + "\n")
    socket.flush()
    return id
  }

  function failPending() {
    var pending = _pending
    _pending = ({})
    var error = { code: "disconnected", message: "The connection to the core dropped" }
    for (const id in pending) if (pending[id]) pending[id](null, error)
  }

  function receive(line) {
    var message = Model.parseJson(line, null)
    if (!message || typeof message !== "object") return
    if (message.type === "hello") return greet(message)
    if (message.type === "refused") return refuse(message.error)
    if (!ready) return
    if (message.type === "reply") {
      const done = _pending[message.id]
      if (done === undefined) return
      delete _pending[message.id]
      if (done) done(message.error ? null : message.result, message.error || null)
    } else if (message.type === "event") {
      const stream = String(message.stream)
      applyEvent(stream, message.data, message.error)
    }
  }

  function greet(hello) {
    helloTimer.stop()
    var version = Number(hello.protocol)
    daemonVersion = String(hello.version || "")
    if (version !== protocolVersion) {
      link = version < protocolVersion ? "outdated" : "newer"
      forgetAll()
      hangUp()
      return
    }
    if (link === "busy" || link === "refused") clearMessages()
    link = "ready"
    reconnectTimer.attempt = 0
    call("subscribe", { streams: wantedStreams() })
  }

  function refuse(error) {
    helloTimer.stop()
    link = error && error.code === "forbidden" ? "refused" : "busy"
    forgetAll()
    reportError(error, "core")
    hangUp()
  }

  readonly property var panelStreams: ["groups", "rules", "subscriptions", "traffic", "connections"]

  function wantedStreams() {
    return panelOpen ? ["status", "downloads"].concat(panelStreams) : ["status", "downloads"]
  }

  // Stream snapshots own displayed state; command replies only finish actions.
  function applyEvent(stream, data, error) {
    if (wantedStreams().indexOf(stream) < 0) return
    var previous = streamErrors[stream]
    if (error || previous) {
      const errors = Object.assign({}, streamErrors)
      if (error) errors[stream] = error
      else delete errors[stream]
      streamErrors = errors
    }
    if (error) data = null
    switch (stream) {
    case "status":
      if (error) clearDesired()
      else applyStatus(data)
      break
    case "groups":
      if (error) {
        cancelDelayTest()
        cancelTrace()
      }
      applyGroups(data)
      if (error) {
        clearTrace()
        traceFailed = coreRunning
        traceFailure = error.message || ""
      }
      break
    case "rules": applyRules(data); break
    case "downloads": pendingDownloads = data && Array.isArray(data.downloads) ? data.downloads : []; break
    case "subscriptions": subscriptions = Model.readSubscriptions(data); break
    case "traffic": applyTraffic(data); break
    case "connections": applyConnections(data); break
    }
    if (error) reportError(error, streamScope(stream))
    else if (previous && errorScope === streamScope(stream)
      && lastError === Model.daemonError(previous)) reportDone("")
  }

  // Bindings land in no fixed order while the panel is created, so nothing
  // connects before it is complete and `socketPath` is final.
  property bool _completed: false

  function connect() {
    if (!_completed || socket.connected || socketPath === "") return
    reconnectTimer.stop()
    socket.path = socketPath
    socket.connected = true
    helloTimer.restart()
  }

  // A connection that ends fails what it was waiting for and comes back with
  // a backoff. A daemon that turned this panel away is asked again too, but
  // more slowly: the owner may claim the install, or update it, meanwhile.
  function disconnected() {
    if (link === "ready") link = "connecting"
    _statusKnown = false
    applyConnections(null)
    pendingDownloads = []
    helloTimer.stop()
    clearDesired()
    forgetRuntime()
    clearTrace()
    _traceQueued = false
    traceTesting = false
    failPending()
    reconnectTimer.restart()
  }

  // QLocalSocket::LocalSocketError: 0 refused, 2 not found, 3 access denied.
  // A socket nobody listens on, or none at all, is a core that is not
  // installed. One this account may not open belongs to another owner.
  function connectFailed(error) {
    if (error === 0 || error === 2) {
      link = "absent"
      forgetAll()
    } else if (error === 3) {
      link = "refused"
      forgetAll()
    }
    disconnected()
    hangUp()
  }

  // Quickshell's Socket crashes when it is closed from inside its own
  // signals, so a close asked for there waits until they return.
  function hangUp() { Qt.callLater(_hangUp) }
  function _hangUp() { socket.connected = false }

  Socket {
    id: socket
    parser: SplitParser {
      onRead: function(line) { root.receive(line) }
    }
    onConnectedChanged: if (!connected) root.disconnected()
    onError: function(error) { root.connectFailed(error) }
  }

  Timer {
    id: reconnectTimer
    property int attempt: 0
    interval: root.link === "absent" ? 5000 : Math.min(30000, 1000 * Math.pow(2, attempt))
    onTriggered: {
      attempt += 1
      root.connect()
    }
  }

  // A daemon that accepts the connection but never greets is as good as none.
  Timer {
    id: helloTimer
    interval: 5000
    onTriggered: socket.connected = false
  }

  Component.onCompleted: {
    _completed = true
    connect()
  }

  onSocketPathChanged: {
    if (!_completed) return
    socket.connected = false
    link = "connecting"
    forgetAll()
    Qt.callLater(connect)
  }

  // Opening the panel subscribes to what it shows; the daemon pushes each
  // stream's current value at once, so the first open renders without
  // waiting. Closing it drops them again.
  onPanelOpenChanged: {
    if (!ready) {
      if (panelOpen) connect()
      return
    }
    call(panelOpen ? "subscribe" : "unsubscribe", { streams: panelStreams })
    if (panelOpen) {
      refreshTrace()
    } else {
      downloadRate = 0
      uploadRate = 0
    }
  }

  // Only newly subscribed streams receive snapshots from the daemon.
  function refresh() {
    if (!ready) return connect()
    call("unsubscribe", { streams: ["status", "downloads"].concat(panelStreams) }, function(result, error) {
      if (error) return root.reportError(error, "core")
      root.call("subscribe", { streams: root.wantedStreams() }, function(result, error) {
        if (error) root.reportError(error, "core")
      })
    })
  }

  // IP and latency are the only fields that cost a network round trip, so they
  // are event-driven: panel open, config or group change, or a click. A check
  // only measures the route once it is known: it waits for a pending
  // selection to be confirmed, and a newer check replaces one already running.
  function refreshTrace() {
    if (!apiReady || streamErrors.groups || _manualTrace) return
    traceTesting = true
    if (!groupsReady || !proxiesLoaded || pendingConfig !== "" || _egressCall !== 0) {
      _traceQueued = true
      return
    }
    _traceQueued = false
    const runtime = runtimeKey
    const group = primaryGroup
    const config = currentConfig
    const revision = configRevision(config)
    const previousTest = configTestResults[config]
    const args = config !== "" ? { global: true, group: group, proxy: config } : { global: true }
    _egressCall = call("egress.check", args, function(result, error) {
      root._egressCall = 0
      if (root._traceQueued) return root.runQueuedTrace()
      root.traceTesting = false
      if (root.groupsReady && root.proxiesLoaded && runtime === root.runtimeKey
        && group === root.primaryGroup && config === root.currentConfig) {
        const egress = Model.readEgress(result)
        root.traceFailed = !!error || egress.ip === "" || egress.latency <= 0
        root.traceFailure = root.traceFailed ? ((error && error.message) || egress.failure || "No egress measurement completed") : ""
        root.egressIp = egress.ip
        root.egressIpv6 = egress.ipv6
        root.egressLatency = egress.latency
        root.hopTrace = Model.readEgress(result && result.hop)
        if (config !== "" && !root._testingConfigs.includes(config) && root.configTestResults[config] === previousTest)
          root.finishConfigTests({ [config]: root.hopTrace.latency }, { [config]: root.hopTrace.failure || (error && (error.hop_failure || error.message)) || "" }, { [config]: revision })
      }
      if (!root._manualTrace) return
      root._manualTrace = false
      root.finishPingTest(null)
    })
    if (_egressCall === 0) traceTesting = false
  }

  function runQueuedTrace() {
    if (_traceQueued && pendingConfig === "") refreshTrace()
  }

  function applyStatus(data) {
    var status = Model.readStatus(data)
    var previousRuntime = runtimeKey
    var previousPrimaryGroup = configuredPrimaryGroup
    var previousExitRoute = exitRouteKey
    var wasRunning = coreRunning
    coreName = status.coreName
    coreChoices = status.coreChoices
    coreState = status.state
    coreDetail = status.detail
    activeSubscription = status.activeSubscription
    configuredPrimaryGroup = status.primaryGroup
    dnsDestination = status.dnsDestination
    mode = status.mode
    tunEnabled = status.tunEnabled
    tunRedirect = status.tunRedirect
    tailscaleEnabled = status.tailscaleEnabled
    tailscalePresent = status.tailscalePresent
    tailnetProxy = status.tailnetProxy
    subscriptionUpdates = status.subscriptionUpdates
    exits = status.exits
    activeExit = status.activeExit
    exitFailClosed = status.exitFailClosed
    startedMs = status.startedMs
    routing = Model.statusRouting(status)
    _statusKnown = true
    if (_desiredCoreRunning !== -1 && coreRunning === (_desiredCoreRunning === 1))
      _desiredCoreRunning = -1
    if (_desiredTunEnabled !== -1 && tunEnabled === (_desiredTunEnabled === 1))
      _desiredTunEnabled = -1
    if (_desiredTunRedirect !== -1 && tunRedirect === (_desiredTunRedirect === 1))
      _desiredTunRedirect = -1
    if (_desiredTailscaleEnabled !== -1 && tailscaleEnabled === (_desiredTailscaleEnabled === 1))
      _desiredTailscaleEnabled = -1
    if (_desiredTailnetProxy !== -1 && tailnetProxy === (_desiredTailnetProxy === 1))
      _desiredTailnetProxy = -1
    if (_desiredSubscriptionUpdates !== -1 && subscriptionUpdates === (_desiredSubscriptionUpdates === 1))
      _desiredSubscriptionUpdates = -1
    if (_desiredExitFailClosed !== -1 && exitFailClosed === (_desiredExitFailClosed === 1))
      _desiredExitFailClosed = -1
    if (_desiredActiveExit !== null && activeExit === _desiredActiveExit) _desiredActiveExit = null
    if (_desiredMode !== "" && mode === _desiredMode) _desiredMode = ""
    // A proxy that is starting keeps its last start time, so a hiccup keeps the
    // last snapshot on screen. A stop, restart, or another subscription is a
    // different runtime and starts from nothing.
    var runtimeChanged = runtimeKey !== previousRuntime
    var primaryChanged = configuredPrimaryGroup !== previousPrimaryGroup
    var exitChanged = exitRouteKey !== previousExitRoute
    if (runtimeChanged) forgetRuntime()
    if (!coreRunning) openConnections = []
    if (runtimeChanged || primaryChanged || exitChanged || !coreRunning) {
      if (_manualTrace || !coreRunning) cancelDelayTest()
      cancelTrace()
      clearTrace()
    }
    if (!coreRunning) {
      downloadRate = 0
      uploadRate = 0
      trafficHistory = []
    }
    if (panelOpen && apiReady && (!wasRunning || runtimeChanged || primaryChanged || exitChanged)) refreshTrace()
  }

  function clearTrace() {
    egressIp = ""
    egressIpv6 = ""
    egressLatency = 0
    hopTrace = Model.readEgress(null)
    traceFailed = false
    traceFailure = ""
  }

  function forgetRuntime() {
    cancelDelayTest()
    cancelTrace()
    applyGroups(null)
    openConnections = []
    applyTraffic(null)
  }

  // Everything the daemon said, for when there is no daemon to talk to.
  function forgetAll() {
    _statusKnown = false
    applyConnections(null)
    pendingDownloads = []
    streamErrors = ({})
    coreName = ""
    coreChoices = []
    coreState = link === "absent" ? "not-installed" : "unknown"
    coreDetail = ""
    activeSubscription = ""
    configuredPrimaryGroup = ""
    dnsDestination = ""
    mode = ""
    tunEnabled = false
    tunRedirect = false
    tailscaleEnabled = false
    tailscalePresent = false
    tailnetProxy = false
    subscriptionUpdates = true
    exits = []
    activeExit = ""
    exitFailClosed = true
    startedMs = 0
    routing = ({})
    subscriptions = []
    applyRules(null)
    forgetRuntime()
    clearTrace()
    traceTesting = false
    _traceQueued = false
    clearDesired()
  }

  function clearDesired() {
    _desiredCoreRunning = -1
    _desiredTunEnabled = -1
    _desiredTunRedirect = -1
    _desiredTailscaleEnabled = -1
    _desiredTailnetProxy = -1
    _desiredSubscriptionUpdates = -1
    _desiredExitFailClosed = -1
    _desiredActiveExit = null
    _desiredMode = ""
    _desiredDNSDestination = null
  }

  function applyGroups(data) {
    const wasLoaded = proxiesLoaded
    const previousGroup = primaryGroup
    const previousConfig = currentConfig
    const previousRevision = configRevision(previousConfig)
    var parsed = Model.readGroups(data)
    groups = parsed.groups
    configEntries = parsed.configs
    proxiesLoaded = data !== null
    if (data === null) {
      configTestResults = ({})
      groupTestedAt = ({})
      return
    }
    configTestResults = Model.currentResults(configTestResults, configEntries)
    const routeChanged = previousGroup !== primaryGroup || previousConfig !== currentConfig
      || previousRevision !== configRevision(currentConfig)
    if (routeChanged) {
      if (_manualTrace) cancelDelayTest()
      cancelTrace()
      clearTrace()
    }
    if (!wasLoaded || routeChanged || _traceQueued) refreshTrace()
  }

  function applyRules(data) {
    ruleSets = data && Array.isArray(data.rule_sets) ? data.rule_sets : []
    subRules = data && Array.isArray(data.sub_rules) ? data.sub_rules : []
    ruleState = Model.readRules(data)
  }

  function applyTraffic(data) {
    var traffic = Model.readTraffic(data)
    if (!traffic || !coreRunning) {
      downloadRate = 0
      uploadRate = 0
      trafficHistory = []
      return
    }
    downloadRate = traffic.down
    uploadRate = traffic.up
    var history = trafficHistory.slice(1 - trafficHistoryCap)
    history.push({ down: traffic.down, up: traffic.up })
    trafficHistory = history
  }

  function applyConnections(data) {
    var summary = data ? (data.summary || {}) : {}
    if (!data || connectionSummary.session !== summary.session || connectionSummary.cleared_at !== summary.cleared_at)
      resetConnectionHistory()
    connectionSummary = summary
    openConnectionCount = data ? data.open || 0 : 0
    openConnections = data ? Model.readConnections(data).items : []
    syncConnectionHistory()
  }

  function resetConnectionHistory() {
    _historyCall = 0
    _historyRevision = 0
    _historySnapshot = { before: 0, rows: [], clearedAt: 0 }
    connectionHistory = []
  }

  onConnectionViewChanged: {
    if (connectionView) syncConnectionHistory()
    else resetConnectionHistory()
  }

  function syncConnectionHistory() {
    if (!connectionView || !ready || !connectionSummary.session || _historyCall !== 0) return
    const snapshot = _historySnapshot
    if (!snapshot && _historyRevision >= connectionSummary.revision) return
    const session = connectionSummary.session
    const args = snapshot ? { session: session, before: snapshot.before, cleared_at: snapshot.clearedAt }
      : { session: session, since: _historyRevision }
    const callId = call("connections.history", args, function(page, error) {
      if (root._historyCall !== callId) return
      root._historyCall = 0
      if (error) {
        if (error.code !== "conflict") root.reportError(error, "conns")
        return
      }
      if (page.session !== root.connectionSummary.session) return
      if (page.reset) {
        root._historySnapshot = { before: 0, rows: [], clearedAt: 0 }
      } else {
        const rows = Model.readConnectionHistory(page.rows || [])
        if (snapshot) {
          // Keep the first batch's revision so updates during the read are replayed.
          if (snapshot.before === 0) {
            root._historyRevision = page.revision
            snapshot.clearedAt = page.cleared_at
          }
          for (const row of rows) snapshot.rows.push(row)
          snapshot.before = page.next || 0
          if (snapshot.before === 0) {
            root.connectionHistory = snapshot.rows
            root._historySnapshot = null
          }
        } else {
          const changes = Model.dict()
          for (const row of rows) changes[row.id] = row
          const current = root.connectionHistory.map(function(row) {
            const updated = changes[row.id]
            delete changes[row.id]
            return updated || row
          })
          const added = Object.values(changes).sort(function(a, b) { return b.id - a.id })
          root.connectionHistory = added.concat(current)
          root._historyRevision = page.revision
        }
      }
      root.syncConnectionHistory()
    })
    _historyCall = callId
  }

  property var _editDone: null

  function edit(args, done) {
    if (editor.running || _editDone !== null) return 0
    _editDone = done
    editor.command = ["/usr/bin/env", "OMIXORO_SOCKET=" + socketPath, cliPath].concat(args)
    editor.running = true
    return 1
  }

  Process {
    id: editor
    stdout: StdioCollector { id: editOutput; waitForEnd: true }
    stderr: StdioCollector { id: editError; waitForEnd: true }
    onExited: function(exitCode, exitStatus) {
      var done = root._editDone
      root._editDone = null
      if (!done) return
      if (exitCode !== 0 || exitStatus !== 0) {
        done(null, { code: "internal", message: editError.text.trim() || "Could not save settings" })
        return
      }
      let result
      try { result = JSON.parse(editOutput.text) } catch (error) {
        done(null, { code: "internal", message: "The CLI returned an invalid reply" })
        return
      }
      done(result, null)
    }
  }

  function toggleCore() {
    if (!streamsReady(["status"]) || !installed || _coreCall !== 0) return
    var desired = coreActive ? 0 : 1
    if (desired === 0) cancelDelayTest()
    _desiredCoreRunning = desired
    reportDone(desired === 1 ? "Starting the proxy…" : "Stopping the proxy…")
    _coreCall = call(desired === 1 ? "start" : "stop", null, function(result, error) {
      root._coreCall = 0
      root._desiredCoreRunning = -1
      if (error) return root.reportError(error, "core")
      root.reportDone("")
    })
    if (_coreCall === 0) {
      _desiredCoreRunning = -1
      actionStatus = ""
    }
  }

  function setCore(name) {
    if (busy || !streamsReady(["status"]) || coreChoices.indexOf(name) < 0) return
    pendingCore = name
    reportDone(name === coreName ? "Saving transport preference…" : "Switching transport to " + name + "…")
    _coreCall = edit(["set", "core", "--", name], function(result, error) {
      root._coreCall = 0
      root.pendingCore = ""
      if (error) return root.reportError(error, "core-select")
      root.reportDone("")
    })
    if (_coreCall === 0) {
      pendingCore = ""
      reportDone("")
    }
  }

  // Optimistic settings last until command completion; confirmed values arrive
  // on the status stream.
  function changeSetting(args, desired, pending, message, scope) {
    if (!streamsReady(["status"]) || _settingsCall !== 0 || _ruleCall !== 0 || pendingCore !== "") return false
    var idle = desired !== "" ? root[desired] : null
    if (desired !== "") root[desired] = pending
    reportDone(message || "")
    var key = Object.keys(args)[0]
    var names = { primary_group: "group", dns_destination: "dns-destination", tun_redirect: "tun-redirect", tailnet_proxy: "tailnet-proxy", subscription_updates: "subscription-updates", exit_fail_closed: "exit-fail-closed" }
    var value = typeof args[key] === "boolean" ? (args[key] ? "on" : "off") : args[key]
    _settingsCall = edit(["set", names[key] || key, "--", value], function(result, error) {
      root._settingsCall = 0
      if (desired !== "") root[desired] = idle
      if (error) return root.reportError(error, scope || "settings")
      root.reportDone("")
    })
    if (_settingsCall !== 0) return true
    if (desired !== "") root[desired] = idle
    actionStatus = ""
    return false
  }

  function setMode(next) {
    if (next === "" || next === effectiveMode) return
    changeSetting({ mode: next }, "_desiredMode", next)
  }

  function toggleTun() {
    var desired = tunActive ? 0 : 1
    changeSetting({ tun: desired === 1 }, "_desiredTunEnabled", desired,
      desired === 1 ? "Enabling TUN…" : "")
  }

  // The repair for a TUN that will not start, or that starts and carries
  // nothing: turning the redirect off drops to the stack that needs no firewall
  // rules.
  function toggleTunRedirect() {
    var desired = tunRedirectActive ? 0 : 1
    changeSetting({ tun_redirect: desired === 1 }, "_desiredTunRedirect", desired,
      desired === 1 ? "Enabling TUN acceleration…" : "Disabling TUN acceleration…")
  }

  function toggleTailscale() {
    if (!tailscalePresent) return
    var desired = tailscaleActive ? 0 : 1
    changeSetting({ tailscale: desired === 1 }, "_desiredTailscaleEnabled", desired,
      desired === 1 ? "Enabling Tailscale…" : "Disabling Tailscale…")
  }

  function toggleTailnetProxy() {
    if (!tailscalePresent) return
    var desired = tailnetProxyActive ? 0 : 1
    changeSetting({ tailnet_proxy: desired === 1 }, "_desiredTailnetProxy", desired,
      desired === 1 ? "Routing the tailnet through the proxy…" : "Routing the tailnet through Tailscale…")
  }

  function toggleSubscriptionUpdates() {
    var desired = subscriptionUpdatesActive ? 0 : 1
    changeSetting({ subscription_updates: desired === 1 }, "_desiredSubscriptionUpdates", desired)
  }

  function setDNSDestination(name) {
    changeSetting({ dns_destination: name }, "_desiredDNSDestination", name, "")
  }

  function setPrimaryGroup(name) {
    if (!streamsReady(["groups"]) || name === "") return
    changeSetting({ primary_group: name }, "", 0, "", "configs")
  }

  function toggleExitFailClosed() {
    var desired = exitFailClosedActive ? 0 : 1
    changeSetting({ exit_fail_closed: desired === 1 }, "_desiredExitFailClosed", desired)
  }

  function setActiveExit(name) {
    if (!streamsReady(["status"]) || _settingsCall !== 0 || _ruleCall !== 0 || pendingCore !== "") return false
    var target = name || ""
    if (target === effectiveActiveExit) return false
    _desiredActiveExit = target
    reportDone(target === "" ? "Clearing active exit…" : "Routing through " + target + "…")
    _settingsCall = edit(["exit", "use", "--", target === "" ? "none" : target], function(result, error) {
      root._settingsCall = 0
      root._desiredActiveExit = null
      if (error) return root.reportError(error, "configs")
      root.reportDone("")
    })
    if (_settingsCall !== 0) return true
    _desiredActiveExit = null
    actionStatus = ""
    return false
  }

  function saveExit(original, name, subscription, config, done) {
    if (!streamsReady(["status"]) || _settingsCall !== 0 || _ruleCall !== 0 || pendingCore !== "") return false
    reportDone((original ? "Updating exit " : "Adding exit ") + name + "…")
    var args = original ? ["exit", "update", "--", original] : ["exit", "add", "--"]
    _settingsCall = edit(args.concat([name, subscription, config]), function(result, error) {
      root._settingsCall = 0
      if (error) {
        root.reportError(error, "configs")
        if (done) done(false)
        return
      }
      root.reportDone("")
      if (done) done(true)
    })
    return _settingsCall !== 0
  }

  function removeExit(name) {
    if (!streamsReady(["status"]) || _settingsCall !== 0 || _ruleCall !== 0 || pendingCore !== "") return false
    reportDone("Removing exit " + name + "…")
    _settingsCall = edit(["exit", "remove", "--", name], function(result, error) {
      root._settingsCall = 0
      if (error) return root.reportError(error, "configs")
      root.reportDone("")
    })
    return _settingsCall !== 0
  }

  function loadSubscriptionConfigs(subscription, done) {
    if (!ready || !subscription) {
      if (done) done([], null)
      return 0
    }
    return call("subscriptions.configs", { name: subscription }, function(result, error) {
      if (error) {
        if (done) done([], error)
        return
      }
      if (done) done(Model.readSubscriptionConfigs(result), null)
    })
  }

  // Returns whether the write started; the form waits for `ruleAdded`.
  function addRule(type, value, target, params, index, category, enabled, newCategory) {
    if (!streamsReady(["rules", "groups"]) || _ruleCall !== 0 || _settingsCall !== 0) return false
    reportDone("")
    var args = ["rule", index > 0 ? "update" : "add", "--"]
    if (index > 0) args.push(String(index))
    args.push(type, value, target, params || "", category || "", enabled === false ? "false" : "true", newCategory || "")
    _ruleCall = edit(args, function(result, error) {
      root._ruleCall = 0
      if (error) return root.reportError(error, "rules")
      root.reportDone("")
      root.ruleAdded()
    })
    return _ruleCall !== 0
  }

  function ruleAction(args, done) {
    if (!streamsReady(["rules"]) || _ruleCall !== 0 || _settingsCall !== 0) return false
    reportDone("")
    _ruleCall = edit(["rule"].concat(args), function(result, error) {
      root._ruleCall = 0
      if (error) return root.reportError(error, "rules")
      if (done) done()
    })
    return _ruleCall !== 0
  }

  function moveRule(from, to) {
    ruleAction(["move", "--", String(from), String(to)], function() { root.ruleMoved(to) })
  }

  function moveRuleEntry(from, to, done) { ruleAction(["entry-move", "--", String(from), String(to)], done) }
  function removeRule(index) { ruleAction(["remove", "--", String(index)]) }
  function categoryAction(action, id, value, done) {
    var args = ["category", action, "--", id]
    if (value !== undefined) args.push(value)
    return ruleAction(args, done)
  }

  // One subscription action at a time. `target` is the subscription it acts
  // on, "" for an add, which names itself only once the download is back.
  function subscriptionCall(op, args, target, message) {
    if (!streamsReady(["subscriptions", "status"]) || _subCall !== 0) return
    pendingSubscription = target
    reportDone(message)
    _subCall = call(op, args, function(result, error) {
      root._subCall = 0
      root.pendingSubscription = ""
      if (error) return root.reportError(error, "sub:" + target)
      root.reportDone("")
    })
    if (_subCall === 0) {
      pendingSubscription = ""
      actionStatus = ""
    }
  }

  // The URL goes to the daemon and nowhere else: it usually carries a token,
  // and no list shows it again.
  function addSubscription(url) {
    subscriptionCall("subscriptions.add", { url: url }, "", "Fetching subscription…")
  }

  function decideDownload(id, allow) {
    call("downloads.respond", { id: id, allow: allow }, function(result, error) {
      if (error) root.reportError(error, "core")
    })
  }

  function updateSubscription(name) {
    if (name === "") return
    subscriptionCall("subscriptions.update", { name: name }, name, "Updating " + name + "…")
  }

  function activateSubscription(name) {
    if (name === "") return
    subscriptionCall("subscriptions.activate", { name: name }, name, "Activating " + name + "…")
  }

  function removeSubscription(name) {
    if (name === "") return
    subscriptionCall("subscriptions.remove", { name: name }, name, "")
  }

  // Only a selection spends the panel's one event-driven trace call.
  function selectConfig(group, config) {
    if (!groupsReady || _selectCall !== 0 || group === "" || config === "") return
    pendingConfig = config
    reportDone("")
    _selectCall = call("groups.select", { group: group, proxy: config }, function(result, error) {
      root._selectCall = 0
      root.pendingConfig = ""
      if (error) {
        root.reportError(error, "configs")
      } else {
        root.reportDone("")
      }
      root.runQueuedTrace()
    })
    if (_selectCall === 0) pendingConfig = ""
  }

  function configTestState(name) {
    if (name === currentConfig && traceTesting) return "testing"
    if (_testingConfigs.indexOf(name) >= 0) return "testing"
    var result = configTestResults[String(name)]
    return result ? String(result.state || "") : ""
  }

  function configTestFailure(name) {
    const result = configTestResults[name]
    return result && result.state === "failed" ? result.failure : ""
  }

  function configDelay(name) {
    var result = configTestResults[String(name)]
    if (result && result.state === "success") return Number(result.delay) || 0
    return Model.historyDelay(configEntries[String(name)])
  }

  function configRevision(name) {
    const entry = configEntries[String(name)]
    return entry ? entry.revision : ""
  }

  // Publish the whole batch once. Config rows then move straight from
  // "testing" to their final result without repainting one by one. A config
  // that changed while it was measured stays unknown.
  function finishConfigTests(delays, failures, revisions) {
    var next = Object.assign(Object.create(null), configTestResults)
    for (const name of Object.keys(delays)) {
      if (revisions[name] !== configRevision(name)) continue
      const delay = delays[name]
      next[name] = isFinite(delay) && delay > 0
        ? { state: "success", delay: delay, revision: revisions[name] }
        : { state: "failed", delay: 0, failure: failures[name] || "No latency measurement completed", revision: revisions[name] }
    }
    configTestResults = next
  }

  function runDelayTest(args, names) {
    const revisions = Object.create(null)
    for (const name of names) revisions[name] = configRevision(name)
    const id = call("delay.test", args, function(result, error) {
      if (root._delayCall !== id) return
      root._delayCall = 0
      root._testingConfigs = []
      if (error) return root.finishPingTest(error)
      const delays = Model.readDelays(result)
      root.finishConfigTests(delays, Model.readProbeFailures(result), revisions)
      const complete = names.every(function(name) { return delays[name] !== undefined })
      root.finishPingTest(complete ? null
        : { code: "core_failed", message: names.length === 1 && root._testingGroup === ""
          ? "No latency measurement completed" : "Latency test incomplete. Some configs were not measured." })
    })
    if (id === 0) return
    _delayCall = id
    _testingConfigs = names
  }

  function finishPingTest(error) {
    if (error) _groupTestError = error
    if (pingTestsRunning) return
    if (_groupTestError) {
      reportError(_groupTestError, "configs")
    } else if (_testingGroup !== "") {
      const tested = Object.assign({}, groupTestedAt)
      tested[_testingGroup] = Date.now()
      groupTestedAt = tested
    }
    _testingGroup = ""
    _groupTestError = null
  }

  function cancelProbe(id) {
    if (id === 0) return
    delete _pending[id]
    call("probe.cancel", { id: id })
  }

  function cancelTrace() {
    cancelProbe(_egressCall)
    _egressCall = 0
    _traceQueued = false
    traceTesting = false
  }

  function cancelDelayTest() {
    if (_manualTrace) cancelTrace()
    _manualTrace = false
    cancelProbe(_delayCall)
    _delayCall = 0
    _testingConfigs = []
    _testingGroup = ""
    _groupTestError = null
  }

  function testConfig(name) {
    if (!apiReady || !coreActive || !groupsReady || pingTestsRunning || pendingConfig !== "" || name === "") return
    if (errorScope === "configs") clearMessages()
    if (name === currentConfig && activeExit === "") {
      startManualTrace()
    } else {
      const group = Model.groupForConfig(groups, name)
      if (group !== "") runDelayTest({ group: group, proxies: [name] }, [name])
    }
  }

  function testGroup(name) {
    if (!apiReady || !coreActive || !groupsReady || pingTestsRunning || pendingConfig !== "" || name === "") return
    const group = Model.groupByName(groups, name)
    if (!group || group.all.length === 0) return
    if (errorScope === "configs") clearMessages()
    const selected = currentConfig
    const names = activeExit === "" ? group.all.filter(function(config) { return config !== selected }) : group.all
    const sharesEgress = names.length < group.all.length
    _testingGroup = name
    if (names.length > 0) runDelayTest({ group: name, except: sharesEgress ? selected : undefined }, names)
    if (sharesEgress) startManualTrace()
  }

  function startManualTrace() {
    if (!traceTesting) refreshTrace()
    if (_egressCall !== 0) _traceQueued = false
    _manualTrace = traceTesting
  }

  function closeConnections(args) {
    if (!apiReady || !streamsReady(["connections"]) || _closeCall !== 0) return
    _closeCall = call("connections.close", args, function(result, error) {
      root._closeCall = 0
      if (error) root.reportError(error, "conns")
    })
  }

  // A stack closes as one call. Half a stack is often already gone by the time
  // the row is activated, which the daemon does not count as a failure.
  function closeStack(stack) {
    var ids = stack ? stack.ids : null
    if (ids && ids.length > 0) closeConnections({ ids: ids.slice() })
  }

  function closeAllConnections() {
    closeConnections({ all: true })
  }

  function clearConnectionLog() {
    if (!streamsReady(["connections"]) || !connectionSummary.session || _clearLogCall !== 0) return
    _clearLogCall = call("connections.clear", null, function(result, error) {
      root._clearLogCall = 0
      if (error) root.reportError(error, "conns")
    })
  }

  Timer {
    id: statusClearTimer
    interval: 4000
    onTriggered: root.actionStatus = ""
  }
}
