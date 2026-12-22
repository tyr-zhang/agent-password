package migrate

import (
	"archive/tar"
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
	"time"

	"github.com/tyr-zhang/agent-password/internal/crypto"
	"github.com/tyr-zhang/agent-password/internal/store"
)

// Export writes an archive containing one encrypted vault. Optional audit
// logs and known_hosts files are included only when the caller asks for them
// and they exist.
func Export(dataDir string, opts ExportOptions) (ExportResult, error) {
	var res ExportResult
	if opts.Output == "" || !filepath.IsAbs(opts.Output) {
		return res, fmt.Errorf("%w: output must be an absolute path", ErrBadArgs)
	}
	// An archive written inside vaults/ could overwrite a vault with --force.
	vaultRoot, err := filepath.Abs(filepath.Join(dataDir, "vaults"))
	if err != nil {
		return res, err
	}
	rel, err := filepath.Rel(vaultRoot, filepath.Clean(opts.Output))
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return res, fmt.Errorf("%w: output must not be inside the vaults directory", ErrBadArgs)
	}
	name, err := exportName(dataDir, opts.Vault)
	if err != nil {
		return res, err
	}
	names := []string{name}

	var files []payload
	total := int64(0)
	add := func(p string, data []byte) error {
		if len(files)+1 > MaxEntries {
			return fmt.Errorf("%w: too many files", ErrArchive)
		}
		if int64(len(data)) > MaxFileBytes {
			return fmt.Errorf("%w: %s is too large", ErrArchive, p)
		}
		total += int64(len(data))
		if total > MaxTotalBytes {
			return fmt.Errorf("%w: archive is too large", ErrArchive)
		}
		files = append(files, payload{path: p, data: data})
		return nil
	}

	for _, name := range names {
		dir, err := store.VaultDir(dataDir, name)
		if err != nil {
			return res, err
		}
		data, err := store.New(filepath.Join(dir, "vault.dat")).Snapshot()
		if err != nil {
			return res, err
		}
		if _, err := crypto.ParseHeader(data); err != nil {
			return res, fmt.Errorf("%w: %s: %v", ErrCorrupt, name, err)
		}
		if err := add(entryPath(name, "vault.dat"), data); err != nil {
			return res, err
		}
		for _, optional := range []struct {
			enabled bool
			file    string
		}{{opts.WithAudit, "audit.log"}, {opts.WithKnownHosts, "known_hosts"}} {
			if !optional.enabled {
				continue
			}
			p := filepath.Join(dir, optional.file)
			if !store.Exists(p) {
				continue
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return res, err
			}
			if err := add(entryPath(name, optional.file), data); err != nil {
				return res, err
			}
		}
	}

	manifest := Manifest{SchemaVersion: SchemaVersion, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	for _, f := range files {
		sum := sha256.Sum256(f.data)
		manifest.Entries = append(manifest.Entries, Entry{
			Path: f.path, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(f.data)),
		})
	}
	sort.Slice(manifest.Entries, func(i, j int) bool { return manifest.Entries[i].Path < manifest.Entries[j].Path })

	sum, err := writeArchive(opts.Output, &manifest, files, opts.Force)
	if err != nil {
		return res, err
	}
	res = ExportResult{
		Output: opts.Output, ArchiveSHA256: sum, Vaults: names,
		WithAudit: opts.WithAudit, WithKnownHosts: opts.WithKnownHosts,
	}
	for _, f := range files {
		res.Files = append(res.Files, f.path)
	}
	return res, nil
}

func exportName(dataDir, name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("%w: a vault name is required", ErrBadArgs)
	}
	if _, err := store.VaultDir(dataDir, name); err != nil {
		return "", err
	}
	path, err := store.VaultPath(dataDir, name)
	if err != nil {
		return "", err
	}
	if !store.Exists(path) {
		return "", fmt.Errorf("%w: vault %q does not exist", ErrBadArgs, name)
	}
	return name, nil
}

func writeArchive(output string, manifest *Manifest, files []payload, force bool) (string, error) {
	if err := os.MkdirAll(filepath.Dir(output), 0o700); err != nil {
		return "", err
	}
	if err := checkOutput(output, force); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(output), ".migrate-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return "", err
	}
	hash := sha256.New()
	mw := io.MultiWriter(tmp, hash)
	gz := gzip.NewWriter(mw)
	tw := tar.NewWriter(gz)
	write := func(p string, data []byte) error {
		h := &tar.Header{
			Name: p, Mode: 0o600, Size: int64(len(data)), ModTime: fixedModTime,
			Typeflag: tar.TypeReg, Format: tar.FormatUSTAR,
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		tw.Close()
		gz.Close()
		tmp.Close()
		return "", err
	}
	if len(manifestJSON) > MaxManifestBytes {
		tw.Close()
		gz.Close()
		tmp.Close()
		return "", fmt.Errorf("%w: manifest is too large", ErrArchive)
	}
	if err := write(ManifestName, manifestJSON); err != nil {
		tw.Close()
		gz.Close()
		tmp.Close()
		return "", err
	}
	for _, f := range files {
		if err := write(f.path, f.data); err != nil {
			tw.Close()
			gz.Close()
			tmp.Close()
			return "", err
		}
	}
	if err := tw.Close(); err != nil {
		gz.Close()
		tmp.Close()
		return "", err
	}
	if err := gz.Close(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if force {
		if err := os.Remove(output); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if err := os.Rename(tmpName, output); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func checkOutput(output string, force bool) error {
	st, err := os.Lstat(output)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: output must be a regular file", ErrBadArgs)
	}
	if !force {
		return fmt.Errorf("%w: %s already exists; use --force to replace it", ErrExists, output)
	}
	return nil
}
