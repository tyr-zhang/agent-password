package daemon

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tyr-zhang/agent-password/internal/audit"
	"github.com/tyr-zhang/agent-password/internal/crypto"
	"github.com/tyr-zhang/agent-password/internal/i18n"
	"github.com/tyr-zhang/agent-password/internal/platform"
	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/store"
)

// isLoopback says whether a host is a machine talking to itself, where plain
// http is its own transport security.
func isLoopback(name string) bool {
	if name == "localhost" {
		return true
	}
	ip := net.ParseIP(name)
	return ip != nil && ip.IsLoopback()
}

func argString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case bool:
		return strconv.FormatBool(x)
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func argBool(args map[string]any, key string) bool {
	b, _ := args[key].(bool)
	return b
}

func argInt(args map[string]any, key string, def int) int {
	s := argString(args, key)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// parseUnlockDuration validates the per-unlock validity window. An empty
// value keeps the session's default idle/hard timeout behavior.
func parseUnlockDuration(raw string, hard time.Duration) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid --duration %q: use a positive Go duration such as 30m", raw)
	}
	if d > hard {
		return 0, fmt.Errorf("--duration %s exceeds hard timeout %s", d, hard)
	}
	return d, nil
}

func argStrings(args map[string]any, key string) []string {
	raw, ok := args[key]
	if !ok {
		return nil
	}
	switch x := raw.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, v := range x {
			out = append(out, argString(map[string]any{"v": v}, "v"))
		}
		return out
	default:
		if s := argString(args, key); s != "" {
			return []string{s}
		}
		return nil
	}
}

func argMap(args map[string]any, key string) map[string]any {
	m, _ := args[key].(map[string]any)
	return m
}

// secretsOf collects every secret string in the vault so reflected values
// from any endpoint are scrubbed, not just the credential in use.
func secretsOf(body *store.Body) []string {
	var out []string
	for i := range body.Credentials {
		v := reflect.ValueOf(body.Credentials[i].Secret)
		t := v.Type()
		for j := 0; j < v.NumField(); j++ {
			// Environment variable names are not secret material, and
			// redacting a name like DEPLOY_TOKEN would mangle ordinary child
			// output. Their values are registered below, from both the legacy
			// Key/Value pair and the Vars map.
			if t.Field(j).Name == "Key" {
				continue
			}
			f := v.Field(j)
			switch f.Kind() {
			case reflect.String:
				if f.String() != "" {
					out = append(out, f.String())
				}
			case reflect.Map:
				iter := f.MapRange()
				for iter.Next() {
					if val := iter.Value(); val.Kind() == reflect.String && val.String() != "" {
						out = append(out, val.String())
					}
				}
			}
		}
	}
	return out
}

func newID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return prefix + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return prefix + hex.EncodeToString(b)
}

// handleLock closes vaults. It deliberately does not require an unlocked
// session: locking is idempotent and must work even when the addressed vault
// was never opened, otherwise `lock --all` would depend on the default vault
// being unlocked.
func (d *vaultCtx) handleLock(req protocol.Request) protocol.Response {
	// `lock` closes the addressed vault; `--all` closes every open one.
	if argBool(req.Args, "all") {
		var locked []string
		for _, v := range d.Daemon.unlockedVaults() {
			v.sess.Lock()
			v.store.Lock()
			v.redactor.Reset()
			locked = append(locked, v.name)
		}
		sort.Strings(locked)
		return protocol.OK(map[string]any{"status": "locked", "vaults": locked})
	}
	d.sess.Lock()
	d.store.Lock()
	d.redactor.Reset()
	return protocol.OK(map[string]any{"status": "locked", "vaults": []string{d.name}})
}

func (d *vaultCtx) handleAdmin(req protocol.Request) protocol.Response {
	switch req.Op {
	case "cred.add":
		return d.credAdd(req)
	case "cred.list":
		body, err := d.store.Body()
		if err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		pub := make([]store.PublicCredential, 0, len(body.Credentials))
		for i := range body.Credentials {
			pub = append(pub, store.Public(&body.Credentials[i]))
		}
		return protocol.OK(map[string]any{"credentials": pub})
	case "cred.show":
		body, err := d.store.Body()
		if err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		ref := argString(req.Args, "id")
		if idx := findCredentialIndex(body, ref); idx >= 0 {
			return protocol.OK(map[string]any{"credential": store.Public(&body.Credentials[idx])})
		}
		return protocol.Fail(protocol.CodeNotFound, "credential not found")
	case "cred.rm":
		body, err := d.store.Body()
		if err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		ref := argString(req.Args, "id")
		idx := findCredentialIndex(body, ref)
		if idx < 0 {
			return protocol.Fail(protocol.CodeNotFound, "credential not found")
		}
		body.Credentials = append(body.Credentials[:idx], body.Credentials[idx+1:]...)
		if err := d.store.Save(body); err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		d.redactor.Reset(secretsOf(body)...)
		return protocol.OK(map[string]any{"status": "removed", "id": ref})
	case "cred.verify":
		return d.credVerify(req)
	case "cred.rename":
		return d.credRename(req)
	case "audit.tail":
		recs, err := audit.Tail(d.auditPath, argInt(req.Args, "n", 50))
		if err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		return protocol.OK(map[string]any{"records": recs})
	case "auth.rotate-password":
		return d.rotatePassword(req)
	default:
		return protocol.Fail(protocol.CodeBadArgs, "unknown operation")
	}
}

func (d *vaultCtx) rotatePassword(req protocol.Request) protocol.Response {
	old := argString(req.Args, "old_password")
	newPass := argString(req.Args, "new_password")
	if old == "" || newPass == "" {
		return protocol.Fail(protocol.CodeBadArgs, "old_password and new_password are required")
	}
	h := d.store.Header()
	if h == nil {
		return protocol.Fail(protocol.CodeLocked, "vault is locked")
	}
	kek, err := crypto.DeriveKEK(old, h.Salt, h.KDF)
	if err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	current := d.store.KEK()
	ok := hmac.Equal(kek, current)
	crypto.Zero(kek)
	crypto.Zero(current)
	if !ok {
		retry, stop := d.sess.Failure()
		if stop {
			go d.Stop()
			return protocol.FailRetry(protocol.CodeInternal, "wrong password; too many failed attempts, daemon stopping", int(retry.Seconds()))
		}
		return protocol.FailRetry(protocol.CodeLocked, "wrong master password", int(retry.Seconds()))
	}
	body, err := d.store.Body()
	if err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	if err := d.store.RotatePassword(newPass, argBool(req.Args, "new_salt")); err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	dek, freshKEK := d.store.DEKKEK()
	d.sess.Unlock(dek, freshKEK)
	crypto.Zero(dek)
	crypto.Zero(freshKEK)
	d.redactor.Reset(secretsOf(body)...)
	return protocol.OK(map[string]any{"status": "password rotated"})
}

// findCredentialIndex resolves a credential by label (the primary key) first,
// then by its internal ID. Labels are unique after every add.
func findCredentialIndex(body *store.Body, ref string) int {
	for i := range body.Credentials {
		if body.Credentials[i].Label == ref {
			return i
		}
	}
	for i := range body.Credentials {
		if body.Credentials[i].ID == ref {
			return i
		}
	}
	return -1
}

func (d *vaultCtx) credAdd(req protocol.Request) protocol.Response {
	body, err := d.store.Body()
	if err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	kind := store.Kind(argString(req.Args, "kind"))
	label := argString(req.Args, "label")
	if !store.ValidKind(kind) || label == "" {
		return protocol.Fail(protocol.CodeBadArgs, "valid kind and label are required")
	}
	var s store.Secret
	raw, _ := json.Marshal(argMap(req.Args, "secret"))
	if len(raw) > 2 {
		if err := json.Unmarshal(raw, &s); err != nil {
			return protocol.Fail(protocol.CodeBadArgs, "invalid secret: "+err.Error())
		}
	}
	if err := validateSecret(kind, &s); err != nil {
		return protocol.Fail(protocol.CodeBadArgs, err.Error())
	}
	now := time.Now()
	id := newID("cred_")
	createdAt := now
	if idx := findCredentialIndex(body, label); idx >= 0 {
		id = body.Credentials[idx].ID
		createdAt = body.Credentials[idx].CreatedAt
	}
	c := store.Credential{
		ID: id, Kind: kind, Label: label,
		Tags: argStrings(req.Args, "tags"), CreatedAt: createdAt, UpdatedAt: now, Secret: s,
	}
	if idx := findCredentialIndex(body, label); idx >= 0 {
		body.Credentials[idx] = c
		// Enforce label uniqueness even for vaults created before labels
		// became the primary key.
		kept := body.Credentials[:0]
		for _, item := range body.Credentials {
			if item.Label == label && item.ID != c.ID {
				continue
			}
			kept = append(kept, item)
		}
		body.Credentials = kept
	} else {
		body.Credentials = append(body.Credentials, c)
	}
	if err := d.store.Save(body); err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	d.redactor.Reset(secretsOf(body)...)
	return protocol.OK(map[string]any{"credential": store.Public(&c)})
}

// credRename changes the label a credential is found by. Everything else
// stays as it is: the ID (so the audit trail keeps pointing at the same
// credential), the secret, the tags and when it was created.
func (d *vaultCtx) credRename(req protocol.Request) protocol.Response {
	body, err := d.store.Body()
	if err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	label := argString(req.Args, "label")
	if label == "" {
		return protocol.Fail(protocol.CodeBadArgs, "a new label is required")
	}
	ref := argString(req.Args, "id")
	idx := findCredentialIndex(body, ref)
	if idx < 0 {
		return protocol.Fail(protocol.CodeNotFound, "credential not found")
	}
	// A label another credential already answers to is not taken: a rename
	// replaces nothing, while `cred add` on an existing label does.
	if other := findCredentialIndex(body, label); other >= 0 && other != idx {
		return protocol.Fail(protocol.CodeBadArgs, "label is already in use")
	}
	body.Credentials[idx].Label = label
	body.Credentials[idx].UpdatedAt = time.Now()
	if err := d.store.Save(body); err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	return protocol.OK(map[string]any{"status": "renamed", "credential": store.Public(&body.Credentials[idx])})
}

func validateSecret(kind store.Kind, s *store.Secret) error {
	switch kind {
	case store.KindWeb:
		if s.Username == "" || s.Password == "" {
			return fmt.Errorf("web requires username and password")
		}
	case store.KindSSH:
		if s.Host == "" || s.ServerUser == "" {
			return fmt.Errorf("ssh requires host and server_user")
		}
		if s.Password == "" && s.PrivateKey == "" && s.KeyPath == "" {
			return fmt.Errorf("ssh requires password or private key")
		}
	case store.KindDB:
		switch s.Protocol {
		case "mysql", "postgres", "postgresql":
		default:
			return fmt.Errorf("db protocol must be mysql or postgres")
		}
		if s.Host == "" || s.ServerUser == "" {
			return fmt.Errorf("db requires host and server_user")
		}
		if s.Password == "" {
			return fmt.Errorf("db requires a password")
		}
	case store.KindRedis:
		if s.Host == "" {
			return fmt.Errorf("redis requires host")
		}
		// The password stays optional: an unauthenticated Redis is common and
		// the executor simply skips AUTH when there is none.
	case store.KindAPI:
		// The origin is a property of the credential, not a policy decision:
		// every request this credential can make goes there and nowhere else.
		if s.Host == "" {
			return fmt.Errorf("api requires an origin such as https://api.example.com")
		}
		u, err := url.Parse(s.Host)
		if err != nil || u.Path != "" {
			return fmt.Errorf("api origin must be a bare origin such as https://api.example.com, not %q", s.Host)
		}
		switch {
		case u.Scheme == "https" && u.Host != "":
		case u.Scheme == "http" && isLoopback(u.Hostname()):
			// Plain http survives only where there is no network to listen:
			// the local development kind.
		default:
			return fmt.Errorf("api origin %q must be https (http only on localhost)", s.Host)
		}
		if s.Token == "" {
			return fmt.Errorf("api requires a token")
		}
		switch s.Auth {
		case "", "bearer":
		case "header":
			if s.Header == "" || strings.ContainsAny(s.Header, ":\r\n") {
				return fmt.Errorf("api auth header needs a header name without a colon or newline")
			}
		default:
			return fmt.Errorf("api auth must be bearer or header, not %q", s.Auth)
		}
	case store.KindEnvVar:
		vars := s.EnvVars()
		if len(vars) == 0 {
			return fmt.Errorf("envvar requires at least one key and value")
		}
		for _, name := range s.EnvKeys() {
			if !validEnvName(name) {
				return fmt.Errorf("invalid environment variable name %q", name)
			}
			if vars[name] == "" {
				return fmt.Errorf("environment variable %q has no value", name)
			}
		}
	}
	return nil
}

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validEnvName(name string) bool { return envNamePattern.MatchString(name) }

func (d *vaultCtx) doctor(req protocol.Request) protocol.Response {
	st, err := os.Stat(d.dataDir)
	perms := "unknown"
	if err == nil {
		perms = fmt.Sprintf("%#o", st.Mode().Perm())
	}
	backups := d.store.Backups()
	var newest string
	if len(backups) > 0 {
		sort.Slice(backups, func(i, j int) bool { return backups[i].ModTime.After(backups[j].ModTime) })
		newest = backups[0].ModTime.Format(time.RFC3339)
	}
	report, _ := audit.Verify(d.auditPath)
	broken := d.checkAudit()
	result := map[string]any{
		"data_dir": d.dataDir, "dir_permissions": perms,
		"vault": d.name, "vault_path": d.store.Path(),
		"vault_exists": store.Exists(d.store.Path()),
		"audit_ok":     report.OK && broken == nil, "audit_records": report.Records,
		"audit_problem": strings.Join(nonEmpty(report.Problem, errText(broken)), "; "),
		"backups":       len(backups), "newest_backup": newest,
		"daemon": "running", "service": platformServiceStatus(),
		"platform":      platform.Current().Name(),
		"security_note": i18n.T(i18n.ParseLang(req.Lang), platform.Current().SecurityNote()),
		"unlocked":      d.sess.IsUnlocked(),
	}
	if d.migrated {
		result["migrated_layout"] = true
	}
	if d.layoutErr != nil {
		result["layout_problem"] = d.layoutErr.Error()
	}
	return protocol.OK(result)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func nonEmpty(values ...string) []string {
	var out []string
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}
