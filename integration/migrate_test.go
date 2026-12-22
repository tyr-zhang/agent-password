package integration_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tyr-zhang/agent-password/internal/daemon"
)

const migrationCanary = "integration-migration-canary-77ac"

func startDaemon(t *testing.T) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d, err := daemon.New(daemon.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitForDaemon(t)
	return cancel, done
}

func stopDaemon(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Error("daemon did not stop")
	}
}

func TestVaultDeleteThroughCLI(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", home)
	if code, out := run("init", "--password", master); code != 0 {
		t.Fatalf("init: %d %s", code, out)
	}
	cancel, done := startDaemon(t)
	defer stopDaemon(t, cancel, done)
	mustRun(t, "lock")

	deleted := mustRun(t, "vault", "delete", "--vault", "default", "--yes")
	if deleted["status"] != "deleted" || deleted["hard"] != false {
		t.Fatalf("delete: %+v", deleted)
	}
	quarantine, _ := deleted["quarantine_path"].(string)
	if _, err := os.Stat(filepath.Join(quarantine, "vault.dat")); err != nil {
		t.Fatalf("quarantined vault is missing: %v", err)
	}
	if code, out := run("vault", "delete", "--vault", "default", "--yes"); code == 0 {
		t.Fatalf("deleting a missing vault should fail: %s", out)
	}
}

func TestVaultMigrationThroughCLI(t *testing.T) {
	sourceHome := t.TempDir()
	if err := os.Chmod(sourceHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", sourceHome)
	if code, out := run("init", "--password", master); code != 0 {
		t.Fatalf("init source: %d %s", code, out)
	}
	cancelA, doneA := startDaemon(t)
	mustRun(t, "unlock", "--password", master)
	mustRun(t, "cred", "add", "envvar", "migrated", "--secret", `{"key":"TOKEN","value":"`+migrationCanary+`"}`)
	archive := filepath.Join(t.TempDir(), "jarvis-vaults.tar.gz")
	exported := mustRun(t, "vault", "export", "--vault", "default", "--output", archive)
	if exported["status"] != "exported" {
		t.Fatalf("export: %+v", exported)
	}
	if strings.Contains(mustJSON(exported), migrationCanary) {
		t.Fatalf("export output leaked a secret: %v", exported)
	}
	image, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(image), migrationCanary) {
		t.Fatal("archive contains a plaintext canary")
	}
	stopDaemon(t, cancelA, doneA)

	destHome := t.TempDir()
	if err := os.Chmod(destHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_PWD_HOME", destHome)
	cancelB, doneB := startDaemon(t)
	defer stopDaemon(t, cancelB, doneB)
	imported := mustRun(t, "vault", "import", "--from", archive)
	if imported["status"] != "imported" {
		t.Fatalf("import: %+v", imported)
	}
	if strings.Contains(mustJSON(imported), migrationCanary) {
		t.Fatalf("import output leaked a secret: %v", imported)
	}
	// The archive carries no password: the source master password unlocks it.
	mustRun(t, "unlock", "--password", master)
	listed := mustRun(t, "cred", "list")
	creds, _ := listed["credentials"].([]any)
	if len(creds) != 1 {
		t.Fatalf("imported credentials: %+v", listed)
	}
	if code, out := run("lock"); code != 0 {
		t.Fatalf("lock: %d %s", code, out)
	}
	if code, _ := run("unlock", "--password", "wrong-password"); code == 0 {
		t.Fatal("wrong master password unlocked the imported vault")
	}
}
