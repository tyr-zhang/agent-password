package daemon

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/store"
)

// credVerify answers one question: is the supplied value the stored one.
// Nothing else leaves the daemon. That single bit makes the op a guessing
// oracle, so every comparison is audited and a mismatch is answered at most
// five times per unlock (see session.VerifyFailure).
func (d *vaultCtx) credVerify(req protocol.Request) protocol.Response {
	body, err := d.store.Body()
	if err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	ref := argString(req.Args, "id")
	idx := findCredentialIndex(body, ref)
	if idx < 0 {
		return protocol.Fail(protocol.CodeNotFound, "credential not found")
	}
	cred := &body.Credentials[idx]
	value := argString(req.Args, "value")
	if value == "" {
		return protocol.Fail(protocol.CodeBadArgs, "value is required")
	}
	// A request that names nothing comparable says nothing about any stored
	// value, so it costs no attempt and writes no audit record.
	stored, field, err := verifyTarget(cred, argString(req.Args, "field"))
	if err != nil {
		return protocol.Fail(protocol.CodeBadArgs, err.Error())
	}
	// One comparison at a time. The backoff check and the failure count must
	// not have another request in between, or a burst of parallel guesses
	// would each be answered before the first of them is recorded.
	d.verifyMu.Lock()
	defer d.verifyMu.Unlock()
	if remaining := d.sess.VerifyBackoff(); remaining > 0 {
		secs := int(remaining.Seconds()) + 1
		return protocol.FailRetry(protocol.CodeMismatch,
			fmt.Sprintf("too many failed attempts; retry in %ds", secs), secs)
	}
	summary := fmt.Sprintf("%s/%s verify %s", cred.Kind, cred.Label, field)
	if err := d.record(cred.ID, "verify", "started", "", summary, req.Client); err != nil {
		return protocol.Fail(protocol.CodeInternal, "audit write failed: "+err.Error())
	}
	// Compare digests rather than the values themselves, so that an equal
	// length is not visible in how long the comparison takes.
	given, want := sha256.Sum256([]byte(value)), sha256.Sum256([]byte(stored))
	match := hmac.Equal(given[:], want[:])
	outcome, code := "match", protocol.CodeOK
	var retry time.Duration
	var stop bool
	if !match {
		outcome, code = "mismatch", protocol.CodeMismatch
		retry, stop = d.sess.VerifyFailure()
	}
	// The answer is given only once it is on record.
	if err := d.record(cred.ID, "verify", outcome, code, summary, req.Client); err != nil {
		d.sess.Lock()
		return protocol.Fail(protocol.CodeInternal, "audit write failed: "+err.Error())
	}
	if match {
		return protocol.OK(map[string]any{"match": true})
	}
	if stop {
		go d.Stop()
		return protocol.Fail(protocol.CodeMismatch,
			"value does not match; too many failed attempts, daemon stopping")
	}
	return protocol.OK(map[string]any{"match": false, "retry_after": int(retry.Seconds())})
}

// verifyTarget resolves the stored value a `cred verify` request compares
// against: the password, or for envvar a named variable. Other fields are
// either plain metadata or meaningless outside their service, and no
// password at all is nothing to compare.
func verifyTarget(cred *store.Credential, field string) (value, name string, err error) {
	s := cred.Secret
	switch cred.Kind {
	case store.KindWeb, store.KindSSH, store.KindDB, store.KindRedis:
		if field != "" && field != "password" {
			return "", "", fmt.Errorf("%s credentials verify the password field only", cred.Kind)
		}
		if s.Password == "" {
			return "", "", fmt.Errorf("%s credential %q has no stored password", cred.Kind, cred.Label)
		}
		return s.Password, "password", nil
	case store.KindEnvVar:
		vars := s.EnvVars()
		if v, ok := vars[field]; ok {
			return v, field, nil
		}
		if field == "" || field == "value" {
			names := s.EnvKeys()
			if len(names) == 1 {
				return vars[names[0]], names[0], nil
			}
			return "", "", fmt.Errorf("envvar credential %q has %d variables; use --field <VAR>", cred.Label, len(names))
		}
		return "", "", fmt.Errorf("envvar credential %q has no variable named %q", cred.Label, field)
	default:
		if guidance, retired := store.RetiredKind(cred.Kind); retired {
			return "", "", fmt.Errorf("credential kind %q is no longer supported; %s", cred.Kind, guidance)
		}
		return "", "", fmt.Errorf("credential kind %q cannot be verified", cred.Kind)
	}
}
