package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tyr-zhang/agent-password/internal/audit"
	"github.com/tyr-zhang/agent-password/internal/executor"
	"github.com/tyr-zhang/agent-password/internal/i18n"
	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/store"
)

func (d *vaultCtx) handleAction(req protocol.Request) protocol.Response {
	switch req.Op {
	case "fill.revoke":
		d.exec.RevokeFill(argString(req.Args, "handle"))
		return protocol.OK(map[string]any{"status": "revoked"})
	case "fill.issue":
		return d.startAction(req, "fill", "fill.issue")
	case "fill.apply":
		return d.startAction(req, "fill", "fill.apply")
	case "action.ssh", "action.sql", "action.redis", "action.env":
		action := strings.TrimPrefix(req.Op, "action.")
		return d.startAction(req, action, action)
	default:
		return protocol.Fail(protocol.CodeBadArgs, "unknown action")
	}
}

// actionKind pins each credential-using action to the one kind it accepts. The
// `fill` action is absent on purpose: a handle is issued per field and
// `fill apply` carries no credential of its own.
var actionKind = map[string]store.Kind{
	"ssh":   store.KindSSH,
	"sql":   store.KindDB,
	"redis": store.KindRedis,
	"env":   store.KindEnvVar,
}

// startAction resolves the credential, checks that it fits the action, and runs
// it. Every action an unlocked vault accepts runs immediately: the only gates
// left are the unlocked session, the credential kind, and what each executor
// itself refuses (for example Redis's read-only command allowlist).
func (d *vaultCtx) startAction(req protocol.Request, action, execAction string) protocol.Response {
	credID := argString(req.Args, "cred")
	// Child processes must run where the caller typed the command, not in the
	// daemon's own directory (`/` under launchd/systemd). The caller already
	// reports its cwd for the audit trail.
	if req.Args == nil {
		req.Args = map[string]any{}
	}
	req.Args["cwd"] = req.Client.CWD
	body, err := d.store.Body()
	if err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	var cred *store.Credential
	if credID == "" && execAction == "fill.apply" {
		// A fill handle is already a capability and needs no credential id.
		cred = &store.Credential{ID: "fill-handle", Kind: store.KindWeb}
	} else if idx := findCredentialIndex(body, credID); idx >= 0 {
		cred = &body.Credentials[idx]
	}
	if cred == nil {
		return protocol.Fail(protocol.CodeNotFound, "credential not found")
	}
	// A credential written by an older version can still be listed and removed,
	// but no action accepts it; say what to re-add it as.
	if guidance, retired := store.RetiredKind(cred.Kind); retired {
		return protocol.Fail(protocol.CodeBadArgs,
			fmt.Sprintf("credential kind %q is no longer supported; %s", cred.Kind, guidance))
	}
	if want, ok := actionKind[action]; ok && cred.Kind != want {
		return protocol.Fail(protocol.CodeBadArgs,
			fmt.Sprintf("action %s requires a credential of kind %s, but %s is %s", action, want, cred.Label, cred.Kind))
	}
	summary := d.redactor.Redact(fmt.Sprintf("%s/%s %s %s", cred.Kind, cred.Label,
		action, preview(argFirst(req.Args, "command", "query", "path", "argv"))))
	if err := d.record(cred.ID, action, "started", "", summary, req.Client); err != nil {
		return protocol.Fail(protocol.CodeInternal, "audit write failed: "+err.Error())
	}
	result, failure := d.execute(context.Background(), cred, execAction, action, req, summary)
	if failure != nil {
		return protocol.Fail(failure.Code, failure.Message)
	}
	return protocol.OK(result)
}

func argFirst(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v := argString(args, k); v != "" {
			return v
		}
	}
	return ""
}

func preview(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 100 {
		return s[:100] + "..."
	}
	return s
}

func (d *vaultCtx) execute(ctx context.Context, cred *store.Credential, execAction, action string,
	req protocol.Request, summary string) (map[string]any, *protocol.Error) {
	lang := i18n.ParseLang(req.Lang)
	var result map[string]any
	var err error
	switch execAction {
	case "fill.issue":
		fields := argStrings(req.Args, "fields")
		if len(fields) == 0 {
			if single := argString(req.Args, "field"); single != "" {
				fields = []string{single}
			}
		}
		handle, issued, expires, ferr := d.exec.IssueFill(cred, fields, d.sess.StableID(), req.Client.Name, d.cfg.FillTTL)
		if ferr != nil {
			return nil, errorResponse(ferr)
		}
		result = map[string]any{"handle": handle, "fields": issued,
			"expires_at": expires.UTC().Format(time.RFC3339),
			"note":       i18n.T(lang, "use agent-pwd fill apply --handle <handle> -- <command>; the value is never printed")}
		if len(issued) == 1 {
			// Keep the original single-field response shape.
			result["field"] = issued[0]
		}
	default:
		result, err = d.exec.Run(ctx, cred, execAction, req.Args, d.sess.StableID(), req.Client.Name)
		if err != nil {
			return nil, errorResponse(err)
		}
	}
	result["credential_id"] = cred.ID
	if err := d.record(cred.ID, action, "completed", protocol.CodeOK, summary, req.Client); err != nil {
		d.sess.Lock()
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "audit write failed after execution: " + err.Error()}
	}
	d.sess.Touch()
	return result, nil
}

func errorResponse(err error) *protocol.Error {
	if errors.Is(err, executor.ErrUnsupported) {
		return &protocol.Error{Code: protocol.CodeBadArgs, Message: err.Error()}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &protocol.Error{Code: protocol.CodeTimeout, Message: "action timed out"}
	}
	return &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
}

// record appends one audit entry. The Decision/ConfirmSource/PolicyRule fields
// of audit.Record are kept but left empty: the hash chain is computed over the
// parsed struct, so removing fields would invalidate every record written
// before the policy engine was dropped.
func (d *vaultCtx) record(credID, action, outcome, code, detail string, client protocol.ClientInfo) error {
	sum := sha256.Sum256([]byte(d.redactor.Redact(detail)))
	r := audit.Record{
		CredentialID: credID,
		Action:       action,
		Outcome:      outcome,
		ResultCode:   code,
		DetailHash:   hex.EncodeToString(sum[:]),
		Client:       client.Name + " @" + client.CWD,
	}
	return audit.Append(d.auditPath, &r)
}
