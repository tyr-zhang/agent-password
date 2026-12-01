// Package store owns the encrypted vault file: its data model, atomic writes
// and backup rotation. It never logs or returns secret material to callers
// outside the unlocked daemon.
package store

import (
	"sort"
	"time"
)

type Kind string

const (
	KindWeb    Kind = "web"
	KindSSH    Kind = "ssh"
	KindDB     Kind = "db"
	KindRedis  Kind = "redis"
	KindEnvVar Kind = "envvar"

	// Removed kinds. Credentials written by an older version keep these
	// values; they stay listable and removable, but no action accepts them.
	KindLegacyServer Kind = "server"
	KindLegacyAPIKey Kind = "apikey"
)

func ValidKind(k Kind) bool {
	switch k {
	case KindWeb, KindSSH, KindDB, KindRedis, KindEnvVar:
		return true
	default:
		return false
	}
}

// RetiredKind reports a credential kind that older vaults may still contain,
// together with the guidance an operator needs to replace it.
func RetiredKind(k Kind) (string, bool) {
	switch k {
	case KindLegacyServer:
		return "re-add it as `agent-pwd cred add ssh|db|redis <label>`", true
	case KindLegacyAPIKey:
		return "store the token in an envvar credential instead", true
	default:
		return "", false
	}
}

// Secret holds the fields for all credential kinds. Only one shape is
// populated per kind; the whole struct lives inside the encrypted body.
type Secret struct {
	// web
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	TOTPSeed string `json:"totp_seed,omitempty"`
	URL      string `json:"url,omitempty"`

	// ssh, db, redis
	Protocol   string `json:"protocol,omitempty"` // db only: mysql | postgres
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	ServerUser string `json:"server_user,omitempty"`
	KeyPath    string `json:"key_path,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
	Database   string `json:"database,omitempty"`

	// environment variable
	Key   string `json:"key,omitempty"`
	Value string `json:"value,omitempty"`
	// Vars holds any number of environment variables. Key/Value above is the
	// legacy single-pair form and stays readable for vaults written before
	// this field existed.
	Vars map[string]string `json:"vars,omitempty"`
}

// EnvVars returns every environment variable this credential injects: the
// legacy key/value pair first, then Vars, which wins on a name collision.
func (s Secret) EnvVars() map[string]string {
	out := make(map[string]string, len(s.Vars)+1)
	if s.Key != "" {
		out[s.Key] = s.Value
	}
	for k, v := range s.Vars {
		out[k] = v
	}
	return out
}

// EnvKeys returns the names from EnvVars sorted, so injection order and
// reported names are deterministic.
func (s Secret) EnvKeys() []string {
	vars := s.EnvVars()
	out := make([]string, 0, len(vars))
	for k := range vars {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Credential metadata is safe to show; Secret is not.
type Credential struct {
	ID        string    `json:"id"`
	Kind      Kind      `json:"kind"`
	Label     string    `json:"label"`
	RiskLevel string    `json:"risk_level"` // normal | high
	Tags      []string  `json:"tags,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Secret    Secret    `json:"secret"`
}

// PublicCredential is the only credential representation allowed to reach a
// CLI response. It deliberately has no Secret field.
type PublicCredential struct {
	ID        string    `json:"id"`
	Kind      Kind      `json:"kind"`
	Label     string    `json:"label"`
	RiskLevel string    `json:"risk_level"`
	Tags      []string  `json:"tags,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func Public(c *Credential) PublicCredential {
	return PublicCredential{
		ID: c.ID, Kind: c.Kind, Label: c.Label, RiskLevel: c.RiskLevel,
		Tags: c.Tags, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
}

// Rule is an ordered policy rule. First match wins.
type Rule struct {
	ID        string `json:"id"`
	CredPat   string `json:"cred_pattern"`
	Action    string `json:"action"`
	Condition string `json:"condition,omitempty"` // "", sql_readonly
	Decision  string `json:"decision"`            // allow | confirm | deny
}

// Body is the plaintext vault body, encrypted as a single AES-GCM blob.
type Body struct {
	Schema      int          `json:"schema"`
	UpdatedAt   time.Time    `json:"updated_at"`
	Credentials []Credential `json:"credentials"`
	Policies    []Rule       `json:"policies"`
}
