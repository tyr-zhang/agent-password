package executor

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/tyr-zhang/agent-password/internal/session"
	"github.com/tyr-zhang/agent-password/internal/store"
)

// MaxFillFields caps how many values one handle may carry, so a single
// capability cannot be turned into a bulk export of a credential.
const MaxFillFields = 8

type fillHandle struct {
	fields    []string // requested order, used for deterministic output
	values    map[string]string
	expires   time.Time
	sessionID string
	peer      string
}

// FillApply carries the child-process options for ApplyFill.
type FillApply struct {
	Argv []string
	// Dir is the caller's working directory, so a relative command path
	// resolves where the caller typed it; empty leaves the daemon's own.
	Dir string
	// NoEnv skips every environment-variable channel, leaving stdin as the
	// only way the child receives the values.
	NoEnv bool
}

// IssueFill creates an opaque, one-shot capability covering one or more fields
// of a credential. The secrets themselves never leave the daemon; only the
// handle is returned to the CLI.
func (e *Executor) IssueFill(cred *store.Credential, fields []string, sessionID, peer string, ttl time.Duration) (string, []string, time.Time, error) {
	ordered, err := normalizeFillFields(fields)
	if err != nil {
		return "", nil, time.Time{}, err
	}
	values := make(map[string]string, len(ordered))
	for _, field := range ordered {
		value, err := fillValue(cred, field)
		if err != nil {
			return "", nil, time.Time{}, err
		}
		values[field] = value
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, time.Time{}, err
	}
	handle := base64.RawURLEncoding.EncodeToString(raw)
	if ttl <= 0 {
		ttl = session.DefaultFillTTL
	}
	expires := time.Now().Add(ttl)
	e.mu.Lock()
	for h, v := range e.fillCalls {
		if time.Now().After(v.expires) {
			delete(e.fillCalls, h)
		}
	}
	e.fillCalls[handle] = &fillHandle{fields: ordered, values: values,
		expires: expires, sessionID: sessionID, peer: peer}
	e.mu.Unlock()
	return handle, ordered, expires, nil
}

// normalizeFillFields de-duplicates the requested fields, keeps the caller's
// order, and rejects a set that cannot be injected unambiguously.
func normalizeFillFields(fields []string) ([]string, error) {
	var ordered []string
	seen := map[string]bool{}
	envNames := map[string]string{}
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" || seen[field] {
			continue
		}
		name := fillEnvName(field)
		if other, clash := envNames[name]; clash {
			return nil, fmt.Errorf("executor: fields %q and %q both map to %s", other, field, name)
		}
		envNames[name] = field
		seen[field] = true
		ordered = append(ordered, field)
	}
	if len(ordered) == 0 {
		ordered = []string{"password"}
	}
	if len(ordered) > MaxFillFields {
		return nil, fmt.Errorf("executor: at most %d fields per fill handle", MaxFillFields)
	}
	return ordered, nil
}

// fillEnvName maps a field name to the environment variable the child reads it
// from: AGENT_PWD_FILL_PASSWORD, AGENT_PWD_FILL_DEPLOY_TOKEN, and so on.
func fillEnvName(field string) string {
	var b strings.Builder
	b.WriteString("AGENT_PWD_FILL_")
	for _, r := range strings.ToUpper(field) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	return b.String()
}

func (e *Executor) RevokeFill(handle string) {
	e.mu.Lock()
	delete(e.fillCalls, handle)
	e.mu.Unlock()
}

// ApplyFill consumes a handle and injects its values into a child process. A
// single-field handle keeps the original shape: AGENT_PWD_FILL plus the raw
// value on stdin. A multi-field handle sets AGENT_PWD_FILL_<NAME> per field and
// writes one line of JSON to stdin. Nothing prints a value.
func (e *Executor) ApplyFill(ctx context.Context, handle, sessionID, peer string, opts FillApply) (map[string]any, error) {
	if len(opts.Argv) == 0 {
		return nil, errors.New("executor: fill apply requires a command after --")
	}
	argv := opts.Argv
	e.mu.Lock()
	f, ok := e.fillCalls[handle]
	if ok {
		delete(e.fillCalls, handle) // one shot, even if the child later fails
	}
	e.mu.Unlock()
	if !ok {
		return nil, errors.New("executor: unknown, used or expired fill handle")
	}
	if time.Now().After(f.expires) {
		return nil, errors.New("executor: fill handle expired")
	}
	if f.sessionID != "" && f.sessionID != sessionID {
		return nil, errors.New("executor: fill handle belongs to a different session")
	}
	if f.peer != "" && f.peer != peer {
		return nil, errors.New("executor: fill handle belongs to a different client")
	}
	red := NewRedactor(e.redactor.Secrets()...)
	for _, field := range f.fields {
		red.Add(f.values[field])
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = opts.Dir
	cmd.Env = os.Environ()
	if !opts.NoEnv {
		if len(f.fields) == 1 {
			// Original single-value shape, which existing child scripts read.
			cmd.Env = append(cmd.Env, "AGENT_PWD_FILL="+f.values[f.fields[0]])
		}
		for _, field := range f.fields {
			cmd.Env = append(cmd.Env, fillEnvName(field)+"="+f.values[field])
		}
	}
	stdin, err := fillStdin(f)
	if err != nil {
		return nil, err
	}
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	text, truncated := capString(string(red.RedactBytes(out)))
	exit := 0
	var ee *exec.ExitError
	if err != nil && errors.As(err, &ee) {
		exit = ee.ExitCode()
	} else if err != nil {
		return nil, fmt.Errorf("executor: run child: %w", err)
	}
	return map[string]any{"output": text, "exit_code": exit, "truncated": truncated,
		"fields": append([]string(nil), f.fields...)}, nil
}

// fillStdin is the raw value for a single-field handle and one line of JSON for
// a multi-field one, so single-value children keep working unchanged.
func fillStdin(f *fillHandle) (string, error) {
	if len(f.fields) == 1 {
		return f.values[f.fields[0]] + "\n", nil
	}
	encoded, err := json.Marshal(f.values)
	if err != nil {
		return "", fmt.Errorf("executor: encode fill values: %w", err)
	}
	return string(encoded) + "\n", nil
}

func fillValue(cred *store.Credential, field string) (string, error) {
	s := cred.Secret
	var value string
	switch cred.Kind {
	case store.KindWeb:
		switch field {
		case "password":
			value = s.Password
		case "totp":
			return totp(s.TOTPSeed)
		case "username":
			value = s.Username
		case "url":
			value = s.URL
		default:
			return "", fmt.Errorf("executor: unknown fill field %q", field)
		}
	case store.KindEnvVar:
		vars := s.EnvVars()
		if v, ok := vars[field]; ok {
			// An exact variable name always wins over the "value" alias.
			value = v
			break
		}
		if field != "value" {
			return "", fmt.Errorf("executor: envvar has no variable named %q", field)
		}
		names := s.EnvKeys()
		if len(names) != 1 {
			return "", fmt.Errorf("executor: envvar has %d variables; use --field <KEY>", len(names))
		}
		value = vars[names[0]]
	case store.KindSSH, store.KindDB, store.KindRedis:
		if field != "password" {
			return "", fmt.Errorf("executor: %s supports only field=password", cred.Kind)
		}
		value = s.Password
	default:
		if guidance, retired := store.RetiredKind(cred.Kind); retired {
			return "", fmt.Errorf("executor: credential kind %q is no longer supported; %s", cred.Kind, guidance)
		}
		return "", errors.New("executor: unsupported credential kind for fill")
	}
	if value == "" {
		return "", errors.New("executor: credential has no value for that field")
	}
	return value, nil
}

func totp(seed string) (string, error) {
	seed = strings.ToUpper(strings.TrimSpace(strings.ReplaceAll(seed, " ", "")))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(seed)
	if err != nil {
		key, err = base32.StdEncoding.DecodeString(seed)
		if err != nil {
			return "", fmt.Errorf("executor: invalid TOTP seed: %w", err)
		}
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(time.Now().Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", code%1000000), nil
}
