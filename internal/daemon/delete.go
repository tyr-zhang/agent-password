package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/store"
)

// Notes are canonical English strings translated by the CLI.
const (
	NoteVaultQuarantined = "Vault moved to quarantine; move the directory back to restore it."
	NoteVaultHardDeleted = "Vault permanently deleted; there is no recovery."
)

// deleteVault removes one named vault. By default the directory is moved to
// <data-dir>/.deleted/ so a mistaken deletion can be undone; --hard removes
// it outright. An unlocked vault is refused: the lock is the boundary.
func (d *Daemon) deleteVault(req protocol.Request) protocol.Response {
	name := req.Vault
	if name == "" {
		return protocol.Fail(protocol.CodeBadArgs, "vault name is required")
	}
	if _, err := store.VaultDir(d.dataDir, name); err != nil {
		return protocol.Fail(protocol.CodeBadArgs, err.Error())
	}
	if !argBool(req.Args, "yes") {
		return protocol.Fail(protocol.CodeBadArgs, "--yes is required to delete a vault")
	}
	dir, err := store.VaultDir(d.dataDir, name)
	if err != nil {
		return protocol.Fail(protocol.CodeBadArgs, err.Error())
	}
	st, err := os.Stat(dir)
	if err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	if !st.IsDir() {
		return protocol.Fail(protocol.CodeBadArgs, "vault path is not a directory")
	}

	d.mu.RLock()
	v := d.vaults[name]
	unlocked := v != nil && v.sess.IsUnlocked()
	d.mu.RUnlock()
	if unlocked {
		return protocol.Fail(protocol.CodeLocked,
			fmt.Sprintf("vault %q is unlocked; lock it before deleting", name))
	}

	hard := argBool(req.Args, "hard")
	result := map[string]any{"status": "deleted", "vault": name, "hard": hard}
	if hard {
		if err := os.RemoveAll(dir); err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		result["deleted_path"] = dir
		result["note"] = NoteVaultHardDeleted
	} else {
		root := filepath.Join(d.dataDir, ".deleted")
		if err := os.MkdirAll(root, 0o700); err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		stamp := time.Now().UTC().Format("20060102T150405Z")
		to, err := os.MkdirTemp(root, name+"-"+stamp+"-")
		if err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		if err := os.Remove(to); err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		if err := os.Rename(dir, to); err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		result["quarantine_path"] = to
		result["note"] = NoteVaultQuarantined
	}
	d.evictVault(name)
	return protocol.OK(result)
}
