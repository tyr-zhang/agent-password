package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tyr-zhang/agent-password/internal/crypto"
	"github.com/tyr-zhang/agent-password/internal/migrate"
	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/store"
)

// handleMigrate answers the vault-wide export/import operations. They are
// dispatched before a vault is resolved, so they work while everything is
// locked, and they never go through the unlocked-session gate.
func (d *Daemon) handleMigrate(req protocol.Request) protocol.Response {
	switch req.Op {
	case "vault.export":
		return d.exportVaults(req)
	case "vault.import":
		return d.importVaults(req)
	case "vault.delete":
		return d.deleteVault(req)
	default:
		return protocol.Fail(protocol.CodeBadArgs, "unknown operation")
	}
}

func (d *Daemon) exportVaults(req protocol.Request) protocol.Response {
	output := argString(req.Args, "output")
	if output == "" || !filepath.IsAbs(output) {
		return protocol.Fail(protocol.CodeBadArgs, "output must be an absolute path")
	}
	name := req.Vault
	if name == "" {
		return protocol.Fail(protocol.CodeBadArgs, "vault name is required")
	}
	if _, err := store.VaultDir(d.dataDir, name); err != nil {
		return protocol.Fail(protocol.CodeBadArgs, err.Error())
	}
	// Export reads only ciphertext, but the lock is still the boundary: a
	// locked vault must be unlocked by a human before it can be packaged.
	d.mu.RLock()
	v := d.vaults[name]
	unlocked := v != nil && v.sess.IsUnlocked()
	d.mu.RUnlock()
	if !unlocked {
		return protocol.Fail(protocol.CodeLocked,
			fmt.Sprintf("vault %q is locked; unlock it before exporting", name))
	}

	opts := migrate.ExportOptions{
		Output: output, Vault: name,
		WithAudit:      argBool(req.Args, "with_audit"),
		WithKnownHosts: argBool(req.Args, "with_known_hosts"),
		Force:          argBool(req.Args, "force"),
	}
	d.migrateMu.RLock()
	res, err := migrate.Export(d.dataDir, opts)
	d.migrateMu.RUnlock()
	if err != nil {
		return migrateError(err)
	}
	return protocol.OK(map[string]any{
		"status": "exported", "output": res.Output, "vaults": res.Vaults,
		"files": res.Files, "with_audit": res.WithAudit, "with_known_hosts": res.WithKnownHosts,
		"archive_sha256": res.ArchiveSHA256, "note": migrate.NoteExport,
	})
}

func (d *Daemon) importVaults(req protocol.Request) protocol.Response {
	from := argString(req.Args, "from")
	if from == "" || !filepath.IsAbs(from) {
		return protocol.Fail(protocol.CodeBadArgs, "from must be an absolute path")
	}
	as := argString(req.Args, "as")

	// Lock order is always migrateMu -> d.mu -> store.mu. d.mu is never held
	// across archive I/O, and this handler never calls d.vault().
	d.migrateMu.Lock()
	defer d.migrateMu.Unlock()

	m, err := migrate.Inspect(from)
	if err != nil {
		return migrateError(err)
	}
	names, err := m.TargetNames(as)
	if err != nil {
		return migrateError(err)
	}
	d.mu.Lock()
	for _, name := range names {
		if v := d.vaults[name]; v != nil && v.sess.IsUnlocked() {
			d.mu.Unlock()
			return protocol.Fail(protocol.CodeLocked,
				fmt.Sprintf("vault %q is unlocked; lock it before importing", name))
		}
		dir, err := store.VaultDir(d.dataDir, name)
		if err != nil {
			d.mu.Unlock()
			return protocol.Fail(protocol.CodeBadArgs, err.Error())
		}
		if _, err := os.Stat(dir); err == nil {
			d.mu.Unlock()
			return protocol.Fail(protocol.CodeExists, "vault already exists: "+name)
		} else if !errors.Is(err, os.ErrNotExist) {
			d.mu.Unlock()
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
	}
	d.mu.Unlock()

	res, err := migrate.Import(d.dataDir, from, migrate.ImportOptions{As: as})
	// A replaced vault must get a fresh state: store image/keys, session
	// backoff, redactor secrets, fill handles and the audit cache all belong
	// to the vault that was there before the import.
	for _, name := range res.Committed {
		d.evictVault(name)
	}
	if err != nil {
		answer := migrateError(err)
		if len(res.Committed) > 0 {
			answer.Error.Message += "; committed: " + strings.Join(res.Committed, ",")
		}
		return answer
	}
	result := map[string]any{
		"status": "imported", "from": from, "vaults": res.Vaults,
		"files": res.Files, "note": migrate.NoteImport,
	}
	for _, name := range res.Vaults {
		d.evictVault(name)
	}
	return protocol.OK(result)
}

func (d *Daemon) evictVault(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	v := d.vaults[name]
	if v == nil {
		return
	}
	v.sess.Lock()
	v.store.Lock()
	v.redactor.Reset()
	delete(d.vaults, name)
}

func migrateError(err error) protocol.Response {
	if err == nil {
		return protocol.OK(nil)
	}
	switch {
	case errors.Is(err, migrate.ErrBadArgs):
		return protocol.Fail(protocol.CodeBadArgs, err.Error())
	case errors.Is(err, migrate.ErrExists):
		return protocol.Fail(protocol.CodeExists, err.Error())
	case errors.Is(err, migrate.ErrCorrupt), errors.Is(err, migrate.ErrArchive),
		errors.Is(err, crypto.ErrCorrupt), errors.Is(err, crypto.ErrBadMagic),
		errors.Is(err, crypto.ErrBadVersion):
		return protocol.Fail(protocol.CodeCorrupt, err.Error())
	case errors.Is(err, migrate.ErrPartial):
		return protocol.Fail(protocol.CodeInternal, err.Error())
	default:
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
}
