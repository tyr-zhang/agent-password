package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/store"
)

// newTestDaemon builds a daemon over a temporary data directory without
// listening on a socket, so vault isolation can be exercised directly.
func newTestDaemon(t *testing.T) *Daemon {
	t.Helper()
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)
	d, err := New(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Stop)
	return d
}

// initVault creates and unlocks one vault, returning its state.
func initVault(t *testing.T, d *Daemon, name, password string) *vaultState {
	t.Helper()
	v, err := d.vault(name)
	if err != nil {
		t.Fatalf("resolve vault %s: %v", name, err)
	}
	if err := os.MkdirAll(v.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := &store.Body{Schema: 1, UpdatedAt: time.Now().UTC(),
		Credentials: []store.Credential{}}
	if err := v.store.Create(password, body); err != nil {
		t.Fatalf("create vault %s: %v", name, err)
	}
	resp := d.dispatch(protocol.Request{Op: "unlock", Vault: name,
		Args: map[string]any{"password": password}})
	if !resp.OK {
		t.Fatalf("unlock %s: %+v", name, resp.Error)
	}
	return v
}

func addCredential(t *testing.T, d *Daemon, vault, label, canary string) {
	t.Helper()
	resp := d.dispatch(protocol.Request{Op: "cred.add", Vault: vault, Args: map[string]any{
		"kind": "envvar", "label": label,
		"secret": map[string]any{"vars": map[string]any{"TOKEN": canary}},
	}})
	if !resp.OK {
		t.Fatalf("cred.add in %s: %+v", vault, resp.Error)
	}
}

func TestVaultsAreIsolated(t *testing.T) {
	const canaryA = "vault-a-canary-11112222"
	const canaryB = "vault-b-canary-33334444"
	d := newTestDaemon(t)
	initVault(t, d, "alpha", "pass-alpha")
	initVault(t, d, "beta", "pass-beta")
	addCredential(t, d, "alpha", "only-in-alpha", canaryA)
	addCredential(t, d, "beta", "only-in-beta", canaryB)

	// Credentials do not cross.
	resp := d.dispatch(protocol.Request{Op: "cred.list", Vault: "beta"})
	if !resp.OK {
		t.Fatalf("cred.list beta: %+v", resp.Error)
	}
	listed, ok := resp.Result["credentials"].([]store.PublicCredential)
	if !ok || len(listed) != 1 {
		t.Fatalf("beta should list exactly its own credential: %#v", resp.Result["credentials"])
	}
	for _, c := range listed {
		if c.Label == "only-in-alpha" {
			t.Fatal("beta listed a credential that belongs to alpha")
		}
	}
	resp = d.dispatch(protocol.Request{Op: "cred.show", Vault: "beta",
		Args: map[string]any{"id": "only-in-alpha"}})
	if resp.OK {
		t.Fatal("beta resolved alpha's credential by label")
	}

	// Redactors do not cross: beta's scrubber must not know alpha's secret.
	alpha, _ := d.vault("alpha")
	beta, _ := d.vault("beta")
	for _, s := range beta.redactor.Secrets() {
		if s == canaryA {
			t.Fatal("alpha's secret was registered with beta's redactor")
		}
	}
	if !containsString(alpha.redactor.Secrets(), canaryA) {
		t.Fatal("alpha's own secret should be registered with its redactor")
	}
}

func TestFillHandleDoesNotCrossVaults(t *testing.T) {
	d := newTestDaemon(t)
	initVault(t, d, "alpha", "pass-alpha")
	initVault(t, d, "beta", "pass-beta")
	addCredential(t, d, "alpha", "shared-label", "handle-canary-5678")

	resp := d.dispatch(protocol.Request{Op: "fill.issue", Vault: "alpha",
		Args: map[string]any{"cred": "shared-label", "fields": []string{"TOKEN"}}})
	if !resp.OK {
		t.Fatalf("fill.issue in alpha: %+v", resp.Error)
	}
	handle, _ := resp.Result["handle"].(string)
	if handle == "" {
		t.Fatalf("no handle in %+v", resp.Result)
	}

	resp = d.dispatch(protocol.Request{Op: "fill.apply", Vault: "beta",
		Args: map[string]any{"handle": handle, "argv": []string{"true"}}})
	if resp.OK {
		t.Fatal("a handle issued in alpha was applied in beta")
	}
	// The same handle still works in its own vault.
	resp = d.dispatch(protocol.Request{Op: "fill.apply", Vault: "alpha",
		Args: map[string]any{"handle": handle, "argv": []string{"true"}}})
	if !resp.OK {
		t.Fatalf("handle should still be valid in alpha: %+v", resp.Error)
	}
}

func TestLockScope(t *testing.T) {
	d := newTestDaemon(t)
	alpha := initVault(t, d, "alpha", "pass-alpha")
	beta := initVault(t, d, "beta", "pass-beta")

	// Plain lock closes only the addressed vault.
	if resp := d.dispatch(protocol.Request{Op: "lock", Vault: "alpha"}); !resp.OK {
		t.Fatalf("lock alpha: %+v", resp.Error)
	}
	if alpha.sess.IsUnlocked() {
		t.Fatal("alpha should be locked")
	}
	if !beta.sess.IsUnlocked() {
		t.Fatal("beta must stay unlocked when alpha is locked")
	}
	// A locked vault refuses admin operations with the locked code.
	resp := d.dispatch(protocol.Request{Op: "cred.list", Vault: "alpha"})
	if resp.OK || resp.Error.Code != protocol.CodeLocked {
		t.Fatalf("locked vault should answer CodeLocked: %+v", resp)
	}

	// --all closes every open vault.
	if resp := d.dispatch(protocol.Request{Op: "lock", Vault: "beta",
		Args: map[string]any{"all": true}}); !resp.OK {
		t.Fatalf("lock --all: %+v", resp.Error)
	}
	if beta.sess.IsUnlocked() {
		t.Fatal("lock --all left beta unlocked")
	}
}

func TestVaultListAndNameValidation(t *testing.T) {
	d := newTestDaemon(t)
	initVault(t, d, "alpha", "pass-alpha")

	resp := d.dispatch(protocol.Request{Op: "vault.list"})
	if !resp.OK {
		t.Fatalf("vault.list: %+v", resp.Error)
	}
	vaults, ok := resp.Result["vaults"].([]map[string]any)
	if !ok || len(vaults) == 0 {
		t.Fatalf("vault.list returned no usable list: %#v", resp.Result["vaults"])
	}
	byName := map[string]map[string]any{}
	for _, v := range vaults {
		byName[v["name"].(string)] = v
	}
	if a := byName["alpha"]; a == nil || a["initialized"] != true || a["unlocked"] != true {
		t.Fatalf("alpha should be listed as initialized and unlocked: %+v", byName)
	}
	// The default vault is always listed, even before it exists.
	if dft := byName[store.DefaultVault]; dft == nil || dft["initialized"] != false {
		t.Fatalf("default should be listed as uninitialized: %+v", byName)
	}

	for _, bad := range []string{"../escape", "a/b", "."} {
		resp := d.dispatch(protocol.Request{Op: "status", Vault: bad})
		if resp.OK || resp.Error.Code != protocol.CodeBadArgs {
			t.Fatalf("vault name %q should be rejected: %+v", bad, resp)
		}
	}
	// A rejected name must not have created anything on disk.
	entries, _ := os.ReadDir(filepath.Join(d.dataDir, store.VaultsDir))
	for _, e := range entries {
		if strings.Contains(e.Name(), "..") || strings.Contains(e.Name(), "escape") {
			t.Fatalf("a rejected vault name created %q", e.Name())
		}
	}
}

func TestLegacyLayoutMigratedOnStart(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "vault.dat"), []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := New(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Stop)
	if !d.migrated || d.layoutErr != nil {
		t.Fatalf("expected a migration: migrated=%v err=%v", d.migrated, d.layoutErr)
	}
	moved := filepath.Join(home, store.VaultsDir, store.DefaultVault, "vault.dat")
	if data, err := os.ReadFile(moved); err != nil || string(data) != "legacy" {
		t.Fatalf("legacy vault was not moved: %q %v", data, err)
	}
	v, err := d.vault("")
	if err != nil {
		t.Fatal(err)
	}
	if v.store.Path() != moved {
		t.Fatalf("default vault should resolve to %q, got %q", moved, v.store.Path())
	}
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
