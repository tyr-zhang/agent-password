package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/store"
)

const (
	migratePassword = "migration-source-password"
	migrateCanary   = "daemon-migration-canary-4b1d"
)

func exportArchive(t *testing.T, d *Daemon, vault, output string) protocol.Response {
	t.Helper()
	resp := d.dispatch(protocol.Request{Op: "vault.export", Vault: vault, Args: map[string]any{"output": output}})
	if !resp.OK {
		t.Fatalf("export: %+v", resp.Error)
	}
	return resp
}

func importArchive(t *testing.T, d *Daemon, archive, as string) protocol.Response {
	t.Helper()
	args := map[string]any{"from": archive}
	if as != "" {
		args["as"] = as
	}
	return d.dispatch(protocol.Request{Op: "vault.import", Args: args})
}

func TestVaultExportImportThroughDispatch(t *testing.T) {
	src := newTestDaemon(t)
	initVault(t, src, store.DefaultVault, migratePassword)
	addCredential(t, src, store.DefaultVault, "migrated", migrateCanary)
	archive := filepath.Join(t.TempDir(), "vaults.tar.gz")
	resp := exportArchive(t, src, store.DefaultVault, archive)
	if got := resp.Result["status"]; got != "exported" {
		t.Fatalf("unexpected result: %+v", resp.Result)
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatal(err)
	}

	dst := newTestDaemon(t)
	if resp := importArchive(t, dst, archive, ""); !resp.OK {
		t.Fatalf("import: %+v", resp.Error)
	}
	unlock := dst.dispatch(protocol.Request{Op: "unlock", Vault: store.DefaultVault,
		Args: map[string]any{"password": migratePassword}})
	if !unlock.OK {
		t.Fatalf("unlock imported vault: %+v", unlock.Error)
	}
	listed := dst.dispatch(protocol.Request{Op: "cred.list", Vault: store.DefaultVault})
	creds, _ := listed.Result["credentials"].([]store.PublicCredential)
	if len(creds) != 1 || creds[0].Label != "migrated" {
		t.Fatalf("imported credentials: %+v", listed.Result)
	}
}

func TestVaultImportRefusesExistingAndUnlocked(t *testing.T) {
	src := newTestDaemon(t)
	initVault(t, src, store.DefaultVault, migratePassword)
	archive := filepath.Join(t.TempDir(), "vaults.tar.gz")
	exportArchive(t, src, store.DefaultVault, archive)

	// The same vault name on the source already exists on the destination.
	locked := src.dispatch(protocol.Request{Op: "lock", Vault: store.DefaultVault})
	if !locked.OK {
		t.Fatalf("lock: %+v", locked.Error)
	}
	if resp := importArchive(t, src, archive, ""); resp.OK || resp.Error.Code != protocol.CodeExists {
		t.Fatalf("expected EXISTS, got %+v", resp)
	}

	dst := newTestDaemon(t)
	initVault(t, dst, "work", "destination-password")
	if resp := importArchive(t, dst, archive, "work"); resp.OK || resp.Error.Code != protocol.CodeLocked {
		t.Fatalf("expected LOCKED for an unlocked target, got %+v", resp)
	}
}

func TestVaultImportEvictsCachedState(t *testing.T) {
	src := newTestDaemon(t)
	initVault(t, src, store.DefaultVault, migratePassword)
	archive := filepath.Join(t.TempDir(), "vaults.tar.gz")
	exportArchive(t, src, store.DefaultVault, archive)

	dst := newTestDaemon(t)
	before, err := dst.vault("work")
	if err != nil {
		t.Fatal(err)
	}
	if resp := dst.dispatch(protocol.Request{Op: "status", Vault: "work"}); !resp.OK {
		t.Fatalf("status before import: %+v", resp.Error)
	}
	if resp := importArchive(t, dst, archive, "work"); !resp.OK {
		t.Fatalf("import: %+v", resp.Error)
	}
	if d := dst.vaults["work"]; d != nil && d == before {
		t.Fatal("import kept the stale vault state")
	}
	after, err := dst.vault("work")
	if err != nil || after == before {
		t.Fatalf("vault state was not rebuilt: %v", err)
	}
	unlock := dst.dispatch(protocol.Request{Op: "unlock", Vault: "work",
		Args: map[string]any{"password": migratePassword}})
	if !unlock.OK {
		t.Fatalf("unlock renamed vault: %+v", unlock.Error)
	}
}

func TestVaultExportRefusesLockedVault(t *testing.T) {
	d := newTestDaemon(t)
	initVault(t, d, store.DefaultVault, migratePassword)
	first := filepath.Join(t.TempDir(), "unlocked.tar.gz")
	exportArchive(t, d, store.DefaultVault, first)

	if resp := d.dispatch(protocol.Request{Op: "lock", Vault: store.DefaultVault}); !resp.OK {
		t.Fatalf("lock: %+v", resp.Error)
	}
	second := filepath.Join(t.TempDir(), "locked.tar.gz")
	resp := d.dispatch(protocol.Request{Op: "vault.export", Vault: store.DefaultVault,
		Args: map[string]any{"output": second}})
	if resp.OK || resp.Error.Code != protocol.CodeLocked {
		t.Fatalf("expected LOCKED for a locked vault, got %+v", resp)
	}
	if _, err := os.Stat(second); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("locked export wrote an archive: %v", err)
	}
}

func TestVaultExportRequiresAbsolutePath(t *testing.T) {
	d := newTestDaemon(t)
	initVault(t, d, store.DefaultVault, migratePassword)
	resp := d.dispatch(protocol.Request{Op: "vault.export", Args: map[string]any{"output": "relative.tar.gz"}})
	if resp.OK || resp.Error.Code != protocol.CodeBadArgs {
		t.Fatalf("expected BAD_ARGS, got %+v", resp)
	}
	named := d.dispatch(protocol.Request{Op: "vault.export",
		Args: map[string]any{"output": filepath.Join(t.TempDir(), "x.tar.gz")}})
	if named.OK || named.Error.Code != protocol.CodeBadArgs {
		t.Fatalf("export without a vault name must fail, got %+v", named)
	}
}
