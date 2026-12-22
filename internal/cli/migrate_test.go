package cli

import (
	"strings"
	"testing"

	"github.com/tyr-zhang/agent-password/internal/protocol"
)

func TestVaultExportNeedsExplicitVault(t *testing.T) {
	calls := stubDaemon(t, func(op string, args map[string]any) (map[string]any, *CallError) {
		if op != "vault.export" {
			t.Fatalf("unexpected op %q", op)
		}
		return map[string]any{"status": "exported", "note": "note"}, nil
	})
	for _, args := range [][]string{
		{"vault", "export", "--output", "/tmp/vaults.tar.gz"},
	} {
		code, out, _ := runCLI(args...)
		if code == 0 {
			t.Fatalf("%v should require --vault: %s", args, out)
		}
		if !strings.Contains(out, "--vault") {
			t.Fatalf("%v did not explain --vault: %s", args, out)
		}
	}
	if *calls != 0 {
		t.Fatalf("daemon called %d times without an explicit vault", *calls)
	}

	// An environment default is not an explicit name on the command line.
	t.Setenv("AGENT_PWD_VAULT", "default")
	if code, out, _ := runCLI("vault", "export", "--output", "/tmp/vaults.tar.gz"); code == 0 {
		t.Fatalf("AGENT_PWD_VAULT must not satisfy the explicit requirement: %s", out)
	}
	if *calls != 0 {
		t.Fatalf("daemon called %d times with an implicit vault", *calls)
	}

	if code, out, _ := runCLI("vault", "export", "--vault", "work", "--output", "/tmp/vaults.tar.gz"); code != 0 {
		t.Fatalf("explicit --vault failed: %d %s", code, out)
	}
	if code, out, _ := runCLI("vault", "export", "--vault=work", "--output", "/tmp/vaults.tar.gz"); code != 0 {
		t.Fatalf("explicit --vault= failed: %d %s", code, out)
	}
	if *calls != 2 {
		t.Fatalf("expected two daemon calls, got %d", *calls)
	}
}

func TestVaultDeleteNeedsVaultAndYes(t *testing.T) {
	calls := stubDaemon(t, func(op string, args map[string]any) (map[string]any, *CallError) {
		if op != "vault.delete" || args["yes"] != true {
			t.Fatalf("unexpected request: %s %+v", op, args)
		}
		return map[string]any{"status": "deleted",
			"note": "Vault moved to quarantine; move the directory back to restore it."}, nil
	})
	for _, args := range [][]string{
		{"vault", "delete", "--yes"},
		{"vault", "delete", "--vault", "work"},
	} {
		if code, out, _ := runCLI(args...); code == 0 {
			t.Fatalf("%v must be refused: %s", args, out)
		}
	}
	if *calls != 0 {
		t.Fatalf("daemon called %d times without confirmation", *calls)
	}
	for _, args := range [][]string{
		{"vault", "delete", "--vault", "work", "--yes"},
		{"vault", "delete", "--vault", "work", "--yes", "--hard"},
	} {
		if code, out, _ := runCLI(args...); code != 0 {
			t.Fatalf("%v failed: %d %s", args, code, out)
		}
	}
	if *calls != 2 {
		t.Fatalf("expected two daemon calls, got %d", *calls)
	}
}

func TestVaultExportHasNoAllFlag(t *testing.T) {
	stubDaemon(t, func(string, map[string]any) (map[string]any, *CallError) {
		return nil, &CallError{Code: protocol.CodeBadArgs, Message: "unexpected call"}
	})
	if code, _, _ := runCLI("vault", "export", "--vault", "work", "--output", "/tmp/v.tar.gz", "--all"); code == 0 {
		t.Fatal("--all must no longer be accepted")
	}
}
