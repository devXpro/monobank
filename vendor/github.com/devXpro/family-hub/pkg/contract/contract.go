// Package contract is the public contract between the family hub and its modules (docs/CONTRACT.md).
//
// This file is frozen (docs/PLAN.md §5.3): it holds the wire types and names. Parsing, validation and the
// identity verifier live in the other files of this package.
package contract

// Version is the contract version a manifest declares in "contract".
const Version = 1

// ManifestFile is the manifest's file name at the module's path in its repo.
const ManifestFile = "hub-module.yaml"

// IdentityHeader carries the hub-signed identity JWT on every request the hub sends to a module.
const IdentityHeader = "X-Hub-Identity"

// PublicHeader carries the hub-signed token of a request to the public sub-path of a module's app API
// (<http.api>/public/...): no person, no account, only proof that the request came through the hub.
const PublicHeader = "X-Hub-Public"

// Scopes of a hub-signed request (claim "scp").
const (
	ScopeMCP    = "mcp"    // MCP traffic from an assistant
	ScopeStatus = "status" // GET /hub/v1/status
	ScopeSetup  = "setup"  // GET and PUT /hub/v1/setup
	ScopeDelete = "delete" // DELETE /hub/v1/account and DELETE /hub/v1/person/{person}
	ScopeApp    = "app"    // <http.api>/...: a native app with an OAuth token of the person
	ScopePublic = "public" // <http.api>/public/...: X-Hub-Public only, never in X-Hub-Identity
)

// Clients a hub-signed request can come from (claim "clt").
const (
	ClientChatGPT = "chatgpt"
	ClientClaude  = "claude"
	ClientHub     = "hub" // the hub itself: status, setup and delete calls, and the public sub-path
	ClientApp     = "app" // a native app (claim "app" names it), at the app API
)

// The scope and the client of the old ChatGPT Sites' REST calls to /api/v1 of a module with legacy_rest.
const (
	// ScopeREST was the "scp" of a Site's call.
	//
	// Deprecated: the hub no longer sends it since card H3 removed the Sites' door; it stays so that modules that
	// still name it build.
	ScopeREST = "rest"
	// ClientSite was the "clt" of a Site's call.
	//
	// Deprecated: the hub no longer sends it since card H3 removed the Sites' door; it stays so that modules that
	// still name it build.
	ClientSite = "site"
)

// Paths every module serves besides its health and MCP paths.
const (
	PathStatus  = "/hub/v1/status"
	PathSetup   = "/hub/v1/setup"
	PathAccount = "/hub/v1/account"
)

// PathPerson is DELETE /hub/v1/person/{person}, which a module with person_delete serves: the hub erases one person
// of an account who was removed or deactivated. As a pattern of net/http's ServeMux: mux.Handle("DELETE
// "+contract.PathPerson, ...), then r.PathValue("person"). PersonPath gives the path of one person.
const PathPerson = "/hub/v1/person/{person}"

// PersonPath is PathPerson for person p (an id the hub made, so it needs no escaping).
func PersonPath(p string) string { return "/hub/v1/person/" + p }

// Environment variables the deployer sets for a module. They name files and directories, never hold secrets.
//
//nolint:gosec // G101: these are variable names, not credentials
const (
	EnvModuleID   = "HUB_MODULE_ID"
	EnvIssuer     = "HUB_ISSUER"
	EnvJWKSFile   = "HUB_JWKS_FILE"   // /run/hub/identity.jwks
	EnvSecretsDir = "HUB_SECRETS_DIR" // /run/secrets: one file per manifest secret
	EnvDataDir    = "HUB_DATA_DIR"    // /data, when storage.volume is true
	EnvDBURLFile  = "HUB_DB_URL_FILE" // /run/secrets/HUB_DB_URL, when storage.database is set
	EnvKEKFile    = "HUB_KEK_FILE"    // /run/secrets/HUB_KEK: 32 random bytes, base64, for per-account envelope encryption
)

// Limits of the identity token and of request bodies.
const (
	IdentityTTLSeconds  = 60      // exp - iat at most
	IdentitySkewSeconds = 5       // allowed clock skew on iat and exp
	ReplayWindowSeconds = 120     // a jti must not repeat within this window
	MaxBodyBytes        = 1 << 20 // the hub refuses bigger request bodies with 413
	MaxPublicBodyBytes  = 8 << 10 // the same for the public sub-path of the app API
)

// Access values of a tool.
const (
	AccessRead  = "read"
	AccessWrite = "write"
)

// Database kinds the deployer can run for a module.
const (
	DatabaseMongo    = "mongo"
	DatabasePostgres = "postgres"
)

// Types of a setup field.
const (
	FieldText   = "text"
	FieldSecret = "secret"
)

// Manifest is the content of hub-module.yaml.
type Manifest struct {
	Contract    int                `yaml:"contract" json:"contract"`
	ID          string             `yaml:"id" json:"id"`
	Name        string             `yaml:"name" json:"name"`
	Description string             `yaml:"description" json:"description"`
	Version     string             `yaml:"version" json:"version"`
	HTTP        HTTP               `yaml:"http" json:"http"`
	Tools       []Tool             `yaml:"tools" json:"tools"`
	Processes   map[string]Process `yaml:"processes,omitempty" json:"processes,omitempty"`
	Storage     Storage            `yaml:"storage" json:"storage"`
	Egress      []string           `yaml:"egress,omitempty" json:"egress,omitempty"`
	Setup       []SetupField       `yaml:"setup,omitempty" json:"setup,omitempty"`
	Secrets     []string           `yaml:"secrets,omitempty" json:"secrets,omitempty"`
	Limits      Limits             `yaml:"limits,omitempty" json:"limits,omitzero"`
	// LegacyREST opened /api/v1/* of the module to the old ChatGPT Sites.
	//
	// Deprecated: ignored since card H3, which removed the Sites' door: nothing is served for it. Parse still
	// accepts the field, so a manifest at a commit recorded before (a restart, a rebuild, a rollback) still parses.
	LegacyREST bool `yaml:"legacy_rest,omitempty" json:"legacy_rest,omitempty"`
	// PersonDelete declares DELETE /hub/v1/person/{person} (PathPerson): the hub calls it when a person is removed or
	// deactivated, and conformance checks it. A module without it keeps a removed person's data until the account goes.
	PersonDelete bool `yaml:"person_delete,omitempty" json:"person_delete,omitempty"`
}

// HTTP is where the module's main process listens.
type HTTP struct {
	Port   int    `yaml:"port" json:"port"`
	Health string `yaml:"health" json:"health"` // e.g. "/healthz": GET, no identity, 200 once ready
	MCP    string `yaml:"mcp" json:"mcp"`       // e.g. "/mcp": MCP Streamable HTTP
	// API is optional, e.g. "/api": the app API, reached at https://<hub>/api/<id>/... by native apps (scope app)
	// and, below <API>/public/, by anyone through the hub (X-Hub-Public).
	API string `yaml:"api,omitempty" json:"api,omitempty"`
}

// Tool is one MCP tool as the consent screen shows it. It must match the module's tools/list.
type Tool struct {
	Name        string `yaml:"name" json:"name"`
	Title       string `yaml:"title" json:"title"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	Access      string `yaml:"access" json:"access"` // AccessRead or AccessWrite
}

// Process is an extra process run from the module's image, e.g. a background worker. It has no port.
type Process struct {
	Command []string `yaml:"command" json:"command"`
}

// Storage is what the deployer provides for the module's data.
type Storage struct {
	Volume   bool   `yaml:"volume" json:"volume"`                         // a writable /data
	Database string `yaml:"database,omitempty" json:"database,omitempty"` // "", DatabaseMongo or DatabasePostgres
}

// SetupField is one field of the per-account setup form the hub renders, e.g. a portal login.
type SetupField struct {
	Key      string            `yaml:"key" json:"key"`
	Label    map[string]string `yaml:"label" json:"label"` // language code ("ru", "en") -> label
	Type     string            `yaml:"type" json:"type"`   // FieldText or FieldSecret
	Required bool              `yaml:"required,omitempty" json:"required,omitempty"`
}

// Limits are the module's resource requests; the deployer caps them (docs/PLAN.md §5.8).
type Limits struct {
	Memory string  `yaml:"memory,omitempty" json:"memory,omitempty"` // e.g. "512m", "1g"
	CPUs   float64 `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	PIDs   int     `yaml:"pids,omitempty" json:"pids,omitempty"`
}

// IdentityClaims are the claims of the identity JWT (docs/PLAN.md §5.4).
type IdentityClaims struct {
	Issuer    string `json:"iss"`
	Audience  string `json:"aud"`           // the module id
	Subject   string `json:"sub,omitempty"` // the person id; never empty but in an X-Hub-Public token
	Account   string `json:"acc,omitempty"` // the account id; never empty but in an X-Hub-Public token
	Name      string `json:"name"`          // the person's display name
	Role      string `json:"role"`          // "owner" or "member"
	Client    string `json:"clt"`           // ClientChatGPT, ClientClaude, ClientApp or ClientHub
	Scope     string `json:"scp"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
	ID        string `json:"jti"`
	Method    string `json:"htm"`
	Target    string `json:"htu"`           // the path and raw query exactly as the module receives them
	BodyHash  string `json:"bh"`            // base64url, no padding, of sha256(body); the hash of an empty body when there is none
	App       string `json:"app,omitempty"` // the native app's id (e.g. "voxbridge") when clt is ClientApp, else absent
}

// Status is the answer of GET /hub/v1/status. Detail is short and never holds personal data.
type Status struct {
	Configured bool   `json:"configured"`
	Healthy    bool   `json:"healthy"`
	Detail     string `json:"detail,omitempty"`
}

// SetupState is the answer of GET and PUT /hub/v1/setup: which fields are set, never their values.
type SetupState struct {
	Fields     map[string]bool `json:"fields"`
	Configured bool            `json:"configured"`
	Error      string          `json:"error,omitempty"` // e.g. "invalid_credentials" after a failed check
}

// SetupRequest is the body of PUT /hub/v1/setup.
type SetupRequest struct {
	Values map[string]string `json:"values"`
}
