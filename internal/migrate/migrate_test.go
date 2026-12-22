package migrate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tyr-zhang/agent-password/internal/audit"
	"github.com/tyr-zhang/agent-password/internal/crypto"
	"github.com/tyr-zhang/agent-password/internal/store"
)

const (
	testPassword = "source-machine-password"
	testCanary   = "migration-canary-9f2c81"
)

func privateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return home
}

func makeVault(t *testing.T, dataDir, name, password string) {
	t.Helper()
	dir, err := store.VaultDir(dataDir, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := &store.Body{Schema: 1, UpdatedAt: time.Now().UTC(), Credentials: []store.Credential{
		{ID: "cred_" + name, Kind: store.KindEnvVar, Label: "token", Secret: store.Secret{
			Vars: map[string]string{"TOKEN": testCanary},
		}},
	}}
	if err := store.New(filepath.Join(dir, "vault.dat")).Create(password, body); err != nil {
		t.Fatal(err)
	}
}

func writeAudit(t *testing.T, dataDir, name string) {
	t.Helper()
	dir, err := store.VaultDir(dataDir, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.Append(filepath.Join(dir, "audit.log"), &audit.Record{Action: "test", Outcome: "completed"}); err != nil {
		t.Fatal(err)
	}
}

func writeKnownHosts(t *testing.T, dataDir, name string) {
	t.Helper()
	dir, err := store.VaultDir(dataDir, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "known_hosts"), []byte("example.com ssh-rsa AAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertUnlocked(t *testing.T, dataDir, name, password string) {
	t.Helper()
	path, err := store.VaultPath(dataDir, name)
	if err != nil {
		t.Fatal(err)
	}
	s := store.New(path)
	if _, err := s.Unlock(password); err != nil {
		t.Fatalf("unlock %s: %v", name, err)
	}
	body, err := s.Body()
	if err != nil || len(body.Credentials) != 1 || body.Credentials[0].Secret.Vars["TOKEN"] != testCanary {
		t.Fatalf("imported body is wrong: %+v, %v", body, err)
	}
	if _, _, _, _, err := crypto.Open(password, mustRead(t, path)); err != nil {
		t.Fatalf("open vault image: %v", err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestExportImportRoundtrip(t *testing.T) {
	src, dst := privateHome(t), privateHome(t)
	makeVault(t, src, store.DefaultVault, testPassword)
	archive := filepath.Join(t.TempDir(), "vaults.tar.gz")

	res, err := Export(src, ExportOptions{Output: archive, Vault: store.DefaultVault})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Vaults) != 1 || res.Vaults[0] != store.DefaultVault {
		t.Fatalf("unexpected vaults: %v", res.Vaults)
	}
	m, err := Inspect(archive)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Entries) != 1 || m.Entries[0].Path != "vaults/default/vault.dat" {
		t.Fatalf("default archive must carry only vault.dat: %+v", m.Entries)
	}
	if strings.Contains(string(mustRead(t, archive)), testCanary) {
		t.Fatal("archive contains a plaintext canary")
	}

	imp, err := Import(dst, archive, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(imp.Committed) != 1 || imp.Committed[0] != store.DefaultVault {
		t.Fatalf("unexpected import: %+v", imp)
	}
	assertUnlocked(t, dst, store.DefaultVault, testPassword)
	path, _ := store.VaultPath(dst, store.DefaultVault)
	if _, _, _, _, err := crypto.Open("wrong-password", mustRead(t, path)); !errors.Is(err, crypto.ErrBadPassword) {
		t.Fatalf("wrong password should fail, got %v", err)
	}
}

func TestExportOneVaultWithOptionalFiles(t *testing.T) {
	src, dst := privateHome(t), privateHome(t)
	makeVault(t, src, store.DefaultVault, testPassword)
	makeVault(t, src, "work", testPassword)
	writeAudit(t, src, "work")
	writeKnownHosts(t, src, "work")
	backup := filepath.Join(src, "vaults", "work", "vault.dat.bak.1")
	if err := os.WriteFile(backup, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "work.tar.gz")

	if _, err := Export(src, ExportOptions{Output: archive, Vault: "work", WithAudit: true, WithKnownHosts: true}); err != nil {
		t.Fatal(err)
	}
	m, err := Inspect(archive)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range m.Entries {
		paths = append(paths, e.Path)
	}
	for _, want := range []string{"vaults/work/vault.dat", "vaults/work/audit.log", "vaults/work/known_hosts"} {
		if !contains(paths, want) {
			t.Fatalf("missing %q in %v", want, paths)
		}
	}
	for _, p := range paths {
		if strings.Contains(p, ".bak.") || strings.Contains(p, "default/") {
			t.Fatalf("unwanted entry %q", p)
		}
	}
	if _, err := Import(dst, archive, ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	assertUnlocked(t, dst, "work", testPassword)
	if _, err := os.Stat(filepath.Join(dst, "vaults", "default")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("export pulled in another vault: %v", err)
	}
	dir, _ := store.VaultDir(dst, "work")
	if got := string(mustRead(t, filepath.Join(dir, "known_hosts"))); got != "example.com ssh-rsa AAAA\n" {
		t.Fatalf("known_hosts not preserved: %q", got)
	}
	report, err := audit.Verify(filepath.Join(dir, "audit.log"))
	if err != nil || !report.OK || report.Records != 1 {
		t.Fatalf("audit chain not preserved: %+v %v", report, err)
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func TestExportArgAndOutputChecks(t *testing.T) {
	src := privateHome(t)
	makeVault(t, src, store.DefaultVault, testPassword)
	out := filepath.Join(t.TempDir(), "existing.tar.gz")
	if err := os.WriteFile(out, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(src, ExportOptions{Output: out, Vault: store.DefaultVault}); !errors.Is(err, ErrExists) {
		t.Fatalf("expected ErrExists, got %v", err)
	}
	if _, err := Export(src, ExportOptions{Output: out, Vault: store.DefaultVault, Force: true}); err != nil {
		t.Fatalf("force should replace: %v", err)
	}
	if _, err := Export(src, ExportOptions{Output: "relative.tar.gz", Vault: store.DefaultVault}); !errors.Is(err, ErrBadArgs) {
		t.Fatalf("expected ErrBadArgs for relative output, got %v", err)
	}
	if _, err := Export(src, ExportOptions{Output: filepath.Join(t.TempDir(), "nameless.tar.gz")}); !errors.Is(err, ErrBadArgs) {
		t.Fatalf("expected ErrBadArgs without a vault name, got %v", err)
	}
	empty := privateHome(t)
	if _, err := Export(empty, ExportOptions{Output: filepath.Join(t.TempDir(), "none.tar.gz"), Vault: store.DefaultVault}); !errors.Is(err, ErrBadArgs) {
		t.Fatalf("expected ErrBadArgs for missing vault, got %v", err)
	}
	inside := filepath.Join(src, "vaults", "archive.tar.gz")
	if _, err := Export(src, ExportOptions{Output: inside, Vault: store.DefaultVault, Force: true}); !errors.Is(err, ErrBadArgs) {
		t.Fatalf("expected ErrBadArgs for output inside vaults/, got %v", err)
	}
}

func TestImportCollisionAndAs(t *testing.T) {
	src, dst := privateHome(t), privateHome(t)
	makeVault(t, src, store.DefaultVault, testPassword)
	archive := filepath.Join(t.TempDir(), "one.tar.gz")
	if _, err := Export(src, ExportOptions{Output: archive, Vault: store.DefaultVault}); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(dst, archive, ImportOptions{As: "../escape"}); !errors.Is(err, ErrBadArgs) {
		t.Fatalf("expected ErrBadArgs for bad --as, got %v", err)
	}
	if _, err := Import(dst, archive, ImportOptions{As: "work"}); err != nil {
		t.Fatal(err)
	}
	assertUnlocked(t, dst, "work", testPassword)
	if _, err := Import(dst, archive, ImportOptions{As: "work"}); !errors.Is(err, ErrExists) {
		t.Fatalf("expected ErrExists, got %v", err)
	}
	// An uninitialized directory still counts as an existing name.
	emptyDir, err := store.VaultDir(dst, "empty")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(emptyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(dst, archive, ImportOptions{As: "empty"}); !errors.Is(err, ErrExists) {
		t.Fatalf("expected ErrExists for an empty directory, got %v", err)
	}
}

type testEntry struct {
	name string
	data []byte
	typ  byte
	mode int64
}

func writeTestArchive(t *testing.T, path string, entries []testEntry) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.data)), ModTime: fixedModTime, Typeflag: e.typ}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if len(e.data) > 0 {
			if _, err := tw.Write(e.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func sourceEntries(t *testing.T, archive string) (Manifest, map[string][]byte) {
	t.Helper()
	m, err := Inspect(archive)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	if err := readArchive(archive, func(p string, data []byte) error {
		files[p] = append([]byte(nil), data...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return *m, files
}

func rebuiltArchive(t *testing.T, m *Manifest, files map[string][]byte, mutate func(*Manifest, map[string][]byte)) string {
	t.Helper()
	if mutate != nil {
		mutate(m, files)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var entries []testEntry
	entries = append(entries, testEntry{name: ManifestName, data: raw, typ: tar.TypeReg, mode: 0o600})
	for p, data := range files {
		if p == ManifestName {
			continue
		}
		entries = append(entries, testEntry{name: p, data: data, typ: tar.TypeReg, mode: 0o600})
	}
	path := filepath.Join(t.TempDir(), "rebuilt.tar.gz")
	writeTestArchive(t, path, entries)
	return path
}

func reSum(m *Manifest, p string, data []byte) {
	for i := range m.Entries {
		if m.Entries[i].Path == p {
			sum := sha256.Sum256(data)
			m.Entries[i].SHA256 = hex.EncodeToString(sum[:])
			m.Entries[i].Size = int64(len(data))
		}
	}
}

func TestImportRefusesAdversarialArchives(t *testing.T) {
	src := privateHome(t)
	makeVault(t, src, store.DefaultVault, testPassword)
	good := filepath.Join(t.TempDir(), "good.tar.gz")
	if _, err := Export(src, ExportOptions{Output: good, Vault: store.DefaultVault}); err != nil {
		t.Fatal(err)
	}
	const vaultPath = "vaults/default/vault.dat"

	cases := []struct {
		name   string
		mutate func(*testing.T, *Manifest, map[string][]byte) []testEntry
	}{
		{"checksum mismatch", func(t *testing.T, m *Manifest, f map[string][]byte) []testEntry {
			f[vaultPath] = append([]byte(nil), f[vaultPath]...)
			f[vaultPath][100] ^= 1
			return nil
		}},
		{"schema version", func(t *testing.T, m *Manifest, f map[string][]byte) []testEntry {
			m.SchemaVersion = 2
			return nil
		}},
		{"traversal path", func(t *testing.T, m *Manifest, f map[string][]byte) []testEntry {
			bad := "vaults/../escape/vault.dat"
			f[bad] = f[vaultPath]
			delete(f, vaultPath)
			m.Entries[0].Path = bad
			reSum(m, bad, f[bad])
			return nil
		}},
		{"invalid vault name", func(t *testing.T, m *Manifest, f map[string][]byte) []testEntry {
			bad := "vaults/../bad/vault.dat"
			f[bad] = f[vaultPath]
			delete(f, vaultPath)
			m.Entries[0].Path = bad
			reSum(m, bad, f[bad])
			return nil
		}},
		{"extra entry", func(t *testing.T, m *Manifest, f map[string][]byte) []testEntry {
			return []testEntry{{name: "vaults/default/extra.txt", data: []byte("x"), typ: tar.TypeReg, mode: 0o600}}
		}},
		{"duplicate entry", func(t *testing.T, m *Manifest, f map[string][]byte) []testEntry {
			return []testEntry{{name: vaultPath, data: f[vaultPath], typ: tar.TypeReg, mode: 0o600}}
		}},
		{"symlink", func(t *testing.T, m *Manifest, f map[string][]byte) []testEntry {
			return []testEntry{{name: vaultPath, data: nil, typ: tar.TypeSymlink, mode: 0o777}}
		}},
		{"directory", func(t *testing.T, m *Manifest, f map[string][]byte) []testEntry {
			return []testEntry{{name: vaultPath, data: nil, typ: tar.TypeDir, mode: 0o700}}
		}},
		{"garbage vault", func(t *testing.T, m *Manifest, f map[string][]byte) []testEntry {
			f[vaultPath] = []byte("not a vault")
			reSum(m, vaultPath, f[vaultPath])
			return nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, files := sourceEntries(t, good)
			extra := tc.mutate(t, &m, files)
			var entries []testEntry
			raw, err := json.Marshal(&m)
			if err != nil {
				t.Fatal(err)
			}
			entries = append(entries, testEntry{name: ManifestName, data: raw, typ: tar.TypeReg, mode: 0o600})
			for p, data := range files {
				if p == ManifestName {
					continue
				}
				entries = append(entries, testEntry{name: p, data: data, typ: tar.TypeReg, mode: 0o600})
			}
			entries = append(entries, extra...)
			archive := filepath.Join(t.TempDir(), "bad.tar.gz")
			writeTestArchive(t, archive, entries)
			dst := privateHome(t)
			if _, err := Import(dst, archive, ImportOptions{}); err == nil {
				t.Fatal("adversarial archive was accepted")
			}
			if _, err := os.Stat(filepath.Join(dst, "vaults", "default", "vault.dat")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("bad import wrote a vault: %v", err)
			}
		})
	}
}

func TestImportRefusesUnknownManifestField(t *testing.T) {
	src := privateHome(t)
	makeVault(t, src, store.DefaultVault, testPassword)
	good := filepath.Join(t.TempDir(), "good.tar.gz")
	if _, err := Export(src, ExportOptions{Output: good, Vault: store.DefaultVault}); err != nil {
		t.Fatal(err)
	}
	_, files := sourceEntries(t, good)
	raw := []byte(strings.Replace(string(mustReadManifest(t, good)), `"schema_version"`, `"extra":1,"schema_version"`, 1))
	entries := []testEntry{{name: ManifestName, data: raw, typ: tar.TypeReg, mode: 0o600}}
	for p, data := range files {
		if p == ManifestName {
			continue
		}
		entries = append(entries, testEntry{name: p, data: data, typ: tar.TypeReg, mode: 0o600})
	}
	archive := filepath.Join(t.TempDir(), "unknown.tar.gz")
	writeTestArchive(t, archive, entries)
	if _, err := Import(privateHome(t), archive, ImportOptions{}); !errors.Is(err, ErrArchive) {
		t.Fatalf("expected ErrArchive, got %v", err)
	}
}

func mustReadManifest(t *testing.T, archive string) []byte {
	t.Helper()
	var raw []byte
	if err := readArchive(archive, func(p string, data []byte) error {
		if p == ManifestName {
			raw = append([]byte(nil), data...)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 && len(bytes.TrimSpace(raw)) == 0 {
		t.Fatal("no manifest")
	}
	return raw
}

func TestImportRefusesBrokenAuditChain(t *testing.T) {
	src, dst := privateHome(t), privateHome(t)
	makeVault(t, src, store.DefaultVault, testPassword)
	writeAudit(t, src, store.DefaultVault)
	good := filepath.Join(t.TempDir(), "with-audit.tar.gz")
	if _, err := Export(src, ExportOptions{Output: good, Vault: store.DefaultVault, WithAudit: true}); err != nil {
		t.Fatal(err)
	}
	m, files := sourceEntries(t, good)
	auditPath := "vaults/default/audit.log"
	files[auditPath] = append(files[auditPath], []byte("{broken json\n")...)
	reSum(&m, auditPath, files[auditPath])
	raw, _ := json.Marshal(&m)
	var entries []testEntry
	entries = append(entries, testEntry{name: ManifestName, data: raw, typ: tar.TypeReg, mode: 0o600})
	for p, data := range files {
		if p == ManifestName {
			continue
		}
		entries = append(entries, testEntry{name: p, data: data, typ: tar.TypeReg, mode: 0o600})
	}
	archive := filepath.Join(t.TempDir(), "bad-audit.tar.gz")
	writeTestArchive(t, archive, entries)
	if _, err := Import(dst, archive, ImportOptions{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("expected ErrCorrupt, got %v", err)
	}
}
