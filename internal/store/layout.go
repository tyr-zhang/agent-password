package store

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DefaultVault is the vault addressed when the caller names none.
const DefaultVault = "default"

// VaultsDir is the directory holding one subdirectory per vault.
const VaultsDir = "vaults"

var (
	// ErrVaultName rejects anything that is not a plain path component. A vault
	// name becomes a directory name, so traversal has to be impossible by
	// construction rather than by trusting the caller.
	ErrVaultName = errors.New("store: vault name must match [A-Za-z0-9][A-Za-z0-9._-]{0,63}")
	// ErrAmbiguousLayout reports a data directory that holds both the legacy
	// single-vault files and a migrated default vault, which is not safe to
	// resolve automatically.
	ErrAmbiguousLayout = errors.New("store: both a legacy vault.dat and vaults/default/vault.dat exist; move or remove one by hand")

	vaultNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// ValidVaultName reports whether name is usable as a vault directory name.
func ValidVaultName(name string) bool {
	if !vaultNamePattern.MatchString(name) {
		return false
	}
	// The pattern already excludes separators, but keep the intent explicit:
	// "." and ".." must never be accepted even if the pattern is loosened.
	return name != "." && name != ".." && filepath.Base(name) == name
}

// VaultDir resolves the directory of one vault inside dataDir. The result is
// verified to stay under <dataDir>/vaults, so a crafted name cannot escape.
func VaultDir(dataDir, name string) (string, error) {
	if name == "" {
		name = DefaultVault
	}
	if !ValidVaultName(name) {
		return "", fmt.Errorf("%w (got %q)", ErrVaultName, name)
	}
	root := filepath.Join(dataDir, VaultsDir)
	dir := filepath.Join(root, name)
	if !strings.HasPrefix(dir, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("%w (got %q)", ErrVaultName, name)
	}
	return dir, nil
}

// VaultPath is the vault file of one vault.
func VaultPath(dataDir, name string) (string, error) {
	dir, err := VaultDir(dataDir, name)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "vault.dat"), nil
}

// ListVaults returns the names of every vault directory present, sorted by
// filepath.Glob. A directory without a vault file still counts: it is a vault
// that has not been initialized yet.
func ListVaults(dataDir string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(dataDir, VaultsDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && ValidVaultName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// legacyFiles are the per-vault files an older single-vault installation kept
// directly in the data directory.
var legacyFiles = []string{"vault.dat", "audit.log", "known_hosts"}

// EnsureLayout moves a single-vault data directory into vaults/default/. It is
// idempotent, reports whether it moved anything, and refuses to guess when both
// layouts are present.
func EnsureLayout(dataDir string) (bool, error) {
	legacyVault := filepath.Join(dataDir, "vault.dat")
	defaultDir := filepath.Join(dataDir, VaultsDir, DefaultVault)
	newVault := filepath.Join(defaultDir, "vault.dat")

	legacyExists := Exists(legacyVault)
	newExists := Exists(newVault)
	switch {
	case legacyExists && newExists:
		return false, ErrAmbiguousLayout
	case !legacyExists:
		// Nothing to migrate: either already migrated or a fresh install.
		return false, nil
	}
	if err := os.MkdirAll(defaultDir, 0o700); err != nil {
		return false, fmt.Errorf("store: create %s: %w", defaultDir, err)
	}
	names := append([]string(nil), legacyFiles...)
	backups, err := filepath.Glob(legacyVault + ".bak.*")
	if err != nil {
		return false, err
	}
	for _, b := range backups {
		names = append(names, filepath.Base(b))
	}
	for _, name := range names {
		from := filepath.Join(dataDir, name)
		if _, err := os.Stat(from); err != nil {
			continue // optional file, e.g. known_hosts on a host without SSH use
		}
		if err := moveFile(from, filepath.Join(defaultDir, name)); err != nil {
			return false, err
		}
	}
	return true, nil
}

// moveFile renames within a filesystem and falls back to copy+remove across
// devices. The destination keeps 0600 so a migrated vault is no more readable
// than it was.
func moveFile(from, to string) error {
	if err := os.Rename(from, to); err == nil {
		return nil
	}
	in, err := os.Open(from)
	if err != nil {
		return fmt.Errorf("store: open %s: %w", from, err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("store: create %s: %w", to, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return fmt.Errorf("store: copy %s: %w", from, err)
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return fmt.Errorf("store: sync %s: %w", to, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("store: close %s: %w", to, err)
	}
	return os.Remove(from)
}
