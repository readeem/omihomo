#!/usr/bin/env node
// A fake omixoro daemon for the widget's QML state tests. It speaks the
// daemon's socket protocol (internal/protocol) from memory: no core, no root, no
// network. Each test gets its own socket, and the flags shape what it does:
//
//   fake-daemon.js SOCKET [--protocol N] [--refuse] [--latency MS] [--fail OP,...]
//
// --protocol  the version its hello announces
// --refuse    greet every client with `refused` and hang up
// --latency   how long start, groups.select, delay.test and egress.check take
// --fail      ops that answer `core_failed` instead
//
// Test-only ops, which the widget never sends, let a test steer it:
//
//   test.drop    disconnect every client
//   test.status  merge its args into the status and push it
//   test.push    push {stream, data} as is
"use strict"

const fs = require("node:fs")
const net = require("node:net")

const args = process.argv.slice(2)
const socketPath = args.shift()
const options = { protocol: 12, refuse: false, busy: 0, latency: 0, fail: new Set() }
while (args.length > 0) {
  const flag = args.shift()
  if (flag === "--protocol") options.protocol = Number(args.shift())
  else if (flag === "--refuse") options.refuse = true
  else if (flag === "--busy-once") options.busy = 1
  else if (flag === "--latency") options.latency = Number(args.shift())
  else if (flag === "--fail") args.shift().split(",").forEach((op) => options.fail.add(op))
  else throw new Error("unknown flag " + flag)
}

const status = {
  core: "mihomo", core_choices: ["mihomo", "xray"],
  state: "stopped", detail: "", active_subscription: "work", primary_group: "",
  mode: "rule", tun: false, tun_redirect: false, tailscale: false, tailscale_present: true,
  tailnet_proxy: false, subscription_updates: true, started_at: 0, tun_bypass: ["10.0.0.0/8", "192.168.0.0/16"]
}
const delays = { Pass: 40, Fail: 50 }
let partialDelay = false
let egressLatency = 42
const proxy = { name: "Proxy", type: "select", now: "Pass", selectable: true }
let rules = []
let subscriptions = [
  { name: "work", updated_at: 1791741355865, upload: 1024, download: 2048, total: 1 << 30,
    expire: null, active: true, interval: 43200, next_update: 0, error: "" }
]
let nextSubscription = 1
let heldEdit = null
let holdEdit = false
const clients = new Set()

function running() {
  return status.state === "on" || status.state === "degraded"
}

function groups() {
  const members = Object.keys(delays).map((name) =>
    ({ name, type: "vless", alive: delays[name] > 0, delay: delays[name] }))
  return { groups: [{ ...proxy, members }] }
}

function ruleList() {
  const own = rules.map((rule) => ({ ...rule, source: "user" }))
  if (!running()) return { rules: own }
  return { rules: own.concat(
    { type: "DOMAIN-SUFFIX", value: "ts.net", target: "DIRECT", source: "omihomo" },
    { type: "MATCH", value: "", target: "Proxy", source: "subscription" }) }
}

const connectionHistory = [
  { id: 1, process: "curl", destination: "older.example:443", network: "tcp", outbound: "DIRECT", rule: "Match", count: 1, upload: 10, download: 20, last_at: 1000 },
  { id: 2, process: "firefox", destination: "blocked.example:443", network: "tcp", outbound: "REJECT", rule: "Match", count: 3, upload: 0, download: 0, blocked: true, last_at: 2000 }
]
const blockedConnection = connectionHistory[1]
const historyChanges = [1, 2]
let clearedAt = 0

function connections() {
  return { open: 1, summary: { session: 1, revision: historyChanges.length, cleared_at: clearedAt,
    closed: connectionHistory.filter(row => !row.blocked).length,
    blocked: connectionHistory.find(row => row.blocked)?.count || 0, upload: 10, download: 20, flows: [] }, connections: [{
    id: "c1", network: "tcp", inbound: "tun", host: "example.com", process: "firefox",
    source_ip: "198.18.0.1", source_port: 50000, destination_ip: "93.184.215.14",
    destination_port: 443, chain: "Pass", rule: "MATCH", upload: 10, download: 20,
    started_at: Date.now() - 1000
  }] }
}

const snapshots = {
  downloads: () => ({ downloads: [] }),
  status: () => status,
  groups,
  rules: ruleList,
  subscriptions: () => ({ subscriptions })
}

function send(client, message) {
  if (!client.destroyed) client.write(JSON.stringify(message) + "\n")
}

function push(stream, data) {
  for (const client of clients) {
    if (client.streams.has(stream)) send(client, { type: "event", stream, data })
  }
}

function publish() {
  for (const stream of Object.keys(snapshots)) push(stream, snapshots[stream]())
}

function later(fn) {
  return new Promise((resolve) => setTimeout(() => resolve(fn()), options.latency))
}

function failure(code, message) {
  return { error: { code, message } }
}

const ops = {
  "status": () => ({ result: status }),
  "subscribe": (client, a) => {
    for (const stream of a.streams) {
      if (client.streams.has(stream)) continue
      client.streams.add(stream)
      if (snapshots[stream]) send(client, { type: "event", stream, data: snapshots[stream]() })
    }
    return { result: {} }
  },
  "unsubscribe": (client, a) => {
    a.streams.forEach((stream) => client.streams.delete(stream))
    return { result: {} }
  },
  "start": () => later(() => {
    status.state = "on"
    status.started_at = Date.now()
    publish()
    return { result: status }
  }),
  "stop": () => {
    status.state = "stopped"
    status.started_at = 0
    publish()
    return { result: status }
  },
  "settings.apply": (client, a) => {
    if (a.settings.core && !status.core_choices.includes(a.settings.core))
      return failure("invalid", "unknown core")
    if (!["rule", "global", "direct"].includes(a.settings.mode))
      return failure("invalid", "mode must be rule, global or direct")
    if (a.settings.tailscale === true && !status.tailscale_present)
      return failure("conflict", "tailscaled is not installed")
    Object.assign(status, { mode: "rule", tun: false, tun_redirect: false, tailscale: false,
      tailnet_proxy: false, primary_group: "", dns_destination: "" }, a.settings)
    status.subscription_updates = a.settings.subscription_updates !== false
    rules = a.rules
    publish()
    if (holdEdit) return new Promise((resolve) => { heldEdit = () => resolve({ result: { ...status } }) })
    return { result: status }
  },
  "test.hold-edit": () => { holdEdit = true; return { result: {} } },
  "test.release-edit": () => {
    holdEdit = false
    if (heldEdit) heldEdit()
    heldEdit = null
    return { result: {} }
  },
  "groups.list": () => ({ result: groups() }),
  "groups.select": (client, a) => later(() => {
    if (a.group !== proxy.name || delays[a.proxy] === undefined) return failure("not_found", "not found")
    proxy.now = a.proxy
    const group = groups().groups[0]
    push("groups", groups())
    return { result: group }
  }),
  "probe.cancel": () => ({ result: {} }),
  "test.partial-delay": () => { partialDelay = true; return { result: {} } },
  "delay.test": (client, a) => later(() => {
    if (!running()) return failure("not_running", "the proxy is not running")
    const names = a.proxies && a.proxies.length > 0 ? a.proxies : Object.keys(delays).filter((name) => name !== a.except)
    if (!status.active_exit && names.includes(proxy.now)) return failure("invalid", "the selected config uses the egress check")
    if (partialDelay) {
      partialDelay = false
      return { result: { delays: {} } }
    }
    const result = {}
    const failures = {}
    // A config named Fail* never answers; the rest take 91 ms.
    for (const name of names) {
      delays[name] = status.active_exit && name === proxy.now ? 93 : name.startsWith("Fail") ? 0 : 91
      result[name] = delays[name]
      if (!result[name]) failures[name] = "IPv4: HTTP 502\nIPv6: EOF"
    }
    push("groups", groups())
    return { result: { delays: result, failures } }
  }),
  "test.egress-latency": (client, a) => { egressLatency = a.latency; return { result: {} } },
  "test.egress-failure": () => { egressLatency = 0; return { result: {} } },
  "egress.check": (client, a) => later(() => {
    if (!running()) return failure("not_running", "the proxy is not running")
    if (a.group !== proxy.name || a.proxy !== proxy.now) return failure("not_found", "not the selected config")
    if (egressLatency === 0) {
      egressLatency = 47
      const failure = "IPv4: TLS handshake failed\nIPv6: HTTP 404"
      return { error: { code: "core_failed", message: failure, hop_failure: "IPv4: EOF\nIPv6: HTTP 502" } }
    }
    const hop = { ip: "203.0.113.7", ipv6: "2001:db8:1234:abcd:5678:ef01:2345:6789", latency: egressLatency }
    if (!a.global) return { result: hop }
    if (status.active_exit) return { result: { ip: "203.0.113.8", latency: egressLatency + 30, hop } }
    return { result: { ...hop, hop } }
  }),
  "rules.list": () => ({ result: ruleList() }),
  "subscriptions.list": () => ({ result: { subscriptions } }),
  "subscriptions.add": (client, a) => {
    if (!a.url.startsWith("https://")) return failure("fetch_failed", "only HTTPS is allowed")
    const sub = { ...subscriptions[0], name: "added-" + nextSubscription++, active: false }
    subscriptions.push(sub)
    push("subscriptions", { subscriptions })
    return { result: sub }
  },
  "subscriptions.update": (client, a) => {
    const sub = subscriptions.find((entry) => entry.name === a.name)
    if (!sub) return failure("not_found", "no such subscription")
    sub.updated_at = Date.now()
    push("subscriptions", { subscriptions })
    return { result: sub }
  },
  "subscriptions.activate": (client, a) => {
    if (!subscriptions.some((entry) => entry.name === a.name)) return failure("not_found", "no such subscription")
    subscriptions.forEach((entry) => { entry.active = entry.name === a.name })
    status.active_subscription = a.name
    if (running()) status.started_at = Date.now()
    publish()
    return { result: status }
  },
  "subscriptions.remove": (client, a) => {
    subscriptions = subscriptions.filter((entry) => entry.name !== a.name)
    push("subscriptions", { subscriptions })
    return { result: {} }
  },
  "connections.list": () => ({ result: connections() }),
  "connections.history": (client, args) => {
    const result = { session: 1, revision: historyChanges.length, cleared_at: clearedAt }
    if (args.before && (args.cleared_at || 0) !== clearedAt) return { result: { ...result, reset: true, rows: [] } }
    if (args.since !== undefined) {
      if (args.since < clearedAt) return { result: { ...result, reset: true, rows: [] } }
      const changed = new Set(historyChanges.slice(args.since))
      return { result: { ...result, rows: connectionHistory.filter(row => changed.has(row.id)) } }
    }
    const row = connectionHistory[(args.before || connectionHistory.length + 1) - 2]
    return { result: { ...result, next: row && row.id > 1 ? row.id : 0, rows: row ? [row] : [] } }
  },
  "connections.clear": () => {
    connectionHistory.length = 0
    clearedAt = historyChanges.push(0)
    push("connections", connections())
    return { result: {} }
  },
  "connections.close": () => ({ result: {} }),
  "test.record-connections": (client, args) => {
    const at = Date.now()
    if (connectionHistory.length === 0) connectionHistory.push({ ...blockedConnection, id: 1, count: 0 })
    const blocked = connectionHistory.find(row => row.blocked)
    blocked.count++
    blocked.last_at = at
    const id = connectionHistory.length + 1
    connectionHistory.push({ id, process: "curl", destination: args.destination || "recent.example:443", network: "tcp",
      outbound: "DIRECT", rule: "Match", count: 1, upload: 10, download: 20, last_at: at })
    historyChanges.push(blocked.id, id)
    push("connections", connections())
    return { result: {} }
  },
  "test.drop": () => {
    setImmediate(() => clients.forEach((client) => client.destroy()))
    return { result: {} }
  },
  "test.status": (client, a) => {
    Object.assign(status, a)
    publish()
    return { result: status }
  },
  "test.push": (client, a) => {
    push(a.stream, a.data)
    return { result: {} }
  }
}

async function handle(client, line) {
  const request = JSON.parse(line)
  const op = ops[request.op]
  let answer
  if (!op) answer = failure("unknown_op", "unknown op " + request.op)
  else if (options.fail.has(request.op)) answer = await later(() => failure("core_failed", request.op + " failed"))
  else answer = await op(client, request.args || {})
  send(client, { type: "reply", id: request.id, ...answer })
}

// Periodic streams, faster than the daemon's once a second so tests stay short.
setInterval(() => {
  if (!running()) return
  push("traffic", { up: 1, down: 2 })
  push("connections", connections())
}, 100)

try { fs.unlinkSync(socketPath) } catch (e) {}
const server = net.createServer((client) => {
  if (options.busy > 0) {
    options.busy--
    client.end(JSON.stringify({ type: "refused",
      error: { code: "busy", message: "too many clients" } }) + "\n")
    return
  }
  if (options.refuse) {
    client.end(JSON.stringify({ type: "refused",
      error: { code: "forbidden", message: "this account does not own omixoro" } }) + "\n")
    return
  }
  client.streams = new Set()
  clients.add(client)
  client.on("close", () => clients.delete(client))
  client.on("error", () => {})
  send(client, { type: "hello", protocol: options.protocol, version: "v0.0.0-fake" })
  let buffer = ""
  client.on("data", (chunk) => {
    buffer += chunk
    let newline
    while ((newline = buffer.indexOf("\n")) >= 0) {
      const line = buffer.slice(0, newline)
      buffer = buffer.slice(newline + 1)
      if (line !== "") handle(client, line)
    }
  })
})
server.listen(socketPath, () => console.log("FAKE_DAEMON_READY " + socketPath))
process.on("SIGTERM", () => { server.close(); process.exit(0) })
