// Package migrate packages encrypted vault files for one-shot migration
// between machines. It only ever handles ciphertext and vault metadata: no
// master password and no plaintext credential is written to an archive.
package migrate

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"

	"github.com/tyr-zhang/agent-password/internal/store"
)

const (
	ManifestName = "manifest.json"

	SchemaVersion    = 1
	MaxManifestBytes = 1 << 20
	MaxFileBytes     = 64 << 20
	MaxTotalBytes    = 256 << 20
	MaxEntries       = 4096
	MaxVaults        = 1024
)

var (
	ErrArchive = errors.New("migrate: invalid archive")
	ErrBadArgs = errors.New("migrate: bad arguments")
	ErrExists  = errors.New("migrate: target vault already exists")
	ErrCorrupt = errors.New("migrate: corrupt vault data")
	ErrPartial = errors.New("migrate: partial import")

	// NoteExport and NoteImport are canonical English strings passed through
	// the CLI's translator. They stay short enough for compact --human output.
	NoteExport = "Archive holds encrypted vault files, not the master password; keep it private."
	NoteImport = "Unlock each imported vault with its original master password; use agent-pwd rotate-password to change it."

	fixedModTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

	entryPattern = regexp.MustCompile(`^vaults/([A-Za-z0-9][A-Za-z0-9._-]{0,63})/(vault\.dat|audit\.log|known_hosts)$`)
)

// Entry describes one file in an archive. Paths are relative and POSIX-style.
type Entry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Manifest is the archive's non-secret table of contents. It deliberately
// carries no hostname, user name or absolute path.
type Manifest struct {
	SchemaVersion int     `json:"schema_version"`
	CreatedAt     string  `json:"created_at"`
	Entries       []Entry `json:"entries"`

	// raw is the exact JSON bytes read from the archive. Import compares it
	// with the manifest entry it reads later, so a file swapped between the
	// preflight and the import is refused.
	raw []byte
}

// Targets maps each source vault name to the destination name it will use.
// --as is allowed only for a single-vault archive: renaming one vault out of
// many would make the result ambiguous.
func (m *Manifest) Targets(as string) (map[string]string, error) {
	sources := map[string]bool{}
	for _, e := range m.Entries {
		name, _, ok := parseEntry(e.Path)
		if !ok {
			return nil, fmt.Errorf("%w: bad entry %q", ErrArchive, e.Path)
		}
		sources[name] = true
	}
	if len(sources) > MaxVaults {
		return nil, fmt.Errorf("%w: too many vaults", ErrArchive)
	}
	if as != "" {
		if len(sources) != 1 {
			return nil, fmt.Errorf("%w: --as needs an archive with exactly one vault", ErrBadArgs)
		}
		if !store.ValidVaultName(as) {
			return nil, fmt.Errorf("%w: invalid vault name %q", ErrBadArgs, as)
		}
	}
	out := make(map[string]string, len(sources))
	for name := range sources {
		if as != "" {
			out[name] = as
		} else {
			out[name] = name
		}
	}
	return out, nil
}

// TargetNames returns the sorted destination vault names of an archive.
func (m *Manifest) TargetNames(as string) ([]string, error) {
	targets, err := m.Targets(as)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(targets))
	for _, name := range targets {
		seen[name] = true
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

func parseEntry(p string) (name, file string, ok bool) {
	m := entryPattern.FindStringSubmatch(p)
	if m == nil || !store.ValidVaultName(m[1]) {
		return "", "", false
	}
	return m[1], m[2], true
}

func entryPath(name, file string) string {
	return "vaults/" + name + "/" + file
}

// payload is one file staged for an archive.
type payload struct {
	path string
	data []byte
}

// ExportOptions is everything `vault export` needs. Output must be absolute;
// the daemon has a different working directory from the CLI. Export always
// names exactly one vault.
type ExportOptions struct {
	Output         string
	Vault          string
	WithAudit      bool
	WithKnownHosts bool
	Force          bool
}

// ExportResult is metadata only. It never contains credential material.
type ExportResult struct {
	Output         string
	ArchiveSHA256  string
	Vaults         []string
	Files          []string
	WithAudit      bool
	WithKnownHosts bool
}

// ImportOptions is everything `vault import` needs.
type ImportOptions struct {
	As string
}

// ImportResult reports what was committed. Committed is populated even when
// an error is returned, so a partial import can be described accurately.
type ImportResult struct {
	From      string
	Vaults    []string
	Committed []string
	Files     []string
}
