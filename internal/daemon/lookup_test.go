package daemon

import (
	"testing"

	"github.com/tyr-zhang/agent-password/internal/store"
)

func TestFindCredentialIndex(t *testing.T) {
	body := &store.Body{Credentials: []store.Credential{
		{ID: "cred_a", Label: "deploy"},
		{ID: "cred_b", Label: "backup"},
	}}
	cases := map[string]int{"deploy": 0, "backup": 1, "cred_a": 0, "cred_b": 1, "missing": -1}
	for ref, want := range cases {
		if got := findCredentialIndex(body, ref); got != want {
			t.Errorf("findCredentialIndex(%q)=%d want %d", ref, got, want)
		}
	}
}

func TestLabelWinsOverAnotherCredentialsID(t *testing.T) {
	body := &store.Body{Credentials: []store.Credential{
		{ID: "cred_a", Label: "cred_b"},
		{ID: "cred_b", Label: "backup"},
	}}
	if got := findCredentialIndex(body, "cred_b"); got != 0 {
		t.Fatalf("label must win over ID: got index %d", got)
	}
}

func TestValidateEnvVarSecret(t *testing.T) {
	ok := store.Secret{Vars: map[string]string{"A_TOKEN": "a", "B_TOKEN": "b"}}
	if err := validateSecret(store.KindEnvVar, &ok); err != nil {
		t.Fatalf("multi-variable secret rejected: %v", err)
	}
	legacy := store.Secret{Key: "A_TOKEN", Value: "a"}
	if err := validateSecret(store.KindEnvVar, &legacy); err != nil {
		t.Fatalf("legacy pair rejected: %v", err)
	}
	bad := []store.Secret{
		{},
		{Vars: map[string]string{"2BAD": "a"}},
		{Vars: map[string]string{"HAS SPACE": "a"}},
		{Vars: map[string]string{"A_TOKEN": ""}},
	}
	for _, s := range bad {
		secret := s
		if err := validateSecret(store.KindEnvVar, &secret); err == nil {
			t.Fatalf("accepted invalid envvar secret: %#v", secret)
		}
	}
}

func TestSecretsOfIncludesEnvVarValues(t *testing.T) {
	body := &store.Body{Credentials: []store.Credential{{
		Kind: store.KindEnvVar, Label: "deploy",
		Secret: store.Secret{Key: "LEGACY", Value: "legacy-canary", Vars: map[string]string{"A_TOKEN": "map-canary"}},
	}}}
	var found int
	for _, s := range secretsOf(body) {
		if s == "legacy-canary" || s == "map-canary" {
			found++
		}
		if s == "A_TOKEN" || s == "LEGACY" {
			t.Fatalf("variable names must not be registered for redaction: %q", s)
		}
	}
	if found != 2 {
		t.Fatalf("redactor missed envvar values: %#v", secretsOf(body))
	}
}

func TestRetiredKindsAreRejectedButRemovable(t *testing.T) {
	for _, kind := range []store.Kind{store.KindLegacyServer, store.KindLegacyAPIKey} {
		if store.ValidKind(kind) {
			t.Fatalf("%s should no longer be creatable", kind)
		}
		guidance, retired := store.RetiredKind(kind)
		if !retired || guidance == "" {
			t.Fatalf("%s should report replacement guidance", kind)
		}
	}
	// A vault still containing one must stay listable and removable, so the
	// credential lookup keeps resolving it by label and id.
	body := &store.Body{Credentials: []store.Credential{
		{ID: "cred_old", Kind: store.KindLegacyServer, Label: "legacy-host"},
	}}
	if idx := findCredentialIndex(body, "legacy-host"); idx != 0 {
		t.Fatalf("a retired-kind credential must still be findable: %d", idx)
	}
	if _, retired := store.RetiredKind(store.KindSSH); retired {
		t.Fatal("a current kind must not be reported as retired")
	}
}

func TestValidateSecretPerKind(t *testing.T) {
	ok := []struct {
		kind   store.Kind
		secret store.Secret
	}{
		{store.KindSSH, store.Secret{Host: "h", ServerUser: "u", Password: "p"}},
		{store.KindSSH, store.Secret{Host: "h", ServerUser: "u", KeyPath: "/k"}},
		{store.KindDB, store.Secret{Protocol: "mysql", Host: "h", ServerUser: "u", Password: "p"}},
		{store.KindDB, store.Secret{Protocol: "postgres", Host: "h", ServerUser: "u", Password: "p"}},
		// Redis may be unauthenticated.
		{store.KindRedis, store.Secret{Host: "h"}},
		// The api origin is pinned where the credential is written; plain
		// http survives only on the machine talking to itself.
		{store.KindAPI, store.Secret{Host: "https://api.example.com", Token: "t"}},
		{store.KindAPI, store.Secret{Host: "http://127.0.0.1:8765", Token: "t"}},
		{store.KindAPI, store.Secret{Host: "https://api.example.com", Token: "t", Auth: "header", Header: "X-Api-Key"}},
	}
	for _, tc := range ok {
		s := tc.secret
		if err := validateSecret(tc.kind, &s); err != nil {
			t.Errorf("%s secret rejected: %v", tc.kind, err)
		}
	}
	bad := []struct {
		kind   store.Kind
		secret store.Secret
	}{
		{store.KindSSH, store.Secret{Host: "h", ServerUser: "u"}},                                  // no auth material
		{store.KindDB, store.Secret{Protocol: "redis", Host: "h", ServerUser: "u", Password: "p"}}, // redis is its own kind now
		{store.KindDB, store.Secret{Protocol: "mysql", Host: "h", ServerUser: "u"}},                // no password
		{store.KindRedis, store.Secret{Password: "p"}},                                             // no host
		{store.KindAPI, store.Secret{Token: "t"}},                                                  // no origin
		{store.KindAPI, store.Secret{Host: "http://api.example.com", Token: "t"}},                   // plain http off loopback
		{store.KindAPI, store.Secret{Host: "https://api.example.com/v1", Token: "t"}},               // a path is not an origin
		{store.KindAPI, store.Secret{Host: "https://api.example.com"}},                             // no token
		{store.KindAPI, store.Secret{Host: "https://api.example.com", Token: "t", Auth: "digest"}}, // unknown auth
		{store.KindAPI, store.Secret{Host: "https://api.example.com", Token: "t", Auth: "header"}}, // no header name
	}
	for _, tc := range bad {
		s := tc.secret
		if err := validateSecret(tc.kind, &s); err == nil {
			t.Errorf("%s secret should be rejected: %+v", tc.kind, tc.secret)
		}
	}
}

func TestActionKindPairing(t *testing.T) {
	want := map[string]store.Kind{
		"ssh": store.KindSSH, "sql": store.KindDB, "redis": store.KindRedis,
		"api": store.KindAPI, "env": store.KindEnvVar,
	}
	for action, kind := range want {
		if actionKind[action] != kind {
			t.Errorf("action %s should require %s, got %s", action, kind, actionKind[action])
		}
	}
	// fill is deliberately unpinned: the field decides, and fill apply carries
	// no credential of its own.
	if _, pinned := actionKind["fill"]; pinned {
		t.Error("fill must not be pinned to one credential kind")
	}
	if len(actionKind) != len(want) {
		t.Errorf("unexpected action pinned: %#v", actionKind)
	}
}
