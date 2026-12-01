// Package protocol is the contract between the omixoro daemon and its
// clients: the widget and the CLI. It is JSON lines over a unix socket.
//
// The daemon speaks first. An accepted client receives one Hello; a refused
// one receives one Refused and the connection closes. After the greeting the
// client sends Requests, each answered by exactly one Reply with the same id,
// and the daemon interleaves Events for the streams the client subscribed to.
// Replies can arrive out of request order: a delay test does not hold up a
// status read.
package protocol

import "encoding/json"

const (
	// Version is bumped on any change an older peer would misread. A client
	// that gets a different version from Hello must not send requests; the
	// widget offers the update that moves both.
	Version = 12

	// MaxLine bounds one message in either direction, newline excluded.
	MaxLine = 1 << 20

	// Message types, the "type" field of everything the daemon sends.
	TypeHello   = "hello"
	TypeRefused = "refused"
	TypeReply   = "reply"
	TypeEvent   = "event"
)

// Hello greets an accepted client.
type Hello struct {
	Type     string `json:"type"`
	Protocol int    `json:"protocol"`
	Version  string `json:"version"`
}

// Refused is the only thing a client the daemon will not serve receives.
type Refused struct {
	Type  string `json:"type"`
	Error *Error `json:"error"`
}

// Request is one call from a client. Id is chosen by the client, must be
// positive, and is echoed in the Reply.
type Request struct {
	ID   uint64          `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Reply answers one Request. Exactly one of Result and Error is set.
type Reply struct {
	Type   string `json:"type"`
	ID     uint64 `json:"id"`
	Result any    `json:"result,omitempty"`
	Error  *Error `json:"error,omitempty"`
}

// Event is a push on a subscribed stream. An event whose value cannot be
// sent carries Error instead of Data: until the next push, the subscriber's
// copy of the stream is stale.
type Event struct {
	Type   string `json:"type"`
	Stream string `json:"stream"`
	Data   any    `json:"data,omitempty"`
	Error  *Error `json:"error,omitempty"`
}

// Envelope is what a client decodes every daemon message into before it
// knows the type. Result and Data stay raw for the caller to decode.
type Envelope struct {
	Type     string          `json:"type"`
	Protocol int             `json:"protocol,omitempty"`
	Version  string          `json:"version,omitempty"`
	ID       uint64          `json:"id,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    *Error          `json:"error,omitempty"`
	Stream   string          `json:"stream,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
}

// Error is a failed call or a refusal.
type Error struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	HopFailure string `json:"hop_failure,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Error codes.
const (
	CodeBadRequest  = "bad_request" // not a request, or args that do not decode
	CodeUnknownOp   = "unknown_op"
	CodeInvalid     = "invalid"      // args decode but a value is not allowed
	CodeNotFound    = "not_found"    // a named group, proxy or connection does not exist
	CodeNotRunning  = "not_running"  // the call needs the proxy running
	CodeConflict    = "conflict"     // the call contradicts the current state
	CodeUnsupported = "unsupported"  // a known op this daemon does not implement yet
	CodeBusy        = "busy"         // too many calls or clients at once
	CodeForbidden   = "forbidden"    // the peer is not the owner
	CodeCore        = "core_failed"  // the core refused or failed the change
	CodeTooLarge    = "too_large"    // the result does not fit in one message
	CodeFetch       = "fetch_failed" // a download failed
	CodeRejected    = "rejected"     // downloaded content is not usable
	CodeInternal    = "internal"
)

// Operations. Args and results are the types named beside each.
const (
	OpDownloads        = "downloads.list"    // nil -> DownloadList
	OpDownloadDecision = "downloads.respond" // DownloadDecisionArgs -> Empty
	OpStatus           = "status"            // nil -> Status
	OpSubscribe        = "subscribe"         // StreamsArgs -> Empty
	OpUnsubscribe      = "unsubscribe"       // StreamsArgs -> Empty

	OpStart = "start" // nil -> Status
	OpStop  = "stop"  // nil -> Status

	OpApply = "settings.apply" // ApplyArgs -> Status

	OpSubscriptions       = "subscriptions.list"     // nil -> SubscriptionList
	OpSubscriptionConfigs = "subscriptions.configs"  // NameArgs -> SubscriptionConfigList
	OpSubscriptionAdd     = "subscriptions.add"      // SubscriptionURLArgs -> Subscription
	OpSubscriptionUpdate  = "subscriptions.update"   // NameArgs -> Subscription
	OpSubscriptionUse     = "subscriptions.activate" // NameArgs -> Status
	OpSubscriptionRemove  = "subscriptions.remove"   // NameArgs -> Empty
	OpRules               = "rules.list"             // nil -> RuleList
	OpGroups              = "groups.list"            // nil -> GroupList
	OpSelect              = "groups.select"          // SelectArgs -> Group
	OpProbeCancel         = "probe.cancel"           // ProbeCancelArgs -> Empty
	OpDelayTest           = "delay.test"             // DelayArgs -> DelayResult
	OpConnectionHistory   = "connections.history"    // ConnectionHistoryArgs -> ConnectionHistory
	OpClearConnectionLog  = "connections.clear"      // nil -> Empty
	OpConnections         = "connections.list"       // nil -> Connections
	OpCloseConnections    = "connections.close"      // CloseArgs -> Empty
	OpEgress              = "egress.check"           // EgressArgs -> Egress
)

// Streams a client can subscribe to. Subscribing to a state stream (status,
// groups, rules, subscriptions, downloads) pushes its current value before the reply,
// and then every change, whoever made it.
const (
	StreamDownloads   = "downloads"   // DownloadList, pending direct download approvals
	StreamStatus      = "status"      // Status, whenever it changes
	StreamGroups      = "groups"      // GroupList, on a selection, a delay test or a new config
	StreamRules       = "rules"       // RuleList, whenever the runtime's rules change
	StreamTraffic     = "traffic"     // Traffic, once a second while running
	StreamConnections = "connections" // Connections, once a second while running
	// SubscriptionList, on every change, a refresh the daemon ran included
	StreamSubscriptions = "subscriptions"
)

// Proxy states.
const (
	StateStopped  = "stopped"
	StateStarting = "starting"
	StateOn       = "on"
	StateDegraded = "degraded"
)

type CoreName string

const (
	CoreMihomo CoreName = "mihomo"
	CoreXray   CoreName = "xray"
)

type Mode string

const (
	ModeRule   Mode = "rule"
	ModeGlobal Mode = "global"
	ModeDirect Mode = "direct"
)

// Rule sources, in runtime order: the owner's rules come first, then the
// ones omixoro adds for its integrations, then the subscription's.
const (
	SourceUser         = "user"
	SourceOmixoro      = "omihomo" // Protocol 12 wire value.
	SourceSubscription = "subscription"
)

// Empty is the result of a call that has nothing to say.
type Empty struct{}

// Status is everything the bar icon and the panel header show.
type Status struct {
	Core               CoreName   `json:"core,omitempty"`
	CoreChoices        []CoreName `json:"core_choices,omitempty"`
	State              string     `json:"state"`
	Detail             string     `json:"detail"`
	ActiveSubscription string     `json:"active_subscription"`
	// PrimaryGroup is the group whose selection is "the current proxy".
	// Empty means the first selectable group.
	PrimaryGroup        string       `json:"primary_group"`
	DNSDestination      string       `json:"dns_destination"`
	Mode                Mode         `json:"mode"`
	TUN                 bool         `json:"tun"`
	TUNRedirect         bool         `json:"tun_redirect"`
	Tailscale           bool         `json:"tailscale"`
	TailscalePresent    bool         `json:"tailscale_present"`
	TailnetProxy        bool         `json:"tailnet_proxy"`
	SubscriptionUpdates bool         `json:"subscription_updates"`
	Exits               []ExitStatus `json:"exits,omitempty"`
	ActiveExit          string       `json:"active_exit,omitzero"`
	ExitFailClosed      bool         `json:"exit_fail_closed"`
	// StartedAt is unix milliseconds of the current run, 0 when stopped. A
	// new value means a new runtime: anything read from the old one is stale.
	StartedAt int64 `json:"started_at"`
	// TUNBypass lists the CIDRs TUN routes around, for the rule tester.
	TUNBypass []string `json:"tun_bypass"`
}

// StreamsArgs names streams to subscribe to or drop.
type StreamsArgs struct {
	Streams []string `json:"streams"`
}

// Settings are the owner's typed choices, as their settings.json holds them.
type Settings struct {
	// Empty preserves a preference saved before the owner file held it.
	Core                      CoreName        `json:"core,omitempty"`
	CategoryTargets           CategoryTargets `json:"category_targets,omitzero"`
	OmixoroRulesDisabled      bool            `json:"omihomo_rules_disabled,omitempty"`
	SubscriptionRulesDisabled bool            `json:"subscription_rules_disabled,omitempty"`
	SubscriptionUpdates       bool            `json:"subscription_updates"`
	Mode                      Mode            `json:"mode"`
	TUN                       bool            `json:"tun,omitzero"`
	TUNRedirect               bool            `json:"tun_redirect,omitzero"`
	Tailscale                 bool            `json:"tailscale,omitzero"`
	TailnetProxy              bool            `json:"tailnet_proxy,omitzero"`
	// PrimaryGroup may name a group the active subscription lacks; the
	// first selectable group stands in for it.
	PrimaryGroup string `json:"primary_group,omitzero"`
	// Empty follows the primary group. An explicit destination must exist; it never falls back.
	DNSDestination string `json:"dns_destination,omitzero"`
	Exits          []Exit `json:"exits,omitempty"`
	ActiveExit     string `json:"active_exit,omitzero"`
	ExitFailOpen   bool   `json:"exit_fail_open,omitzero"`
}

// Exit routes traffic through the active subscription's primary group to a
// pinned config from any saved subscription.
type Exit struct {
	Name         string `json:"name"`
	Subscription string `json:"subscription"`
	Config       string `json:"config"`
}

// ExitStatus reports one configured exit's runtime availability.
type ExitStatus struct {
	Name         string `json:"name"`
	Subscription string `json:"subscription"`
	Config       string `json:"config"`
	Available    bool   `json:"available"`
	FailClosed   bool   `json:"fail_closed,omitempty"`
	Error        string `json:"error,omitempty"`
}

type SubscriptionConfig struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Label string `json:"label,omitempty"`
}

type SubscriptionConfigList struct {
	Configs []SubscriptionConfig `json:"configs"`
}

// RuleEntry contains either a rule or a category, never both. Categories may
// contain only rules. The array order is the routing order at both levels.
type RuleEntry struct {
	Type     string        `json:"type,omitempty"`
	Value    string        `json:"value,omitempty"`
	Target   string        `json:"target,omitempty"`
	Params   string        `json:"params,omitempty"`
	Disabled bool          `json:"disabled,omitempty"`
	Category *RuleCategory `json:"category,omitempty"`
}

type RuleCategory struct {
	ID    string      `json:"id"`
	Name  string      `json:"name"`
	Rules []RuleEntry `json:"rules"`
}

// ApplyArgs replaces all of the owner's settings and rules at once.
type ApplyArgs struct {
	Settings Settings    `json:"settings"`
	Rules    []RuleEntry `json:"rules"`
}

// Subscription is one remote source of groups, proxies and rules. Its URL
// stays in the daemon: it usually carries an access token.
type Subscription struct {
	Name string `json:"name"`
	// UpdatedAt is unix milliseconds of the last download that was
	// accepted.
	UpdatedAt int64 `json:"updated_at"`
	// Upload, Download and Total are bytes and Expire unix seconds, as the
	// server reports them; null when it does not.
	Upload   *int64 `json:"upload"`
	Download *int64 `json:"download"`
	Total    *int64 `json:"total"`
	Expire   *int64 `json:"expire"`
	Active   bool   `json:"active"`
	// Interval is how often the daemon refreshes it, in seconds.
	Interval int64 `json:"interval"`
	// NextUpdate is unix milliseconds of the next automatic refresh.
	NextUpdate int64 `json:"next_update"`
	// Error says why the last refresh failed; empty when it did not.
	Error string `json:"error"`
}

// SubscriptionList is every subscription, in the order they were added.
type SubscriptionList struct {
	Subscriptions []Subscription `json:"subscriptions"`
}

// SubscriptionURLArgs adds a subscription. The name comes from the source.
type SubscriptionURLArgs struct {
	URL string `json:"url"`
}

// NameArgs names a subscription.
type NameArgs struct {
	Name string `json:"name"`
}

// Rule is one traffic rule.
type Rule struct {
	Type   string `json:"type"`
	Value  string `json:"value"`
	Target string `json:"target"`
	Source string `json:"source"`
	Params string `json:"params,omitempty"`
	// EffectiveTarget is set when routing uses a different target from the saved rule.
	EffectiveTarget string `json:"effective_target,omitempty"`
	// Inactive rules remain visible but are excluded from routing.
	Inactive       bool   `json:"inactive,omitempty"`
	Index          int    `json:"index,omitempty"`
	Category       string `json:"category,omitempty"`
	Disabled       bool   `json:"disabled,omitempty"`
	Unreachable    bool   `json:"unreachable,omitempty"`
	InactiveReason string `json:"inactive_reason,omitempty"`
}

// RuleList includes every saved user rule, then non-user runtime rules in match order.
type RuleList struct {
	Rules                []Rule      `json:"rules"`
	Entries              []RuleEntry `json:"entries"`
	OmixoroDisabled      bool        `json:"omihomo_disabled,omitempty"`
	SubscriptionDisabled bool        `json:"subscription_disabled,omitempty"`
	RuleSets             []string    `json:"rule_sets,omitempty"`
	SubRules             []string    `json:"sub_rules,omitempty"`
}

// Proxy is one member of a group: a proxy, or another group.
type Proxy struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Label string `json:"label,omitempty"`
	// Revision is the same while the config keeps its protocol fields, so a
	// result measured under another revision no longer describes it. Empty
	// for groups and built-ins.
	Revision string `json:"revision,omitempty"`
	Alive    bool   `json:"alive"`
	// Delay is the last measured delay in milliseconds, 0 when unknown or
	// failed.
	Delay int `json:"delay"`
}

// Group is a set of proxies with one selected.
type Group struct {
	Name       string  `json:"name"`
	Type       string  `json:"type"`
	Now        string  `json:"now"`
	Selectable bool    `json:"selectable"`
	Members    []Proxy `json:"members"`
}

// GroupList is the running config's groups.
type GroupList struct {
	Groups []Group `json:"groups"`
}

// SelectArgs selects Proxy in Group.
type SelectArgs struct {
	Group string `json:"group"`
	Proxy string `json:"proxy"`
}

// DelayArgs tests Proxies in Group, or the whole group except Except when
// Proxies is empty. An empty Except includes every member.
type DelayArgs struct {
	Group   string   `json:"group"`
	Proxies []string `json:"proxies,omitempty"`
	Except  string   `json:"except,omitempty"`
}

type ProbeCancelArgs struct {
	ID uint64 `json:"id"`
}

// DelayResult maps each tested proxy to its delay in milliseconds; 0 is a
// failed test.
type DelayResult struct {
	Delays   map[string]int    `json:"delays"`
	Failures map[string]string `json:"failures,omitempty"`
}

type ProcessStatus string

const (
	ProcessResolved      ProcessStatus = "resolved"
	ProcessInternal      ProcessStatus = "internal"
	ProcessNoLocalSocket ProcessStatus = "no_local_socket"
	ProcessLookupFailed  ProcessStatus = "lookup_failed"
)

type ProcessReason string

const (
	ProcessSocketNotFound   ProcessReason = "socket_not_found"
	ProcessSocketAmbiguous  ProcessReason = "ambiguous_socket"
	ProcessOwnerUnavailable ProcessReason = "owner_unavailable"
	ProcessPermissionDenied ProcessReason = "permission_denied"
	ProcessLookupTimeout    ProcessReason = "timeout"
)

// Connection is one open connection through the proxy.
type Connection struct {
	ID              string        `json:"id"`
	Network         string        `json:"network"`
	Inbound         string        `json:"inbound"`
	Host            string        `json:"host"`
	Process         string        `json:"process"`
	ProcessStatus   ProcessStatus `json:"process_status,omitempty"`
	ProcessReason   ProcessReason `json:"process_reason,omitempty"`
	SourceIP        string        `json:"source_ip"`
	SourcePort      int           `json:"source_port"`
	DestinationIP   string        `json:"destination_ip"`
	DestinationPort int           `json:"destination_port"`
	Chain           string        `json:"chain"`
	Hop             string        `json:"hop,omitempty"`
	Rule            string        `json:"rule"`
	Upload          int64         `json:"upload"`
	Download        int64         `json:"download"`
	StartedAt       int64         `json:"started_at"`
}

// Connections is a snapshot of what is open now. Connections lists the
// newest of them when there are too many for one message; Open counts all.
type Connections struct {
	UploadTotal   int64             `json:"upload_total"`
	DownloadTotal int64             `json:"download_total"`
	Open          int               `json:"open"`
	Summary       ConnectionSummary `json:"summary"`
	Connections   []Connection      `json:"connections"`
}

type ConnectionHistoryArgs struct {
	Session   uint64  `json:"session,omitempty"`
	Since     *uint64 `json:"since,omitempty"`
	Before    uint64  `json:"before,omitempty"`
	ClearedAt uint64  `json:"cleared_at,omitempty"` // Before must echo the previous page's clear revision; a mismatch resets pagination.
}

type ConnectionSummary struct {
	Session    uint64           `json:"session"`
	Revision   uint64           `json:"revision"`
	ClearedAt  uint64           `json:"cleared_at,omitempty"` // Revision of the most recent clear, if any.
	Closed     uint64           `json:"closed"`
	Blocked    uint64           `json:"blocked"`
	Upload     int64            `json:"upload"`
	Download   int64            `json:"download"`
	Flows      []ConnectionFlow `json:"flows"`
	Incomplete bool             `json:"incomplete,omitempty"`
}

type ConnectionFlow struct {
	Process  string `json:"process"`
	Outbound string `json:"outbound"`
	Hop      string `json:"hop,omitempty"`
	Bytes    int64  `json:"bytes"`
}

type ConnectionHistory struct {
	Reset     bool                   `json:"reset,omitempty"`
	Session   uint64                 `json:"session"`
	Revision  uint64                 `json:"revision"`
	ClearedAt uint64                 `json:"cleared_at"`
	Rows      []ConnectionHistoryRow `json:"rows"`
	Next      uint64                 `json:"next,omitempty"`
}

type ConnectionHistoryRow struct {
	ID            uint64        `json:"id"`
	Process       string        `json:"process"`
	ProcessStatus ProcessStatus `json:"process_status,omitempty"`
	ProcessReason ProcessReason `json:"process_reason,omitempty"`
	Inbound       string        `json:"inbound,omitempty"`
	Destination   string        `json:"destination"`
	Network       string        `json:"network"`
	Outbound      string        `json:"outbound"`
	Hop           string        `json:"hop,omitempty"`
	Rule          string        `json:"rule"`
	Blocked       bool          `json:"blocked,omitempty"`
	Count         uint64        `json:"count"`
	Upload        int64         `json:"upload"`
	Download      int64         `json:"download"`
	LastAt        int64         `json:"last_at"`
}

// CloseArgs closes connections by id, or every connection with All.
type CloseArgs struct {
	IDs []string `json:"ids,omitempty"`
	All bool     `json:"all,omitempty"`
}

// Traffic is throughput in bytes per second.
type Traffic struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

// EgressArgs can pin the check to a group member. Empty follows routing rules.
// Global checks GLOBAL and measures the named member separately, if supplied.
type EgressArgs struct {
	Group  string `json:"group"`
	Proxy  string `json:"proxy"`
	Global bool   `json:"global,omitempty"`
}

// Egress reports the preferred address (IPv4 if available) and its latency.
type Egress struct {
	IP      string  `json:"ip"`
	IPv6    string  `json:"ipv6,omitempty"`
	Latency int     `json:"latency"` // milliseconds
	Hop     *Egress `json:"hop,omitempty"`
	Failure string  `json:"failure,omitempty"`
}

type PendingDownload struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type DownloadList struct {
	Downloads []PendingDownload `json:"downloads"`
}

type DownloadDecisionArgs struct {
	ID    string `json:"id"`
	Allow bool   `json:"allow"`
}
