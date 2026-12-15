package daemon

import (
	"reflect"
	"testing"
	"time"

	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/store"
)

func rename(d *Daemon, vault, ref, label string) protocol.Response {
	return d.dispatch(protocol.Request{Op: "cred.rename", Vault: vault,
		Args: map[string]any{"id": ref, "label": label}})
}

func showCred(d *Daemon, vault, ref string) protocol.Response {
	return d.dispatch(protocol.Request{Op: "cred.show", Vault: vault,
		Args: map[string]any{"id": ref}})
}

// TestCredRenameMovesOnlyTheLabel covers what a rename changes and what it
// leaves alone: the label a credential is found by moves, and everything else
// — the ID the audit trail keeps naming, the secret, the tags, when it was
// created — stays.
func TestCredRenameMovesOnlyTheLabel(t *testing.T) {
	d := newTestDaemon(t)
	v := initVault(t, d, "", "pass-rename")
	addTyped(t, d, "", "envvar", "deploy",
		map[string]any{"vars": map[string]any{"TOKEN": "rename-canary"}})
	// The whole credential as it is before, secret included.
	was, err := v.store.Body()
	if err != nil {
		t.Fatal(err)
	}
	created := was.Credentials[0]

	// Windows advances its wall clock in coarse ticks (about 15 ms), so a
	// wait crosses one before the rename: only then can a fresh updated_at
	// be told from the moment the rename started.
	before := time.Now()
	time.Sleep(25 * time.Millisecond)
	// By ID, so the label is not what found it.
	resp := rename(d, "", created.ID, "ci")
	if !resp.OK {
		t.Fatalf("rename: %+v", resp.Error)
	}
	pub, _ := resp.Result["credential"].(store.PublicCredential)
	if pub.Label != "ci" || pub.ID != created.ID {
		t.Errorf("renamed to %+v", pub)
	}

	// The new label and the ID resolve; the old label no longer does.
	if resp := showCred(d, "", "ci"); !resp.OK {
		t.Fatalf("the new label does not resolve: %+v", resp.Error)
	}
	if resp := showCred(d, "", created.ID); !resp.OK {
		t.Fatalf("the ID no longer resolves: %+v", resp.Error)
	}
	if resp := showCred(d, "", "deploy"); resp.OK {
		t.Error("the old label still resolves")
	}

	// Everything but the label and updated_at is as it was.
	body, err := v.store.Body()
	if err != nil {
		t.Fatal(err)
	}
	got := body.Credentials[0]
	if got.ID != created.ID || got.Kind != store.KindEnvVar || got.Label != "ci" {
		t.Errorf("the credential is now %+v", got)
	}
	if !reflect.DeepEqual(got.Secret, created.Secret) {
		t.Errorf("the secret changed: %+v", got.Secret)
	}
	if !got.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("created_at moved: %v", got.CreatedAt)
	}
	if !got.UpdatedAt.After(before) {
		t.Errorf("updated_at did not move: %v", got.UpdatedAt)
	}

	// Renaming to the label it already has is harmless.
	if resp := rename(d, "", "ci", "ci"); !resp.OK {
		t.Fatalf("renaming to itself: %+v", resp.Error)
	}
}

// TestCredRenameRefusesATakenLabel says a rename replaces nothing: a label
// another credential answers to is refused, and both credentials come out as
// they were.
func TestCredRenameRefusesATakenLabel(t *testing.T) {
	d := newTestDaemon(t)
	initVault(t, d, "", "pass-rename")
	addTyped(t, d, "", "envvar", "deploy",
		map[string]any{"vars": map[string]any{"TOKEN": "rename-canary"}})
	addTyped(t, d, "", "envvar", "backup",
		map[string]any{"vars": map[string]any{"KEY": "other-canary"}})

	resp := rename(d, "", "deploy", "backup")
	if resp.OK || resp.Error == nil || resp.Error.Code != protocol.CodeBadArgs {
		t.Fatalf("a taken label: %+v", resp.Error)
	}
	// Neither credential moved.
	for _, label := range []string{"deploy", "backup"} {
		if resp := showCred(d, "", label); !resp.OK {
			t.Errorf("%s no longer resolves after the refused rename: %+v", label, resp.Error)
		}
	}

	// A label only another vault holds is free to take: labels are per vault.
	initVault(t, d, "other", "pass-rename-2")
	addTyped(t, d, "other", "envvar", "shared",
		map[string]any{"vars": map[string]any{"TOKEN": "other-vault-canary"}})
	if resp := rename(d, "", "deploy", "shared"); !resp.OK {
		t.Fatalf("a label of another vault's: %+v", resp.Error)
	}
	// The other vault's credential is untouched under its own label.
	if resp := showCred(d, "other", "shared"); !resp.OK {
		t.Errorf("the other vault's credential was taken: %+v", resp.Error)
	}
}

// TestCredRenameRefusesWhatItCannotRename covers the two ways the request
// itself can be wrong.
func TestCredRenameRefusesWhatItCannotRename(t *testing.T) {
	d := newTestDaemon(t)
	initVault(t, d, "", "pass-rename")
	addTyped(t, d, "", "envvar", "deploy",
		map[string]any{"vars": map[string]any{"TOKEN": "rename-canary"}})

	// No credential answers to the reference.
	resp := rename(d, "", "no-such-credential", "x")
	if resp.OK || resp.Error.Code != protocol.CodeNotFound {
		t.Errorf("a missing credential: %+v", resp.Error)
	}
	// No new label was given.
	resp = rename(d, "", "deploy", "")
	if resp.OK || resp.Error.Code != protocol.CodeBadArgs {
		t.Errorf("an empty label: %+v", resp.Error)
	}
	// Nothing was written either way.
	if resp := showCred(d, "", "deploy"); !resp.OK {
		t.Errorf("the credential did not survive: %+v", resp.Error)
	}
}
