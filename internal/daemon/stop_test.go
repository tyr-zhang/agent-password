package daemon

import (
	"encoding/json"
	"net"
	"testing"

	"github.com/tyr-zhang/agent-password/internal/protocol"
)

// TestDaemonStopAnswersWhateverTheVaults says: `daemon.stop` is answered
// before any vault is resolved, so it also stops a daemon whose vaults are
// all locked — the one state an upgrade otherwise cannot do anything about.
func TestDaemonStopAnswersWhateverTheVaults(t *testing.T) {
	d := newTestDaemon(t)
	initVault(t, d, "", "pass-stop")
	initVault(t, d, "other", "pass-stop-2")

	// A locked vault, a vault that does not exist: neither is resolved before
	// the daemon answers, where an ordinary command would be refused first.
	if resp := d.dispatch(protocol.Request{Op: "lock", Vault: "other"}); !resp.OK {
		t.Fatalf("lock: %+v", resp.Error)
	}
	if resp := d.dispatch(protocol.Request{Op: "daemon.stop", Vault: "other"}); !resp.OK {
		t.Fatalf("a locked vault stopped the stop: %+v", resp.Error)
	}
	if resp := d.dispatch(protocol.Request{Op: "daemon.stop", Vault: "no-such-vault"}); !resp.OK {
		t.Fatalf("an unknown vault stopped the stop: %+v", resp.Error)
	}
}

// TestDaemonStopAnswersThenStops walks the whole exchange over a pipe: the
// reply goes out first, and the daemon stops once it has — every vault it had
// open ends up locked, which is what makes an upgrade's restart safe.
func TestDaemonStopAnswersThenStops(t *testing.T) {
	d := newTestDaemon(t)
	v := initVault(t, d, "", "pass-stop")
	if !v.sess.IsUnlocked() {
		t.Fatal("the vault did not start unlocked")
	}

	client, server := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() {
		d.answer(server, protocol.Request{Op: "daemon.stop"})
		_ = server.Close()
		close(done)
	}()
	payload, err := protocol.ReadFrame(client)
	if err != nil {
		t.Fatalf("read the reply: %v", err)
	}
	var resp protocol.Response
	if err := json.Unmarshal(payload, &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK {
		t.Fatalf("the stop was refused: %+v", resp.Error)
	}
	if status, _ := resp.Result["status"].(string); status != "stopping" {
		t.Errorf("status: %v", resp.Result["status"])
	}
	if version, _ := resp.Result["version"].(string); version != Version {
		t.Errorf("version: %q, want %q", version, Version)
	}
	<-done
	if err := d.ctx.Err(); err == nil {
		t.Error("the daemon was not stopped")
	}
	if v.sess.IsUnlocked() {
		t.Error("an open vault was left unlocked by the stop")
	}

	// Stopping again asks nothing of anyone: it has already stopped.
	d.Stop()
}
