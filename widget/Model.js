// Pure data helpers for the Omixoro panel. Everything here either reads a
// message from the daemon's socket, or formats a value for display; nothing
// touches QML types, so tests/model_test.js runs the same functions under node.

var RULE_TYPES = ["DOMAIN-SUFFIX", "DOMAIN", "DOMAIN-KEYWORD", "DOMAIN-WILDCARD", "DOMAIN-REGEX", "GEOSITE",
"IP-CIDR", "IP-CIDR6", "IP-SUFFIX", "GEOIP", "IP-ASN", "SRC-IP-CIDR", "SRC-IP-SUFFIX", "SRC-GEOIP", "SRC-IP-ASN",
"PROCESS-NAME", "PROCESS-PATH", "PROCESS-NAME-WILDCARD", "PROCESS-PATH-WILDCARD", "PROCESS-NAME-REGEX", "PROCESS-PATH-REGEX",
"UID", "DST-PORT", "SRC-PORT", "IN-PORT", "IN-TYPE", "IN-USER", "IN-NAME", "REMATCH-NAME", "NETWORK", "DSCP", "RULE-SET", "AND", "OR", "NOT", "SUB-RULE", "MATCH"]
var RULE_CATEGORIES = ["domains", "addresses", "applications", "ports", "inbound", "rule-sets", "logic", "other"]

function ruleCategory(type) {
  if (type.indexOf("DOMAIN") === 0 || type === "GEOSITE") return "domains"
  if (type.indexOf("IP") !== -1) return "addresses"
  if (type.indexOf("PROCESS") === 0 || type === "UID") return "applications"
  if (type.slice(-5) === "-PORT") return "ports"
  if (type.indexOf("IN-") === 0 || type === "REMATCH-NAME") return "inbound"
  if (type === "RULE-SET") return "rule-sets"
  if (["AND", "OR", "NOT", "SUB-RULE"].indexOf(type) !== -1) return "logic"
  return "other"
}

var MODES = ["rule", "global", "direct"]

function isSystemGroup(group) {
  return !!group && (group.system === true || text(group.name) === "GLOBAL")
}

function text(value) {
  return value === null || value === undefined ? "" : String(value)
}

function number(value, fallback) {
  var n = Number(value)
  return isFinite(n) ? n : (fallback === undefined ? 0 : fallback)
}

// A dictionary keyed by remote names, so a name like `__proto__` stays data.
function dict() {
  return Object.create(null)
}

function parseJson(raw, fallback) {
  var body = text(raw).trim()
  if (body === "") return fallback
  try {
    return JSON.parse(body)
  } catch (e) {
    return fallback
  }
}

// ---------------------------------------------------------------- daemon
//
// Everything below reads one decoded message from the daemon's socket (see
// internal/protocol) into the shapes the panel renders. A field the daemon left
// out or sent with the wrong type reads as empty rather than throwing.

function defaultStatus() {
  return {
    state: "unknown",
    coreName: "",
    coreChoices: [],
    detail: "",
    activeSubscription: "",
    primaryGroup: "",
    dnsDestination: "",
    mode: "",
    tunEnabled: false,
    tunRedirect: false,
    tailscaleEnabled: false,
    tailscalePresent: false,
    tailnetProxy: false,
    subscriptionUpdates: true,
    exits: [],
    activeExit: "",
    exitFailClosed: true,
    startedMs: 0,
    tunBypass: []
  }
}

function readExits(list) {
  if (!Array.isArray(list)) return []
  var out = []
  for (var i = 0; i < list.length; i++) {
    var entry = list[i]
    if (!entry || text(entry.name) === "") continue
    out.push({
      name: text(entry.name),
      subscription: text(entry.subscription),
      config: text(entry.config),
      available: entry.available === true,
      failClosed: entry.fail_closed === true,
      error: text(entry.error)
    })
  }
  return out
}

function protocolLabel(type) {
  var t = text(type)
  switch (t) {
  case "ss": return "Shadowsocks"
  case "ssr": return "SSR"
  case "vless": case "vmess": case "tuic": case "http": case "ssh": case "socks5":
    return t.toUpperCase()
  case "url-test": return "URL Test"
  case "load-balance": return "Load Balance"
  case "reject-drop": return "Reject Drop"
  case "wireguard": return "WireGuard"
  case "anytls": return "AnyTLS"
  default: return t === "" ? "" : t.charAt(0).toUpperCase() + t.slice(1)
  }
}

function readSubscriptionConfigs(data) {
  var list = data && typeof data === "object" ? data.configs : null
  if (!Array.isArray(list)) return []
  var out = []
  for (var i = 0; i < list.length; i++) {
    var entry = list[i]
    if (!entry || text(entry.name) === "") continue
    var type = text(entry.type)
    out.push({ name: text(entry.name), type: type, label: text(entry.label) || protocolLabel(type) })
  }
  return out
}

function readStatus(data) {
  if (!data || typeof data !== "object") return defaultStatus()
  return {
    state: text(data.state) || "unknown",
    coreName: text(data.core),
    coreChoices: Array.isArray(data.core_choices) ? data.core_choices.filter(function(name) {
      return name === "mihomo" || name === "xray"
    }) : [],
    detail: text(data.detail),
    activeSubscription: text(data.active_subscription),
    primaryGroup: text(data.primary_group),
    dnsDestination: text(data.dns_destination),
    mode: text(data.mode).toLowerCase(),
    tunEnabled: data.tun === true,
    tunRedirect: data.tun_redirect === true,
    tailscaleEnabled: data.tailscale === true,
    tailscalePresent: data.tailscale_present === true,
    tailnetProxy: data.tailnet_proxy === true,
    subscriptionUpdates: data.subscription_updates !== false,
    exits: readExits(data.exits),
    activeExit: text(data.active_exit),
    exitFailClosed: data.exit_fail_closed !== false,
    startedMs: number(data.started_at, 0),
    tunBypass: Array.isArray(data.tun_bypass)
      ? data.tun_bypass.filter(function(cidr) { return typeof cidr === "string" }) : []
  }
}

// What the rule tester needs to know about TUN: whether it routes this
// machine's traffic at all, and the address space it routes around.
function statusRouting(status) {
  var running = !!status && (status.state === "on" || status.state === "degraded")
  return {
    tunEnabled: running && status.tunEnabled === true,
    tunAutoRoute: true,
    routeExcludeAddresses: status && status.tunBypass ? status.tunBypass.slice() : []
  }
}

function stateLabel(state) {
  if (state === "on") return "On"
  if (state === "degraded") return "Degraded"
  if (state === "starting") return "Starting"
  if (state === "stopped") return "Off"
  if (state === "not-installed") return "Not installed"
  return "Unknown"
}

// A package version as people read it: the first build of a release is just
// the release, and a rebuild keeps its revision, so 1.1.0-1 reads 1.1.0.
function releaseLabel(version) {
  return String(version).replace(/-1$/, "")
}

// A failed call's error, as panel copy. The daemon's messages are written for
// people; the code is the fallback when one arrives without a message.
function daemonError(error) {
  if (!error || typeof error !== "object") return "The core did not answer"
  var message = text(error.message).replace(/\s+/g, " ").trim()
  if (message !== "") return message
  switch (text(error.code)) {
  case "not_running": return "The proxy is not running"
  case "not_found": return "Not found"
  case "fetch_failed": return "Subscription fetch failed"
  case "rejected": return "The subscription is not usable"
  case "busy": return "The core is busy"
  case "forbidden": return "This account does not own Omixoro"
  default: return "The core refused the change"
  }
}

function readSubscriptions(data) {
  var list = data && typeof data === "object" ? data.subscriptions : null
  if (!Array.isArray(list)) return []
  var out = []
  for (var i = 0; i < list.length; i++) {
    var entry = readSubscription(list[i])
    if (entry) out.push(entry)
  }
  return out
}

function readSubscription(entry) {
  if (!entry || text(entry.name) === "") return null
  return {
    name: text(entry.name),
    updatedAt: number(entry.updated_at, 0),
    upload: optionalNumber(entry.upload),
    download: optionalNumber(entry.download),
    total: optionalNumber(entry.total),
    expire: optionalNumber(entry.expire),
    active: entry.active === true,
    nextUpdate: number(entry.next_update, 0),
    error: text(entry.error)
  }
}

function optionalNumber(value) {
  return value === null || value === undefined ? null : number(value, null)
}

// What a subscription has spent of its quota and when it expires, for the
// line under its name. `fraction` is -1 when the provider states no quota.
function subscriptionUsage(sub) {
  var out = { fraction: -1, text: "" }
  if (!sub) return out
  var parts = []
  var used = number(sub.upload, 0) + number(sub.download, 0)
  var total = number(sub.total, 0)
  if (sub.total !== null && sub.total !== undefined && total > 0) {
    out.fraction = Math.max(0, Math.min(1, used / total))
    parts.push(formatBytes(used) + " of " + formatBytes(total))
  } else if (used > 0) {
    parts.push(formatBytes(used) + " used")
  }
  if (sub.expire !== null && sub.expire !== undefined && number(sub.expire, 0) > 0) {
    parts.push("expires " + formatDate(number(sub.expire, 0) * 1000))
  }
  out.text = parts.length > 0 ? parts.join(" · ") : "no quota reported"
  return out
}

// Saved user rules keep their 1-based removal index even when inactive;
// only effective rules participate in routing tests.
function readRules(data) {
  var list = data && typeof data === "object" ? data.rules : null
  var out = { own: [], injected: [], subscription: [], effective: [], document: [],
    omixoroDisabled: !!data && data.omihomo_disabled === true, subscriptionDisabled: !!data && data.subscription_disabled === true }
  if (!Array.isArray(list)) return out
  for (var i = 0; i < list.length; i++) {
    var entry = list[i]
    if (!entry || typeof entry !== "object") continue
    var rule = { type: text(entry.type), value: text(entry.value), target: text(entry.target),
      params: text(entry.params), inactive: entry.inactive === true, disabled: entry.disabled === true,
      category: text(entry.category), unreachable: entry.unreachable === true, inactiveReason: text(entry.inactive_reason) }
    var source = text(entry.source)
    if (source === "user") {
      rule.index = number(entry.index, out.own.length + 1)
      rule.rule = rule.type + "," + rule.value + "," + rule.target
      out.own.push(rule)
    } else if (source === "omihomo") {
      out.injected.push(rule)
    } else {
      out.subscription.push(rule)
    }
    if (!rule.inactive) {
      var target = text(entry.effective_target)
      out.effective.push(target ? Object.assign({}, rule, { target: target }) : rule)
    }
  }
  out.document = Array.isArray(data.entries) ? data.entries : out.own
  return out
}

function rulePresentation(state, expanded, subscription) {
  var categories = [], rows = [], own = 0, effective = 0
  function addRule(rule, kind, top) {
    var i = kind === "own" ? own++ : rows.length
    rows.push({ kind: kind, s: kind === "own" ? "rule" : "readonlyRule", i: i, rule: rule, top: top,
      eff: rule.inactive ? -1 : effective++ })
  }
  function addCategory(category) {
    categories.push(category)
    rows.push({ kind: "category", s: "category", i: categories.length - 1, category: category })
    category.rules.forEach(function(rule) {
      if (expanded[category.id]) addRule(rule, category.own ? "own" : "readonly", category.top || 0)
      else { if (category.own) own++; if (!rule.inactive) effective++ }
    })
  }
  state.document.forEach(function(entry, i) {
    if (entry.category) addCategory({ id: entry.category.id, name: entry.category.name, disabled: entry.disabled === true,
      rules: state.own.filter(function(r) { return r.category === entry.category.id }), top: i + 1, own: true })
    else if (state.own[own]) addRule(state.own[own], "own", i + 1)
  })
  addCategory({ id: "omixoro", name: "Tailscale", disabled: state.omixoroDisabled, rules: state.injected, own: false })
  addCategory({ id: "subscription", name: subscription || "Subscription", disabled: state.subscriptionDisabled, rules: state.subscription, own: false })
  return { categories: categories, rows: rows }
}

function filterChoices(choices, query) {
  var needle = query.trim().toLowerCase()
  var matches = choices.filter(function(choice) { return choice.label.toLowerCase().indexOf(needle) !== -1 })
  return matches.filter(function(choice) { return choice.label.toLowerCase() === needle })
    .concat(matches.filter(function(choice) { return choice.label.toLowerCase() !== needle }))
}

function validateRule(type, value, target) {
  if (text(target) === "") return "Pick a target"
  if (RULE_TYPES.indexOf(type) === -1) return "Unsupported rule type"
  var v = text(value).trim()
  if (type === "MATCH") return v === "" ? "" : "MATCH takes no value"
  if (v === "") return "Value is required"
  if (v.length > 4096 || /[\x00-\x1f\x7f]/.test(v)) return "Value is too long or contains control characters"
  if (target.indexOf(",") !== -1) return "No commas in targets"
  if (v.indexOf(",") !== -1 && ["AND", "OR", "NOT", "SUB-RULE"].indexOf(type) === -1 && type.indexOf("REGEX") === -1) return "No commas"
  if (type.indexOf("CIDR") !== -1) return isCidr(v) ? "" : "Not a valid CIDR"
  if (type.indexOf("DOMAIN") === 0 && type.indexOf("REGEX") === -1) return /[\s/]/.test(v) ? "No spaces or slashes" : ""
  return ""
}

function isCidr(value) {
  var v = text(value)
  var v4 = v.match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\/(\d{1,2})$/)
  if (v4) {
    for (var i = 1; i <= 4; i++) if (number(v4[i], 256) > 255) return false
    return number(v4[5], 33) <= 32
  }
  var v6 = v.match(/^([0-9A-Fa-f:]+)\/(\d{1,3})$/)
  if (!v6) return false
  return v6[1].indexOf(":") !== -1 && number(v6[2], 129) <= 128
}

// `groups.list` and the `groups` stream: the running config's groups in its
// own order, each with its members. Members become the group's `all` list,
// and each member's last delay its config entry, the shape the configs view
// draws from.
function readGroups(data) {
  var list = data && typeof data === "object" ? data.groups : null
  var groups = []
  var configs = dict()
  if (!Array.isArray(list)) return { groups: groups, configs: configs }
  for (var i = 0; i < list.length; i++) {
    var group = readGroup(list[i])
    if (!group) continue
    groups.push(group)
    var members = Array.isArray(list[i].members) ? list[i].members : []
    for (var j = 0; j < members.length; j++) {
      var member = members[j]
      if (!member || text(member.name) === "") continue
      var delay = number(member.delay, 0)
      configs[text(member.name)] = {
        name: text(member.name),
        type: text(member.type),
        label: text(member.label),
        revision: text(member.revision),
        alive: member.alive === true,
        history: delay > 0 ? [{ delay: delay }] : []
      }
    }
  }
  return { groups: groups, configs: configs }
}

function readGroup(entry) {
  if (!entry || typeof entry !== "object" || text(entry.name) === "") return null
  var members = Array.isArray(entry.members) ? entry.members : []
  var all = []
  for (var i = 0; i < members.length; i++) {
    if (members[i] && text(members[i].name) !== "") all.push(text(members[i].name))
  }
  return {
    name: text(entry.name),
    type: text(entry.type),
    now: text(entry.now),
    all: all,
    selectable: entry.selectable === true,
    system: text(entry.name) === "GLOBAL"
  }
}

// Everything a rule can send traffic to, as dropdown options: the built-ins,
// then the groups, then every config the groups list, once each. A name with a
// comma cannot be written into a rule, so it is left out.
function ruleTargets(groups, exits) {
  var out = [{ value: "DIRECT", label: "DIRECT", description: "built-in" },
    { value: "REJECT", label: "REJECT", description: "built-in" }]
  var seen = new Set(["DIRECT", "REJECT"])
  var i
  function add(name, description) {
    if (seen.has(name) || name.indexOf(",") !== -1) return
    seen.add(name)
    out.push({ value: name, label: name, description: description })
  }
  var exitList = Array.isArray(exits) ? exits : []
  for (i = 0; i < exitList.length; i++) {
    var ex = exitList[i]
    var desc = ex.available ? "exit" : (ex.failClosed ? "exit · fail-closed" : "exit · unavailable")
    add(text(ex.name), desc)
  }
  for (i = 0; i < groups.length; i++) add(text(groups[i].name), "group")
  for (i = 0; i < groups.length; i++) {
    var all = groups[i].all || []
    for (var j = 0; j < all.length; j++) add(text(all[j]), "config")
  }
  return out
}

function dnsDestinations(groups, configured, exits) {
  var out = [{ value: "", label: "Follow primary group" }]
  var seen = new Set(["", "GLOBAL", "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE"])
  function add(name) {
    if (seen.has(name)) return
    seen.add(name)
    out.push({ value: name, label: name })
  }
  var exitList = Array.isArray(exits) ? exits : []
  for (var e = 0; e < exitList.length; e++) {
    if (exitList[e].available || exitList[e].failClosed) add(text(exitList[e].name))
  }
  for (var i = 0; i < groups.length; i++) {
    if (!isSystemGroup(groups[i])) add(text(groups[i].name))
    var all = groups[i].all || []
    for (var j = 0; j < all.length; j++) add(text(all[j]))
  }
  if (configured !== "" && !seen.has(configured))
    out.push({ value: configured, label: configured + " (unavailable)" })
  return out
}

function userGroups(groups) {
  var visible = []
  for (var i = 0; i < groups.length; i++) {
    if (!isSystemGroup(groups[i])) visible.push(groups[i])
  }
  return visible
}

// GLOBAL is runtime plumbing, never a primary group. A stale explicit setting
// falls through to the same subscription-owned default as an empty setting.
function primaryGroupName(groups, configured) {
  var wanted = text(configured)
  var i
  for (i = 0; i < groups.length; i++) {
    if (groups[i].name === wanted && !isSystemGroup(groups[i])) return wanted
  }
  for (i = 0; i < groups.length; i++) {
    if (groups[i].selectable && !isSystemGroup(groups[i])) return groups[i].name
  }
  for (i = 0; i < groups.length; i++) {
    if (!isSystemGroup(groups[i])) return groups[i].name
  }
  return ""
}

function groupByName(groups, name) {
  for (var i = 0; i < groups.length; i++) if (groups[i].name === text(name)) return groups[i]
  return null
}

function groupForConfig(groups, name) {
  var wanted = text(name)
  for (var i = 0; i < groups.length; i++) {
    var all = groups[i] && groups[i].all
    if (!all || typeof all.length !== "number") continue
    for (var j = 0; j < all.length; j++) {
      if (text(all[j]) === wanted) return text(groups[i].name)
    }
  }
  return ""
}

// Zero means the config has never been tested.
function historyDelay(entry) {
  if (!entry || !entry.history || typeof entry.history.length !== "number") return 0
  var last = entry.history[entry.history.length - 1]
  return last ? number(last.delay, 0) : 0
}

// The test results that still describe their config, or `results` itself when
// all do: a result measured under another revision of it, or for a config that
// is gone, is unknown again.
function currentResults(results, configs) {
  var out = dict()
  var dropped = false
  for (var name in results) {
    var entry = configs[name]
    if (entry && entry.revision === text(results[name].revision)) out[name] = results[name]
    else dropped = true
  }
  return dropped ? out : results
}

// `delay.test` maps each tested config to its delay; 0 is a failed test.
function readDelays(data) {
  var delays = data && typeof data === "object" ? data.delays : null
  var out = dict()
  if (!delays || typeof delays !== "object") return out
  for (var name in delays) out[name] = number(delays[name], 0)
  return out
}

function readProbeFailures(data) {
  const failures = data && typeof data === "object" ? data.failures : null
  const out = dict()
  if (!failures || typeof failures !== "object") return out
  for (const name of Object.keys(failures)) out[name] = text(failures[name])
  return out
}

function readTraffic(data) {
  if (!data || typeof data !== "object") return null
  if (data.up === undefined && data.down === undefined) return null
  return { up: number(data.up, 0), down: number(data.down, 0) }
}

// `egress.check` measures the route through the proxy: where traffic leaves
// it, and the round trip.
function readEgress(data) {
  if (!data || typeof data !== "object") return { ip: "", ipv6: "", latency: 0, failure: "" }
  return { ip: text(data.ip), ipv6: text(data.ipv6), latency: Math.round(number(data.latency, 0)), failure: text(data.failure) }
}

function readConnections(data, nowMs) {
  var now = number(nowMs, Date.now())
  var out = { downloadTotal: 0, uploadTotal: 0, items: [] }
  if (!data || typeof data !== "object") return out
  out.downloadTotal = number(data.download_total, 0)
  out.uploadTotal = number(data.upload_total, 0)
  var list = data.connections
  if (!Array.isArray(list)) return out
  for (var i = 0; i < list.length; i++) {
    var entry = list[i]
    if (!entry || typeof entry !== "object") continue
    var started = number(entry.started_at, 0)
    out.items.push({
      id: text(entry.id),
      host: connectionHost(entry),
      network: text(entry.network).toUpperCase(),
      process: baseName(entry.process) || (text(entry.inbound) === "inner" ? "mixray" : ""),
      inbound: text(entry.inbound),
      processStatus: text(entry.process_status),
      processReason: text(entry.process_reason),
      chain: text(entry.chain),
      hop: text(entry.hop),
      rule: text(entry.rule),
      upload: number(entry.upload, 0),
      download: number(entry.download, 0),
      startMs: started > 0 ? started : now,
      open: true
    })
  }
  return out
}

function stackConnections(list) {
  var byKey = dict()
  var stacks = []
  for (var i = 0; i < list.length; i++) {
    var entry = list[i]
    var key = JSON.stringify([entry.process, entry.host, entry.network, entry.chain, entry.hop, entry.rule,
      entry.inbound, entry.processStatus, entry.processReason])
    var stack = byKey[key]
    if (!stack) {
      stack = Object.assign({}, entry, { key: key, count: 0, upload: 0, download: 0, ids: [] })
      byKey[key] = stack
      stacks.push(stack)
    }
    stack.count++
    stack.upload += entry.upload
    stack.download += entry.download
    stack.ids.push(entry.id)
    if (entry.startMs < stack.startMs) stack.startMs = entry.startMs
  }
  return stacks.sort(function(a, b) { return b.startMs - a.startMs })
}

function readConnectionHistory(rows) {
  return rows.map(function(row) {
    return { key: "history:" + row.id, id: row.id, host: row.destination, process: row.process,
      inbound: text(row.inbound), processStatus: text(row.process_status), processReason: text(row.process_reason),
      network: text(row.network).toUpperCase(), chain: row.outbound, hop: text(row.hop), rule: row.rule, blocked: row.blocked,
      open: false, count: row.count, upload: row.upload, download: row.download, closedAtMs: row.last_at }
  })
}

function processDiagnostic(entry) {
  switch (entry.processStatus) {
  case "internal": return "Internal traffic"
  case "no_local_socket": return "No local socket metadata"
  case "lookup_failed":
    switch (entry.processReason) {
    case "socket_not_found": return "Local socket not found"
    case "ambiguous_socket": return "Multiple local sockets match"
    case "owner_unavailable": return "Socket owner unavailable"
    case "permission_denied": return "Process lookup denied"
    case "timeout": return "Process lookup timed out"
    default: return "Process lookup failed"
    }
  default: return ""
  }
}

function connectionHost(entry) {
  var host = text(entry.host)
  if (host === "") host = text(entry.destination_ip)
  var port = number(entry.destination_port, 0) > 0 ? text(entry.destination_port) : ""
  if (host === "") return port === "" ? "unknown" : ":" + port
  return port === "" ? host : host + ":" + port
}

function baseName(path) {
  var parts = text(path).split("/")
  return text(parts[parts.length - 1])
}

// ---------------------------------------------------------------- rule tester

var PRIVATE_CIDRS = ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8",
  "169.254.0.0/16", "100.64.0.0/10"]

function ruleQueryHost(query) {
  return text(query).trim().toLowerCase()
    .replace(/^[a-z][a-z0-9+.-]*:\/\//, "")
    .replace(/^[^@/]*@/, "")
    .replace(/[/?#].*$/, "")
    .replace(/:\d+$/, "")
    .replace(/\.$/, "")
}

function ipv4Number(value) {
  var m = text(value).match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/)
  if (!m) return null
  var n = 0
  for (var i = 1; i <= 4; i++) {
    var octet = number(m[i], 256)
    if (octet > 255) return null
    n = n * 256 + octet
  }
  return n
}

function inIpv4Cidr(ip, cidr) {
  var parts = text(cidr).split("/")
  var base = ipv4Number(parts[0])
  var bits = parts.length > 1 ? number(parts[1], -1) : 32
  if (base === null || bits < 0 || bits > 32 || bits !== Math.floor(bits)) return false
  var size = Math.pow(2, 32 - bits)
  return Math.floor(ip / size) === Math.floor(base / size)
}

// One rule against one host: "hit", "miss", or "unknown" when the answer
// depends on something a host string cannot tell — a rule set, a geo database,
// the process, or a DNS lookup that only the core would make.
function ruleVerdict(rule, host) {
  if (text(rule.params).split(" ").indexOf("src") !== -1) return "unknown"
  var type = text(rule && rule.type).toUpperCase()
  var value = text(rule && rule.value).toLowerCase()
  var ip = ipv4Number(host)
  switch (type) {
  case "MATCH":
  case "FINAL":
    return "hit"
  case "DOMAIN":
    return ip === null ? (host === value ? "hit" : "miss") : "miss"
  case "DOMAIN-SUFFIX":
    if (ip !== null) return "miss"
    return host === value || host.slice(-(value.length + 1)) === "." + value ? "hit" : "miss"
  case "DOMAIN-KEYWORD":
    return ip === null && host.indexOf(value) !== -1 ? "hit" : "miss"
  case "IP-CIDR":
  case "IP-CIDR6":
    if (ip === null) return "unknown"
    return type === "IP-CIDR" && inIpv4Cidr(ip, value) ? "hit" : "miss"
  case "GEOIP":
    if (ip === null) return "unknown"
    if (value === "private" || value === "lan") {
      for (var i = 0; i < PRIVATE_CIDRS.length; i++) if (inIpv4Cidr(ip, PRIVATE_CIDRS[i])) return "hit"
      return "miss"
    }
    return "unknown"
  }
  return "unknown"
}

/** Checks active IPv4 TUN exclusions, then reports the first locally evaluable rule hit. */
function testRules(rules, query, routing) {
  var host = ruleQueryHost(query)
  var out = { host: host, hit: -1, verdicts: [], unknown: 0, certain: false,
    bypassed: false, bypassCidr: "" }
  if (host === "") return out
  var ip = ipv4Number(host)
  if (ip !== null && routing && routing.tunEnabled && routing.tunAutoRoute) {
    var excludes = routing.routeExcludeAddresses || []
    for (var j = 0; j < excludes.length; j++) {
      if (inIpv4Cidr(ip, excludes[j])) {
        out.bypassed = true
        out.bypassCidr = excludes[j]
        out.certain = true
        return out
      }
    }
  }
  var list = rules && typeof rules.length === "number" ? rules : []
  for (var i = 0; i < list.length; i++) {
    var verdict = ruleVerdict(list[i], host)
    out.verdicts.push(verdict)
    if (verdict === "hit") {
      out.hit = i
      out.certain = out.unknown === 0
      return out
    }
    if (verdict === "unknown") out.unknown++
  }
  return out
}

// How many rules send traffic to each target, largest first.
function ruleTargetTally(rules) {
  var list = rules && typeof rules.length === "number" ? rules : []
  var counts = dict()
  var order = []
  for (var i = 0; i < list.length; i++) {
    var target = text(list[i].target)
    if (target === "") continue
    if (counts[target] === undefined) {
      counts[target] = 0
      order.push(target)
    }
    counts[target]++
  }
  var out = []
  for (var j = 0; j < order.length; j++) out.push({ target: order[j], count: counts[order[j]] })
  out.sort(function(a, b) { return b.count - a.count })
  return out
}

function connectionFlows(flows) {
  var bySource = dict()
  var byHop = dict()
  var byTarget = dict()
  var links = flows.map(function(flow) {
    var source = flow.process || ""
    var target = flow.outbound || ""
    var hop = text(flow.hop)
    bySource[source] = (bySource[source] || 0) + flow.bytes
    if (hop !== "") byHop[hop] = (byHop[hop] || 0) + flow.bytes
    byTarget[target] = (byTarget[target] || 0) + flow.bytes
    return { source: source, hop: hop, target: target, bytes: flow.bytes }
  })
  function nodes(totals) {
    return Object.keys(totals).map(function(name) { return { name: name, bytes: totals[name] } })
      .sort(function(a, b) { return b.bytes - a.bytes })
  }
  links.sort(function(a, b) { return b.bytes - a.bytes })
  return { sources: nodes(bySource), hops: nodes(byHop), targets: nodes(byTarget), links: links }
}

// ---------------------------------------------------------------- formatting

function formatBytes(bytes) {
  var n = number(bytes, 0)
  if (n < 1000) return Math.round(n) + " B"
  var units = ["kB", "MB", "GB", "TB", "PB"]
  var value = n
  var unit = -1
  while (value >= 1000 && unit < units.length - 1) {
    value /= 1000
    unit++
  }
  return (value >= 100 ? Math.round(value) : Math.round(value * 10) / 10) + " " + units[unit]
}

function formatRate(bytesPerSecond) {
  return formatBytes(bytesPerSecond) + "/s"
}

function formatDuration(ms) {
  var seconds = Math.floor(number(ms, 0) / 1000)
  if (seconds < 60) return seconds + "s"
  var minutes = Math.floor(seconds / 60)
  if (minutes < 60) return minutes + "m"
  var hours = Math.floor(minutes / 60)
  if (hours < 24) return hours + "h " + (minutes % 60) + "m"
  return Math.floor(hours / 24) + "d " + (hours % 24) + "h"
}

// The fastest and slowest measured delays; untested configs are left out.
function delaySpan(delays) {
  var span = { low: 0, high: 0 }
  for (var i = 0; i < delays.length; i++) {
    var n = number(delays[i], 0)
    if (n <= 0) continue
    if (span.low === 0 || n < span.low) span.low = n
    if (n > span.high) span.high = n
  }
  return span
}

// Where a delay sits within `span`, from 0 for the fastest to 1 for the slowest.
function delayHeat(ms, span) {
  var n = number(ms, 0)
  if (n <= 0 || span.high <= span.low) return 0
  return Math.max(0, Math.min(1, (n - span.low) / (span.high - span.low)))
}

function formatDelay(ms) {
  var n = number(ms, 0)
  return n > 0 ? n + " ms" : "—"
}

var MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"]

function formatDate(ms) {
  var n = number(ms, 0)
  if (n <= 0) return ""
  var date = new Date(n)
  return date.getDate() + " " + MONTHS[date.getMonth()]
}

// How long ago a unix-milliseconds time was; empty for 0, which the daemon
// sends for "never".
function relativeTime(ms, nowMs) {
  var then = number(ms, 0)
  if (then <= 0) return ""
  return relativeSince(then, nowMs)
}

function relativeSince(thenMs, nowMs) {
  var delta = number(nowMs, Date.now()) - number(thenMs, 0)
  if (delta < 0) return "just now"
  var minutes = Math.floor(delta / 60000)
  if (minutes < 1) return "just now"
  if (minutes < 60) return minutes + "m ago"
  var hours = Math.floor(minutes / 60)
  if (hours < 24) return hours + "h ago"
  return Math.floor(hours / 24) + "d ago"
}

// Case-insensitive substring match, so the config filter behaves like every
// other filter in the shell.
function filterNames(names, query) {
  var needle = text(query).trim().toLowerCase()
  if (needle === "") return names.slice()
  var out = []
  for (var i = 0; i < names.length; i++) {
    if (text(names[i]).toLowerCase().indexOf(needle) !== -1) out.push(names[i])
  }
  return out
}

// One emoji as a reader sees it: a flag (two regional indicators), or a
// pictograph with its variation selector, skin tone, tag sequence (subdivision
// flags), and any zero-width-joined pictographs after it.
var PICTOGRAPH = "(?:\\uD83C[\\uDF00-\\uDFFF]|\\uD83D[\\uDC00-\\uDFFF]|\\uD83E[\\uDD00-\\uDFFF]|[\\u2600-\\u27BF])\\uFE0F?(?:\\uD83C[\\uDFFB-\\uDFFF])?"
var EMOJI = "(?:(?:\\uD83C[\\uDDE6-\\uDDFF]){2}|" + PICTOGRAPH + "(?:\\uDB40[\\uDC20-\\uDC7F])*(?:\\u200D" + PICTOGRAPH + ")*)"
var EMOJI_ALL = new RegExp(EMOJI, "g")

function nameParts(name) {
  var value = text(name)
  var parts = []
  var end = 0
  var match
  EMOJI_ALL.lastIndex = 0
  while ((match = EMOJI_ALL.exec(value)) !== null) {
    if (match.index > end) parts.push({ text: value.slice(end, match.index), emoji: false })
    parts.push({ text: match[0], emoji: true })
    end = EMOJI_ALL.lastIndex
  }
  if (end < value.length) parts.push({ text: value.slice(end), emoji: false })
  return parts
}

// A file-name-safe key for one emoji: its code points in hex, e.g. "1f1ef-1f1f5".
function emojiKey(emoji) {
  var s = text(emoji)
  var out = []
  for (var i = 0; i < s.length; i++) {
    var c = s.charCodeAt(i)
    if (c >= 0xD800 && c <= 0xDBFF && i + 1 < s.length) {
      c = (c - 0xD800) * 0x400 + (s.charCodeAt(i + 1) - 0xDC00) + 0x10000
      i++
    }
    out.push(c.toString(16))
  }
  return out.join("-")
}

if (typeof module !== "undefined") {
  module.exports = {
    RULE_TYPES: RULE_TYPES,
    RULE_CATEGORIES: RULE_CATEGORIES, ruleCategory: ruleCategory,
    MODES: MODES,
    isSystemGroup: isSystemGroup,
    text: text,
    number: number,
    dict: dict,
    parseJson: parseJson,
    defaultStatus: defaultStatus,
    readStatus: readStatus,
    statusRouting: statusRouting,
    stateLabel: stateLabel,
    releaseLabel: releaseLabel,
    daemonError: daemonError,
    readSubscriptions: readSubscriptions,
    readSubscription: readSubscription,
    subscriptionUsage: subscriptionUsage,
    readRules: readRules, rulePresentation: rulePresentation, filterChoices: filterChoices,
    validateRule: validateRule,
    isCidr: isCidr,
    readGroups: readGroups,
    ruleTargets: ruleTargets,
    userGroups: userGroups,
    dnsDestinations: dnsDestinations,
    primaryGroupName: primaryGroupName,
    groupByName: groupByName,
    groupForConfig: groupForConfig,
    historyDelay: historyDelay,
    readDelays: readDelays,
    readProbeFailures: readProbeFailures,
    currentResults: currentResults,
    readTraffic: readTraffic,
    readEgress: readEgress,
    readConnections: readConnections,
    readConnectionHistory: readConnectionHistory,
    processDiagnostic: processDiagnostic,
    stackConnections: stackConnections,
    connectionHost: connectionHost,
    baseName: baseName,
    ruleQueryHost: ruleQueryHost,
    ipv4Number: ipv4Number,
    inIpv4Cidr: inIpv4Cidr,
    ruleVerdict: ruleVerdict,
    testRules: testRules,
    ruleTargetTally: ruleTargetTally,
    connectionFlows: connectionFlows,
    formatBytes: formatBytes,
    formatRate: formatRate,
    formatDuration: formatDuration,
    delaySpan: delaySpan,
    delayHeat: delayHeat,
    formatDelay: formatDelay,
    formatDate: formatDate,
    relativeTime: relativeTime,
    relativeSince: relativeSince,
    filterNames: filterNames,
    nameParts: nameParts,
    emojiKey: emojiKey
  }
}
