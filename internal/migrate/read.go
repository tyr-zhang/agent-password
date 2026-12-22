package migrate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tyr-zhang/agent-password/internal/audit"
	"github.com/tyr-zhang/agent-password/internal/crypto"
	"github.com/tyr-zhang/agent-password/internal/store"
)

// Inspect reads only the manifest. It is used for collision preflight before
// anything is written to the destination.
func Inspect(archive string) (*Manifest, error) {
	f, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrArchive, err)
	}
	defer gz.Close()
	gz.Multistream(false)
	tr := tar.NewReader(gz)
	h, err := tr.Next()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrArchive, err)
	}
	if h.Name != ManifestName || h.Typeflag != tar.TypeReg {
		return nil, fmt.Errorf("%w: first entry must be %s", ErrArchive, ManifestName)
	}
	raw, err := boundedRead(tr, h.Size, MaxManifestBytes)
	if err != nil {
		return nil, err
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%w: bad manifest: %v", ErrArchive, err)
	}
	if err := validateManifest(&m); err != nil {
		return nil, err
	}
	m.raw = raw
	return &m, nil
}

// Import validates the whole archive, stages it, and then commits each vault
// by renaming its staged directory into place. A failed preflight writes
// nothing; a failed commit reports the vaults that were already committed.
func Import(dataDir, archive string, opts ImportOptions) (ImportResult, error) {
	var res ImportResult
	res.From = archive
	if !filepath.IsAbs(archive) {
		return res, fmt.Errorf("%w: archive must be an absolute path", ErrBadArgs)
	}
	m, err := Inspect(archive)
	if err != nil {
		return res, err
	}
	targets, err := m.Targets(opts.As)
	if err != nil {
		return res, err
	}
	names, err := m.TargetNames(opts.As)
	if err != nil {
		return res, err
	}
	res.Vaults = names
	for _, name := range names {
		dir, err := store.VaultDir(dataDir, name)
		if err != nil {
			return res, err
		}
		if st, err := os.Stat(dir); err == nil {
			if st.IsDir() {
				return res, fmt.Errorf("%w: %s", ErrExists, name)
			}
			return res, fmt.Errorf("%w: %s is not a directory", ErrBadArgs, dir)
		} else if !errors.Is(err, os.ErrNotExist) {
			return res, err
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return res, err
	}
	stage, err := os.MkdirTemp(dataDir, ".migrate-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(stage)

	byPath := make(map[string]Entry, len(m.Entries))
	for _, e := range m.Entries {
		byPath[e.Path] = e
	}
	seen := make(map[string]bool, len(m.Entries))
	err = readArchive(archive, func(p string, data []byte) error {
		if p == ManifestName {
			if !bytes.Equal(data, m.raw) {
				return fmt.Errorf("%w: archive changed during import", ErrArchive)
			}
			seen[p] = true
			return nil
		}
		name, file, ok := parseEntry(p)
		if !ok {
			return fmt.Errorf("%w: bad entry %q", ErrArchive, p)
		}
		entry, ok := byPath[p]
		if !ok {
			return fmt.Errorf("%w: undeclared entry %q", ErrArchive, p)
		}
		if seen[p] {
			return fmt.Errorf("%w: duplicate entry %q", ErrArchive, p)
		}
		seen[p] = true
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != entry.SHA256 || int64(len(data)) != entry.Size {
			return fmt.Errorf("%w: checksum mismatch for %q", ErrArchive, p)
		}
		if file == "vault.dat" {
			if _, err := crypto.ParseHeader(data); err != nil {
				return fmt.Errorf("%w: %s: %v", ErrCorrupt, name, err)
			}
		}
		dir := filepath.Join(stage, "vaults", targets[name])
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := writePrivate(filepath.Join(dir, file), data); err != nil {
			return err
		}
		res.Files = append(res.Files, p)
		if file == "audit.log" {
			report, err := audit.Verify(filepath.Join(dir, file))
			if err != nil {
				return err
			}
			if !report.OK {
				return fmt.Errorf("%w: %s: %s", ErrCorrupt, name, report.Problem)
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	for p := range byPath {
		if !seen[p] {
			return res, fmt.Errorf("%w: missing entry %q", ErrArchive, p)
		}
	}

	root := filepath.Join(dataDir, "vaults")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return res, err
	}
	sources := make([]string, 0, len(targets))
	for name := range targets {
		sources = append(sources, name)
	}
	sort.Strings(sources)
	for _, name := range sources {
		target := targets[name]
		from := filepath.Join(stage, "vaults", target)
		to := filepath.Join(root, target)
		if _, err := os.Stat(to); err == nil {
			if len(res.Committed) > 0 {
				return res, fmt.Errorf("%w: %s; committed: %s", ErrPartial, ErrExists, strings.Join(res.Committed, ","))
			}
			return res, fmt.Errorf("%w: %s", ErrExists, target)
		} else if !errors.Is(err, os.ErrNotExist) {
			return res, err
		}
		if err := os.Rename(from, to); err != nil {
			if len(res.Committed) > 0 {
				return res, fmt.Errorf("%w: %v; committed: %s", ErrPartial, err, strings.Join(res.Committed, ","))
			}
			return res, err
		}
		res.Committed = append(res.Committed, target)
	}
	return res, nil
}

func readArchive(archive string, visit func(path string, data []byte) error) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrArchive, err)
	}
	defer gz.Close()
	gz.Multistream(false)
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrArchive, err)
		}
		if h.Typeflag != tar.TypeReg || h.Size < 0 {
			return fmt.Errorf("%w: unexpected entry %q", ErrArchive, h.Name)
		}
		data, err := boundedRead(tr, h.Size, MaxFileBytes)
		if err != nil {
			return err
		}
		if err := visit(h.Name, data); err != nil {
			return err
		}
	}
}

func boundedRead(r io.Reader, size, max int64) ([]byte, error) {
	if size < 0 || size > max {
		return nil, fmt.Errorf("%w: entry is too large", ErrArchive)
	}
	b, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrArchive, err)
	}
	if int64(len(b)) != size {
		return nil, fmt.Errorf("%w: truncated entry", ErrArchive)
	}
	return b, nil
}

func writePrivate(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func validateManifest(m *Manifest) error {
	if m.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: unsupported schema version %d", ErrArchive, m.SchemaVersion)
	}
	if len(m.Entries) == 0 || len(m.Entries) > MaxEntries {
		return fmt.Errorf("%w: bad entry count", ErrArchive)
	}
	names := map[string]bool{}
	hasVault := map[string]bool{}
	paths := map[string]bool{}
	total := int64(0)
	for _, e := range m.Entries {
		if paths[e.Path] {
			return fmt.Errorf("%w: duplicate entry %q", ErrArchive, e.Path)
		}
		paths[e.Path] = true
		name, file, ok := parseEntry(e.Path)
		if !ok {
			return fmt.Errorf("%w: bad entry %q", ErrArchive, e.Path)
		}
		names[name] = true
		if file == "vault.dat" {
			hasVault[name] = true
		}
		if len(e.SHA256) != 64 {
			return fmt.Errorf("%w: bad checksum for %q", ErrArchive, e.Path)
		}
		if _, err := hex.DecodeString(e.SHA256); err != nil {
			return fmt.Errorf("%w: bad checksum for %q", ErrArchive, e.Path)
		}
		if e.Size < 0 || e.Size > MaxFileBytes {
			return fmt.Errorf("%w: bad size for %q", ErrArchive, e.Path)
		}
		total += e.Size
		if total > MaxTotalBytes {
			return fmt.Errorf("%w: archive is too large", ErrArchive)
		}
	}
	if len(names) > MaxVaults || len(hasVault) != len(names) {
		return fmt.Errorf("%w: each vault must have a vault.dat", ErrArchive)
	}
	return nil
}
