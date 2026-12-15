package daemon

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/store"
)

// credVerify answers one question: do the typed values equal the stored ones.
// Nothing else leaves the daemon. That single bit makes the op a guessing
// oracle, so every comparison is audited and a mismatch is answered at most
// five times per unlock (see session.VerifyFailure).
//
// A request that carries no values compares nothing: it names the fields the
// credential compares, so the CLI knows what to prompt for.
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
	// A request that names nothing comparable says nothing about any stored
	// value, so it costs no attempt and writes no audit record.
	fields, err := verifyFields(cred, argString(req.Args, "field"))
	if err != nil {
		return protocol.Fail(protocol.CodeBadArgs, err.Error())
	}
	stored := make(map[string]string, len(fields))
	for _, field := range fields {
		value, err := storedValue(cred, field)
		if err != nil {
			return protocol.Fail(protocol.CodeBadArgs, err.Error())
		}
		stored[field] = value
	}
	// Every compared field needs a typed value and nothing else may carry
	// one; a request with none only asks what to type.
	typed := argMap(req.Args, "values")
	var values map[string]string
	if len(typed) > 0 {
		if values, err = typedValues(typed, fields); err != nil {
			return protocol.Fail(protocol.CodeBadArgs, err.Error())
		}
	}
	// One comparison at a time. The backoff check and the failure count must
	// not have another request in between, or a burst of parallel guesses
	// would each be answered before the first of them is recorded. The wait
	// is reported before anything is typed, so a prompt never ends in a
	// refusal.
	d.verifyMu.Lock()
	defer d.verifyMu.Unlock()
	if remaining := d.sess.VerifyBackoff(); remaining > 0 {
		secs := int(remaining.Seconds()) + 1
		return protocol.FailRetry(protocol.CodeMismatch,
			fmt.Sprintf("too many failed attempts; retry in %ds", secs), secs)
	}
	if len(typed) == 0 {
		return protocol.OK(map[string]any{"fields": fields})
	}
	summary := fmt.Sprintf("%s/%s verify %s", cred.Kind, cred.Label, strings.Join(fields, ","))
	if err := d.record(cred.ID, "verify", "started", "", summary, req.Client); err != nil {
		return protocol.Fail(protocol.CodeInternal, "audit write failed: "+err.Error())
	}
	// Compare digests rather than the values themselves, so that an equal
	// length is not visible in how long the comparison takes, and compare
	// every field whatever the earlier ones said, so that which value
	// differs is not visible either.
	match := true
	for _, field := range fields {
		given, want := sha256.Sum256([]byte(values[field])), sha256.Sum256([]byte(stored[field]))
		match = hmac.Equal(given[:], want[:]) && match
	}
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

// verifyOrder is everything a kind can compare, in the order fields are
// named, typed and audited. private_key is left out of ssh: a multi-line key
// cannot be typed for comparison.
var verifyOrder = map[store.Kind][]string{
	store.KindWeb:   {"username", "password"},
	store.KindSSH:   {"host", "port", "server_user", "password", "key_path", "passphrase"},
	store.KindDB:    {"protocol", "host", "port", "server_user", "password", "database"},
	store.KindRedis: {"host", "port", "password"},
}

// verifyIdentity is the whole login a kind compares without --field: what
// logs a person in, rather than where the service lives.
var verifyIdentity = map[store.Kind][]string{
	store.KindWeb:   {"username", "password"},
	store.KindSSH:   {"server_user", "password"},
	store.KindDB:    {"server_user", "password"},
	store.KindRedis: {"password"},
}

// verifyFields names what a `cred verify` request compares. Without --field
// it is the whole login identity the credential kind holds: a web credential
// is its username and password, a server credential its user and password.
// A --field list names any stored fields instead: several at once, comma
// separated or repeated, compared together in the order the kind spells them.
func verifyFields(cred *store.Credential, field string) ([]string, error) {
	switch cred.Kind {
	case store.KindWeb, store.KindSSH, store.KindDB, store.KindRedis:
		if strings.TrimSpace(field) == "" {
			return verifyIdentity[cred.Kind], nil
		}
		order := verifyOrder[cred.Kind]
		wanted := map[string]bool{}
		for _, name := range strings.Split(field, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if name == "private_key" && cred.Kind == store.KindSSH {
				return nil, fmt.Errorf("a private key cannot be typed for comparison")
			}
			known := false
			for _, comparable := range order {
				if name == comparable {
					known = true
					break
				}
			}
			if !known {
				return nil, fmt.Errorf("%s credentials verify %s only", cred.Kind, naturalJoin(order))
			}
			wanted[name] = true
		}
		if len(wanted) == 0 {
			return nil, fmt.Errorf("no field named in %q", field)
		}
		fields := make([]string, 0, len(wanted))
		for _, name := range order {
			if wanted[name] {
				fields = append(fields, name)
			}
		}
		return fields, nil
	case store.KindEnvVar:
		if strings.TrimSpace(field) == "" || strings.TrimSpace(field) == "value" {
			names := cred.Secret.EnvKeys()
			if len(names) == 1 {
				return names, nil
			}
			return nil, fmt.Errorf("envvar credential %q has %d variables; use --field <VAR>", cred.Label, len(names))
		}
		var fields []string
		for _, name := range cred.Secret.EnvKeys() {
			if wanted := splitField(field, name); wanted {
				fields = append(fields, name)
			}
		}
		if len(fields) == 0 {
			return nil, fmt.Errorf("envvar credential %q has no variable named %q", cred.Label, field)
		}
		return fields, nil
	default:
		if guidance, retired := store.RetiredKind(cred.Kind); retired {
			return nil, fmt.Errorf("credential kind %q is no longer supported; %s", cred.Kind, guidance)
		}
		return nil, fmt.Errorf("credential kind %q cannot be verified", cred.Kind)
	}
}

// splitField says whether the comma-separated field list names one field.
func splitField(list, name string) bool {
	for _, part := range strings.Split(list, ",") {
		if strings.TrimSpace(part) == name {
			return true
		}
	}
	return false
}

// naturalJoin lists names the way a person reads them.
func naturalJoin(names []string) string {
	if len(names) <= 1 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// storedValue is what the vault holds for a verifiable field. No stored value
// is nothing to compare.
func storedValue(cred *store.Credential, field string) (string, error) {
	var value string
	if cred.Kind == store.KindEnvVar {
		value = cred.Secret.EnvVars()[field]
	} else {
		switch field {
		case "username":
			value = cred.Secret.Username
		case "password":
			value = cred.Secret.Password
		case "server_user":
			value = cred.Secret.ServerUser
		case "host":
			value = cred.Secret.Host
		case "protocol":
			value = cred.Secret.Protocol
		case "database":
			value = cred.Secret.Database
		case "key_path":
			value = cred.Secret.KeyPath
		case "passphrase":
			value = cred.Secret.Passphrase
		case "port":
			// An unset port is stored as zero, and no port was ever typed as 0.
			if cred.Secret.Port == 0 {
				return "", fmt.Errorf("%s credential %q has no stored port", cred.Kind, cred.Label)
			}
			value = strconv.Itoa(cred.Secret.Port)
		}
	}
	if value == "" {
		return "", fmt.Errorf("%s credential %q has no stored %s", cred.Kind, cred.Label, field)
	}
	return value, nil
}

// typedValues keeps what was typed for each compared field, and only that:
// every field needs a value, and a value for anything else is refused
// without being looked at.
func typedValues(typed map[string]any, fields []string) (map[string]string, error) {
	values := make(map[string]string, len(typed))
	for _, field := range fields {
		value, _ := typed[field].(string)
		if value == "" {
			return nil, fmt.Errorf("value for %s is required", field)
		}
		values[field] = value
	}
	for name := range typed {
		if _, wanted := values[name]; !wanted {
			return nil, fmt.Errorf("no value may be given for %q; this credential compares %s",
				name, strings.Join(fields, ","))
		}
	}
	return values, nil
}
