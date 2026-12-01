package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidVaultName(t *testing.T) {
	ok := []string{"default", "work", "client-a", "a", "A1._-", strings.Repeat("v", 64)}
	for _, name := range ok {
		if !ValidVaultName(name) {
			t.Errorf("%q should be accepted", name)
		}
	}
	bad := []string{"", ".", "..", "../escape", "a/b", "a\\b", ".hidden", "-lead", "_lead",
		strings.Repeat("v", 65), "name with space", "näme", "a\x00b"}
	for _, name := range bad {
		if ValidVaultName(name) {
			t.Errorf("%q should be rejected", name)
		}
	}
}

func TestVaultDirStaysInsideDataDir(t *testing.T) {
	data := t.TempDir()
	dir, err := VaultDir(data, "work")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(data, VaultsDir, "work"); dir != want {
		t.Fatalf("VaultDir = %q want %q", dir, want)
	}
	// An empty name is the documented default.
	dir, err = VaultDir(data, "")
	if err != nil || filepath.Base(dir) != DefaultVault {
		t.Fatalf("empty name should resolve to %s: %q %v", DefaultVault, dir, err)
	}
	for _, name := range []string{"..", "../..", "a/../../b", "/etc", "./x"} {
		if _, err := VaultDir(data, name); !errors.Is(err, ErrVaultName) {
			t.Errorf("VaultDir(%q) should fail with ErrVaultName, got %v", name, err)
		}
	}
	path, err := VaultPath(data, "work")
	if err != nil || filepath.Base(path) != "vault.dat" {
		t.Fatalf("VaultPath: %q %v", path, err)
	}
}

func TestEnsureLayoutMigratesLegacyVault(t *testing.T) {
	data := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(data, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("vault.dat", "vault-bytes")
	write("vault.dat.bak.1", "backup-1")
	write("audit.log", "audit-chain")
	write("known_hosts", "host key")

	moved, err := EnsureLayout(data)
	if err != nil || !moved {
		t.Fatalf("first migration: moved=%v err=%v", moved, err)
	}
	defaultDir := filepath.Join(data, VaultsDir, DefaultVault)
	for name, want := range map[string]string{
		"vault.dat": "vault-bytes", "vault.dat.bak.1": "backup-1",
		"audit.log": "audit-chain", "known_hosts": "host key",
	} {
		got, err := os.ReadFile(filepath.Join(defaultDir, name))
		if err != nil || string(got) != want {
			t.Errorf("%s: %q %v", name, got, err)
		}
		if _, err := os.Stat(filepath.Join(data, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s should no longer exist at the old location", name)
		}
	}

	// Idempotent: a second run has nothing to do.
	moved, err = EnsureLayout(data)
	if err != nil || moved {
		t.Fatalf("second migration should be a no-op: moved=%v err=%v", moved, err)
	}

	// Ambiguous: both layouts present at once.
	write("vault.dat", "legacy-again")
	if _, err := EnsureLayout(data); !errors.Is(err, ErrAmbiguousLayout) {
		t.Fatalf("ambiguous layout should be refused, got %v", err)
	}
}

func TestEnsureLayoutOnFreshInstall(t *testing.T) {
	data := t.TempDir()
	moved, err := EnsureLayout(data)
	if err != nil || moved {
		t.Fatalf("fresh install: moved=%v err=%v", moved, err)
	}
	if names, err := ListVaults(data); err != nil || len(names) != 0 {
		t.Fatalf("no vaults expected: %v %v", names, err)
	}
}

func TestListVaults(t *testing.T) {
	data := t.TempDir()
	for _, name := range []string{"default", "work", ".git", "not a vault"} {
		if err := os.MkdirAll(filepath.Join(data, VaultsDir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(data, VaultsDir, "stray-file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	names, err := ListVaults(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 || names[0] != "default" || names[1] != "work" {
		t.Fatalf("ListVaults = %#v, want only the valid vault directories", names)
	}
}
