package audit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// LogType classifies the record (Java enum: USER_ACTION | ASSET | CREDIT).
type LogType string

const (
	LogTypeUserAction LogType = "USER_ACTION"
	LogTypeAsset      LogType = "ASSET"
	LogTypeCredit     LogType = "CREDIT"
)

// Origin servers: the values of the Postgres enum origin_server that
// user_activity_audit_log.origin_server is typed with (Java schema and
// dx-audit-go migration alike). Any other value makes the consumer's INSERT
// fail with SQLSTATE 22P02, so pass one of these to Middleware / BaseRecord.
const (
	OriginCatalogue = "CATALOGUE"
	OriginAAA       = "AAA"
	OriginFile      = "FILE"
	OriginACLAPD    = "ACL_APD"
	OriginNGSILD    = "NGSI_LD"
	OriginGateway   = "GATEWAY"
	OriginOGCRS     = "OGC_RS"
	OriginSandbox   = "SANDBOX"
	// Added by dx-audit-go migration 0002 / controlplane V85. Both services
	// published these as literals the enum rejected, so every record was lost.
	OriginCommunity   = "COMMUNITY"
	OriginMarketplace = "MARKETPLACE"
	// Added by dx-audit-go migration 0004 for dx-consent-go, which forwards
	// admin actions and consent evidence events.
	OriginConsent = "CONSENT"
)

// ActorType values: who actually performed the action (Java auditing/v2
// ActorType, column actor_type). DELEGATE — a delegate acting for the
// delegator (user_id = delegator, delegate_id = the delegate); APP — an app
// credential acting for its owner; SELF — the account holder directly.
const (
	ActorSelf     = "SELF"
	ActorDelegate = "DELEGATE"
	ActorApp      = "APP"
)

// createdAtLayout matches Java LocalDateTime.toString() (no zone); the value
// is stored verbatim into a Postgres timestamp column.
const createdAtLayout = "2006-01-02T15:04:05.000000"

// Record is one user-activity audit log entry
// (Java UserActivityAuditLogBuilder.toJson()).
type Record struct {
	ID string `json:"id,omitempty"` // UUID, generated when empty

	// User context
	UserID   string `json:"user_id,omitempty"` // UUID
	UserName string `json:"user_name,omitempty"`
	Role     string `json:"role,omitempty"`
	Issuer   string `json:"issuer,omitempty"`
	OrgID    string `json:"org_id,omitempty"` // UUID
	OrgName  string `json:"org_name,omitempty"`
	OrgType  string `json:"org_type,omitempty"`
	AppID    string `json:"app_id,omitempty"` // UUID

	// Delegation — Java v2 (UserActivityAuditSchema, dataplane DataPlaneAuditLog):
	// DelegateID is the original caller after did delegation (UUID), ActorType
	// one of ActorSelf/ActorDelegate/ActorApp.
	DelegateID string `json:"delegate_id,omitempty"` // UUID
	ActorType  string `json:"actor_type,omitempty"`

	// Legacy v1 keys (controlplane ActivityAuditLogBuilder). The v2 consumer
	// and table have no such fields; they are dropped there.
	DelegatorID   string `json:"delegator_id,omitempty"` // UUID
	DelegatorRole string `json:"delegator_role,omitempty"`

	// API metadata
	API          string `json:"api,omitempty"`
	Method       string `json:"method,omitempty"`
	Action       string `json:"action,omitempty"`
	OriginServer string `json:"origin_server,omitempty"`

	// Asset context
	AssetID               string `json:"asset_id,omitempty"` // UUID
	AssetName             string `json:"asset_name,omitempty"`
	AssetShortDescription string `json:"asset_sort_discription,omitempty"` // sic — Java schema typo
	AssetType             string `json:"asset_type,omitempty"`
	AssetAccessPolicy     string `json:"asset_access_policy,omitempty"`
	AssetOrgID            string `json:"asset_org_id,omitempty"` // UUID
	AssetOrgName          string `json:"asset_org_name,omitempty"`
	AssetOrgType          string `json:"asset_org_type,omitempty"`
	AssetProviderID       string `json:"asset_provider_id,omitempty"` // UUID
	AssetProviderName     string `json:"asset_provider_name,omitempty"`

	// Metrics / workflow
	SizeBytes int64  `json:"size_bytes,omitempty"`
	Amount    string `json:"amount,omitempty"`     // decimal as string
	RequestID string `json:"request_id,omitempty"` // UUID

	// Classification
	LogType     LogType `json:"log_type,omitempty"`
	SandboxType string  `json:"sandbox_type,omitempty"`

	// Technical
	IPAddress string `json:"ip_address,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`

	// Time — Java LocalDateTime string, stored verbatim
	CreatedAt string `json:"created_at,omitempty"`

	// Extensible
	Context json.RawMessage `json:"context,omitempty"`
}

// rolePrecedence picks the single "effective role" the Java schema expects
// from the JWT's role list.
var rolePrecedence = []string{"cos_admin", "org_admin", "provider", "consumer"}

// EffectiveRole reduces a role list to the highest-precedence platform role;
// falls back to the first role when none match.
func EffectiveRole(roles []string) string {
	for _, want := range rolePrecedence {
		for _, r := range roles {
			if r == want {
				return want
			}
		}
	}
	if len(roles) > 0 {
		return roles[0]
	}
	return ""
}

// UnmarshalJSON decodes a Record and reads amount as either a JSON number
// (the Java controlplane: BigDecimal) or a decimal string (Go publishers).
// Without this, one numeric amount fails the whole event and the consumer
// dead-letters it. The number's text is kept as is (no float rounding).
// Marshalling is unchanged: amount stays a string.
func (r *Record) UnmarshalJSON(b []byte) error {
	type plain Record // same fields, no methods: no recursion
	aux := struct {
		*plain
		Amount json.RawMessage `json:"amount,omitempty"` // shadows plain.Amount
	}{plain: (*plain)(r)}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	amount, err := decodeAmount(aux.Amount)
	if err != nil {
		return err
	}
	r.Amount = amount
	return nil
}

// decodeAmount returns the decimal text of a number or string; "" for absent
// or null.
func decodeAmount(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", err
		}
		return s, nil
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return "", fmt.Errorf("audit: amount must be a number or a string: %w", err)
	}
	return n.String(), nil
}

// Gateway security event names — only these traffic classes are shipped to
// the durable gateway_access_log; ordinary 2xx traffic stays in stdout logs.
const (
	EventAuthFailed    = "AUTH_FAILED"     // 401: token / workload / appID rejected
	EventAccessDenied  = "ACCESS_DENIED"   // 403: FGA relation check denied
	EventRouteNotFound = "ROUTE_NOT_FOUND" // 404: no upstream matched
	EventUpstreamError = "UPSTREAM_ERROR"  // 5xx from / on behalf of upstream
)

// GatewayEvent is the wire format consumed by the controlplane's
// GatewayLogConsumer and persisted to gateway_access_log. Field names match
// the Java entity / table columns.
type GatewayEvent struct {
	RequestID string `json:"request_id,omitempty"`
	// TraceID is the W3C trace id of the request, when tracing is active, so an
	// audited security outcome joins the distributed trace and the diagnostic
	// logs on one key. omitempty + a Vert.x consumer (which ignores unknown JSON
	// fields) makes this additive: the controlplane persists it once its
	// gateway_access_log entity/table gains a trace_id column, and ignores it
	// harmlessly until then.
	TraceID     string          `json:"trace_id,omitempty"`
	Event       string          `json:"event"`
	UserID      string          `json:"user_id,omitempty"` // UUID when known
	Method      string          `json:"method,omitempty"`
	API         string          `json:"api,omitempty"`
	Status      int             `json:"status,omitempty"`
	AuthPath    string          `json:"auth_path,omitempty"` // jwt | hmac | appid | none
	FgaRelation string          `json:"fga_relation,omitempty"`
	FgaResource string          `json:"fga_resource,omitempty"`
	Upstream    string          `json:"upstream,omitempty"`
	IPAddress   string          `json:"ip_address,omitempty"`
	UserAgent   string          `json:"user_agent,omitempty"`
	Detail      json.RawMessage `json:"detail,omitempty"`
	CreatedAt   string          `json:"created_at,omitempty"` // LocalDateTime string
}

// NewGatewayEvent stamps the timestamp; callers fill the rest.
func NewGatewayEvent(event string) *GatewayEvent {
	return &GatewayEvent{
		Event:     event,
		CreatedAt: time.Now().UTC().Format(createdAtLayout),
	}
}
