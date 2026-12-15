package cli

import (
	"encoding/json"
	"testing"

	"github.com/tyr-zhang/agent-password/internal/protocol"
)

func TestParsePort(t *testing.T) {
	cases := map[string]int{"": 0, " 3306 ": 3306, "22": 22, "0": 0, "-1": 0, "70000": 0, "abc": 0}
	for in, want := range cases {
		if got := parsePort(in); got != want {
			t.Errorf("parsePort(%q)=%d want %d", in, got, want)
		}
	}
}

// TestCredRenamePassesBothNames says what `cred rename` sends: the reference
// as the daemon's id and the new label as its label, both from the command
// line's positionals.
func TestCredRenamePassesBothNames(t *testing.T) {
	var gotID, gotLabel string
	stubDaemon(t, func(op string, args map[string]any) (map[string]any, *CallError) {
		if op != "cred.rename" {
			t.Errorf("asked for %q, not cred.rename", op)
		}
		gotID, _ = args["id"].(string)
		gotLabel, _ = args["label"].(string)
		return map[string]any{"status": "renamed",
			"credential": map[string]any{"id": "cred_a", "label": "ci", "kind": "envvar"}}, nil
	})
	code, out, _ := runCLI("cred", "rename", "deploy", "ci")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if gotID != "deploy" || gotLabel != "ci" {
		t.Errorf("sent %q -> %q, want deploy -> ci", gotID, gotLabel)
	}
	var printed map[string]any
	if err := json.Unmarshal([]byte(out), &printed); err != nil {
		t.Fatal(err)
	}
	if printed["status"] != "renamed" {
		t.Errorf("status: %v", printed["status"])
	}

	// The daemon's refusal of a taken label reaches the caller as it is.
	stubDaemon(t, func(string, map[string]any) (map[string]any, *CallError) {
		return nil, &CallError{Code: protocol.CodeBadArgs, Message: "label is already in use"}
	})
	code, out, _ = runCLI("cred", "rename", "deploy", "ci")
	if code != protocol.ExitCode(protocol.CodeBadArgs) {
		t.Errorf("a refused rename exited %d: %s", code, out)
	}
}
