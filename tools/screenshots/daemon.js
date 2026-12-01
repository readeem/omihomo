#!/usr/bin/env node
// Stands in for the omihomo daemon while the panel is captured or driven: it
// speaks the socket protocol (internal/protocol), starts from data/, and keeps
// the panel's changes in memory. Nothing leaves the machine, and the live core
// and its state are never touched.
//
//   daemon.js SOCKET DATA_DIR STARTED_UNIX_SECONDS [--after FIFO]
//
// With --after it is a core not yet installed: it listens, with a fresh
// runtime, only once a line arrives on FIFO.
"use strict"

const fs = require("node:fs")
const net = require("node:net")
const path = require("node:path")

const [socketPath, data, started, after, fifo] = process.argv.slice(2)
if (after === "--after") fs.readFileSync(fifo)
const read = (name) => fs.readFileSync(path.join(data, name), "utf8")
const json = (name) => JSON.parse(read(name))
const lines = (name) => read(name).split("\n").filter((line) => line !== "").map((line) => JSON.parse(line))

const status = {
  core: "mihomo", core_choices: ["mihomo", "xray"],
  subscription_updates: true, state: "on", detail: "", active_subscription: "Aerowave", ...json("settings/settings.json"),
  tailscale_present: true, started_at: after === "--after" ? Date.now() : Number(started) * 1000,
  tun_bypass: ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10"]
}
let userRules = json("settings/rules.json")
const runtimeRules = json("rules.json").rules
const groups = json("groups.json")
const targets = new Set(["DIRECT", "REJECT", "REJECT-DROP"].concat(
  groups.groups.flatMap((group) => [group.name].concat(group.members.map((member) => member.name)))))
const delays = json("group-delay.json").delays
let subscriptions = json("subscriptions.json").map(({ updated_ago, ...sub }) =>
  ({ ...sub, updated_at: Date.now() - updated_ago * 1000 }))
const traffic = lines("traffic.jsonl")
const loadedAt = Date.now()
const allConnections = lines("connections.jsonl").map(c => ({ process_status: "resolved", ...c }))
const running = () => status.state !== "stopped"

const closed = new Set(allConnections.filter(c => c.closes).map(c => c.id))
const cleared = new Set()
let logRevision = closed.size + 1
let logClearedAt = 0
const blocked = [{ id: 1, destination: "ads.example:443", process: "firefox", network: "tcp", inbound: "tun", process_status: "resolved", outbound: "REJECT",
  rule: "RuleSet(ads)", count: 8, upload: 0, download: 0, blocked: true, last_at: Date.now() - 120000 }]
function connections() {
  const open = allConnections.filter(c => running() && !closed.has(c.id))
  const flows = new Map()
  const other = new Set(["chromium", "code", "telegram-desktop"])
  let upload = 0, download = 0
  for (const c of allConnections) {
    if (cleared.has(c.id)) continue
    if (!c.upload && !c.download) continue
    const process = other.has(c.process) ? "" : c.process || "unknown"
    const key = process + "\0" + c.chain
    if (!flows.has(key)) flows.set(key, { process, outbound: c.chain, hop: c.hop, bytes: 0 })
    flows.get(key).bytes += c.upload + c.download
    upload += c.upload
    download += c.download
  }
  return { open: open.length, summary: { session: status.started_at || 1, revision: logRevision, cleared_at: logClearedAt,
    closed: closed.size - cleared.size, blocked: blocked.reduce((count, row) => count + row.count, 0), upload, download, flows: [...flows.values(),
      ...blocked.map(row => ({ process: row.process, outbound: row.outbound, bytes: 0 }))] },
    connections: open.map(({ age, closes, ...c }) => ({ ...c, started_at: loadedAt - age * 1000 })) }
}

function connectionHistory() {
  const rows = allConnections.filter(c => closed.has(c.id) && !cleared.has(c.id)).map((c, i) => ({
    id: i + 2, destination: (c.host || c.destination_ip) + ":" + c.destination_port, process: c.process,
    network: c.network, inbound: c.inbound, process_status: c.process_status, outbound: c.chain, hop: c.hop, rule: c.rule, count: 1, upload: c.upload, download: c.download,
    last_at: Date.now() - c.age * 1000
  }))
  return { session: status.started_at || 1, revision: logRevision, cleared_at: logClearedAt, rows: blocked.concat(rows.reverse()) }
}

function ruleSnapshot() {
  let index = 0
  let caught = false
  const own = []
  function add(rule, category, disabled) {
    const inactive = disabled || rule.disabled === true || !targets.has(rule.target)
    own.push({ ...rule, category, index: ++index, source: "user", inactive,
      inactive_reason: disabled ? "Category disabled" : rule.disabled ? "Rule disabled" : inactive ? "Unavailable target or rule provider" : "" })
  }
  userRules.forEach(entry => {
    if (entry.category) entry.category.rules.forEach(r => add(r,entry.category.id,entry.disabled))
    else add(entry,"",false)
  })
  const rules = own.concat(runtimeRules.map(r => {
    const disabled = r.source === "omihomo" ? status.omihomo_rules_disabled === true : status.subscription_rules_disabled === true
    return { ...r, disabled, inactive: disabled, category: r.source === "omihomo" ? "omihomo" : "subscription" }
  }))
  rules.forEach(r => {
    if (r.inactive) return
    r.unreachable = caught
    if (r.type === "MATCH") caught = true
  })
  return { entries: userRules, rules, omihomo_disabled: status.omihomo_rules_disabled === true,
    subscription_disabled: status.subscription_rules_disabled === true }
}

let requireDirect = false
let nextDownload = 0
const pendingDownloads = new Map()

function directApproval(label) {
  return new Promise(resolve => {
    const id = String(++nextDownload)
    const timer = setTimeout(() => { pendingDownloads.delete(id); push("downloads"); resolve(false) }, 45000)
    pendingDownloads.set(id, { id, label, decide: allow => { clearTimeout(timer); resolve(allow) } })
    push("downloads")
  })
}

const snapshots = {
  downloads: () => ({ downloads: [...pendingDownloads.values()].map(({ id, label }) => ({ id, label })) }),
  status: () => status,
  groups: () => groups,
  rules: ruleSnapshot,
  subscriptions: () => ({ subscriptions }),
  connections
}

const clients = new Set()

function send(client, message) {
  if (!client.destroyed) client.write(JSON.stringify(message) + "\n")
}

function push(...streams) {
  for (const client of clients) for (const stream of streams) {
    if (client.streams.has(stream)) send(client, { type: "event", stream, data: snapshots[stream]() })
  }
}

const fail = (code, message) => ({ error: { code, message } })
const later = (ms, answer) => new Promise((resolve) => setTimeout(() => resolve(answer()), ms))

function findSubscription(name) {
  return subscriptions.find((sub) => sub.name === name)
}

function findGroup(name) {
  return groups.groups.find((group) => group.name === name)
}

// Each op answers { result } or { error }, or a promise of one.
const ops = {
  "test.direct-fallback": args => { requireDirect = args.enabled !== false; return { result: {} } },
  "downloads.list": () => ({ result: snapshots.downloads() }),
  "downloads.respond": args => {
    const pending = pendingDownloads.get(args.id)
    if (!pending) return fail("not_found", "this download is no longer waiting for approval")
    pendingDownloads.delete(args.id)
    pending.decide(args.allow === true)
    push("downloads")
    return { result: {} }
  },
  "test.stream-error": (args) => {
    for (const client of clients) {
      if (client.streams.has(args.stream)) send(client, { type: "event", stream: args.stream,
        error: { code: "too_large", message: args.stream + " snapshot exceeds the event size limit" } })
    }
    return { result: {} }
  },
  status: () => ({ result: status }),
  subscribe: (args, client) => {
    for (const stream of args.streams) {
      if (client.streams.has(stream)) continue
      client.streams.add(stream)
      if (snapshots[stream]) send(client, { type: "event", stream, data: snapshots[stream]() })
      // The whole last minute of traffic at once, so the graph is full.
      if (stream === "traffic") traffic.forEach((data) => send(client, { type: "event", stream, data }))
    }
    return { result: {} }
  },
  unsubscribe: (args, client) => {
    args.streams.forEach((stream) => client.streams.delete(stream))
    return { result: {} }
  },
  start: () => later(400, () => {
    Object.assign(status, { state: "on", detail: "", started_at: Date.now() })
    push("status", "rules", "connections")
    return { result: status }
  }),
  stop: () => {
    status.state = "stopped"
    push("status", "rules", "connections")
    return { result: status }
  },
  "settings.apply": (args) => {
    if (args.settings.core && !status.core_choices.includes(args.settings.core)) return fail("invalid", "unknown core")
    const { mode, tun, tun_redirect, tailscale, tailnet_proxy, primary_group, dns_destination, active_exit, exits } = args.settings
    if (!["rule", "global", "direct"].includes(mode)) return fail("invalid", `unknown mode ${mode}`)
    if (primary_group !== "" && !findGroup(primary_group)) return fail("not_found", `no group ${primary_group}`)
    Object.assign(status, { dns_destination: dns_destination || "", mode, tun, tun_redirect, tailscale, tailnet_proxy, primary_group: primary_group || "Proxy" })
    if (args.settings.core) status.core = args.settings.core
    status.active_exit = active_exit || ""
    status.exits = (exits || []).map(exit => ({ ...exit, available: true }))
    status.omihomo_rules_disabled = args.settings.omihomo_rules_disabled === true
    status.subscription_rules_disabled = args.settings.subscription_rules_disabled === true
    status.subscription_updates = args.settings.subscription_updates !== false
    userRules = args.rules
    push("status", "rules")
    return { result: status }
  },
  "rules.list": () => ({ result: snapshots.rules() }),
  "groups.list": () => ({ result: groups }),
  "groups.select": (args) => {
    const group = findGroup(args.group)
    if (!group) return fail("not_found", `no group ${args.group}`)
    if (!group.selectable) return fail("invalid", `${group.name} picks its own member`)
    if (!group.members.some((m) => m.name === args.proxy)) return fail("not_found", `no member ${args.proxy}`)
    group.now = args.proxy
    push("groups")
    return { result: group }
  },
  "probe.cancel": () => ({ result: {} }),
  "delay.test": (args) => later(300, () => {
    if (!running()) return fail("not_running", "the proxy is stopped")
    const group = findGroup(args.group)
    if (!group) return fail("not_found", `no group ${args.group}`)
    const result = {}
    const failures = {}
    for (const member of group.members) {
      if (member.name === args.except || args.proxies && !args.proxies.includes(member.name)) continue
      member.delay = result[member.name] = delays[member.name] || 0
      member.alive = member.delay > 0
      if (!member.alive) failures[member.name] = "IPv4: HTTP 502\nIPv6: EOF"
    }
    push("groups")
    return { result: { delays: result, failures } }
  }),
  "connections.history": args => ({ result: args.since === undefined && (!args.before || (args.cleared_at || 0) === logClearedAt) ? connectionHistory()
    : { ...connectionHistory(), reset: true, rows: [] } }),
  "connections.clear": () => {
    for (const id of closed) cleared.add(id)
    blocked.length = 0
    logClearedAt = ++logRevision
    push("connections")
    return { result: {} }
  },
  "connections.close": (args) => {
    for (const c of allConnections) {
      if (!closed.has(c.id) && (args.all || args.ids.includes(c.id))) {
        closed.add(c.id)
        logRevision++
      }
    }
    push("connections")
    return { result: {} }
  },
  "egress.check": args => {
    const hop = { ip: "203.0.113.47", ipv6: "2001:db8:1234:abcd:5678:ef01:2345:6789", latency: 85 }
    if (!args?.global) return { result: hop }
    const egress = status.active_exit ? { ip: "198.51.100.12", latency: 112 } : hop
    return { result: { ...egress, hop } }
  },
  "subscriptions.configs": args => {
    if (!findSubscription(args.name)) return fail("not_found", "no such subscription")
    const configs = groups.groups.flatMap(group => group.members)
      .filter(member => member.type !== "direct" && !findGroup(member.name))
    return { result: { configs: [...new Map(configs.map(member => [member.name, member])).values()] } }
  },
  "subscriptions.add": (args) => later(600, () => {
    let name
    try { name = new URL(args.url).hostname } catch (e) {}
    if (!name) return fail("invalid", "the URL is not valid")
    if (findSubscription(name)) return fail("conflict", `${name} is already added`)
    const sub = { name, updated_at: Date.now(), upload: null, download: null, total: null, expire: null,
      active: false, interval: 43200, next_update: 0, error: "" }
    subscriptions.push(sub)
    push("subscriptions")
    return { result: sub }
  }),
  "subscriptions.update": async (args) => {
    if (requireDirect) {
      if (!await directApproval("Subscription " + args.name)) return fail("fetch_failed", "direct download declined")
    }
    return later(600, () => {
      const sub = findSubscription(args.name)
      if (!sub) return fail("not_found", `no subscription ${args.name}`)
      sub.updated_at = Date.now()
      push("subscriptions")
      return { result: sub }
    })
  },
  "subscriptions.activate": (args) => {
    const sub = findSubscription(args.name)
    if (!sub) return fail("not_found", `no subscription ${args.name}`)
    subscriptions.forEach((s) => { s.active = s === sub })
    status.active_subscription = sub.name
    push("status", "subscriptions")
    return { result: status }
  },
  "subscriptions.remove": (args) => {
    const sub = findSubscription(args.name)
    if (!sub) return fail("not_found", `no subscription ${args.name}`)
    if (sub.active && running()) {
      return fail("conflict", `${sub.name} is running; stop the proxy or activate another subscription first`)
    }
    subscriptions = subscriptions.filter((s) => s !== sub)
    if (sub.active) status.active_subscription = ""
    push("status", "subscriptions")
    return { result: {} }
  }
}

async function handle(client, request) {
  const op = ops[request.op]
  const answer = op ? await op(request.args || {}, client) : fail("unsupported", `${request.op} is not faked`)
  send(client, { type: "reply", id: request.id, ...answer })
}

try { fs.unlinkSync(socketPath) } catch (e) {}
net.createServer((client) => {
  client.streams = new Set()
  clients.add(client)
  client.on("close", () => clients.delete(client))
  client.on("error", () => {})
  send(client, { type: "hello", protocol: 12, version: "v1.0.0" })
  let buffer = ""
  client.on("data", (chunk) => {
    buffer += chunk
    let newline
    while ((newline = buffer.indexOf("\n")) >= 0) {
      const line = buffer.slice(0, newline)
      buffer = buffer.slice(newline + 1)
      if (line !== "") handle(client, JSON.parse(line))
    }
  })
}).listen(socketPath)
