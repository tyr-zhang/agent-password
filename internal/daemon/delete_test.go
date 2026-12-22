package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/store"
)

func deleteReq(name string, args map[string]any) protocol.Request {
	return protocol.Request{Op: "vault.delete", Vault: name, Args: args}
}

func lockVault(t *testing.T, d *Daemon, name string) {
	t.Helper()
	if resp := d.dispatch(protocol.Request{Op: "lock", Vault: name}); !resp.OK {
		t.Fatalf("lock %s: %+v", name, resp.Error)
	}
}

func TestVaultDeleteQuarantinesByDefault(t *testing.T) {
	d := newTestDaemon(t)
	initVault(t, d, "work", migratePassword)
	dir, err := store.VaultDir(d.dataDir, "work")
	if err != nil {
		t.Fatal(err)
	}
	lockVault(t, d, "work")

	resp := d.dispatch(deleteReq("work", map[string]any{"yes": true}))
	if !resp.OK {
		t.Fatalf("delete: %+v", resp.Error)
	}
	if resp.Result["status"] != "deleted" || resp.Result["hard"] != false {
		t.Fatalf("unexpected result: %+v", resp.Result)
	}
	to, _ := resp.Result["quarantine_path"].(string)
	if !strings.Contains(to, ".deleted") || !strings.Contains(to, "work-") {
		t.Fatalf("bad quarantine path %q", to)
	}
	if _, err := os.Stat(filepath.Join(to, "vault.dat")); err != nil {
		t.Fatalf("quarantined vault is missing: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("original directory still exists: %v", err)
	}
	if d.vaults["work"] != nil {
		t.Fatal("cached vault state survived deletion")
	}
}

func TestVaultDeleteHard(t *testing.T) {
	d := newTestDaemon(t)
	initVault(t, d, "work", migratePassword)
	dir, err := store.VaultDir(d.dataDir, "work")
	if err != nil {
		t.Fatal(err)
	}
	lockVault(t, d, "work")

	resp := d.dispatch(deleteReq("work", map[string]any{"yes": true, "hard": true}))
	if !resp.OK {
		t.Fatalf("hard delete: %+v", resp.Error)
	}
	if resp.Result["hard"] != true {
		t.Fatalf("unexpected result: %+v", resp.Result)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("vault directory still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(d.dataDir, ".deleted")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hard delete created a quarantine: %v", err)
	}
}

func TestVaultDeleteRefusesUnlockedAndMissingConfirmation(t *testing.T) {
	d := newTestDaemon(t)
	initVault(t, d, "work", migratePassword)

	resp := d.dispatch(deleteReq("work", map[string]any{"yes": true}))
	if resp.OK || resp.Error.Code != protocol.CodeLocked {
		t.Fatalf("expected LOCKED for an unlocked vault, got %+v", resp)
	}
	lockVault(t, d, "work")
	if resp := d.dispatch(deleteReq("work", map[string]any{})); resp.OK || resp.Error.Code != protocol.CodeBadArgs {
		t.Fatalf("expected BAD_ARGS without --yes, got %+v", resp)
	}
	if resp := d.dispatch(deleteReq("", map[string]any{"yes": true})); resp.OK || resp.Error.Code != protocol.CodeBadArgs {
		t.Fatalf("expected BAD_ARGS without a name, got %+v", resp)
	}
	dir, _ := store.VaultDir(d.dataDir, "work")
	if _, err := os.Stat(filepath.Join(dir, "vault.dat")); err != nil {
		t.Fatalf("refused delete removed the vault: %v", err)
	}
}
