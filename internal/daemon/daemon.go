// Package daemon owns the resident process: IPC, session state, the vault,
// policy evaluation, audit writes and pending confirmations.
package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tyr-zhang/agent-password/internal/audit"
	"github.com/tyr-zhang/agent-password/internal/build"
	"github.com/tyr-zhang/agent-password/internal/crypto"
	"github.com/tyr-zhang/agent-password/internal/executor"
	"github.com/tyr-zhang/agent-password/internal/platform"
	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/session"
	"github.com/tyr-zhang/agent-password/internal/store"
)

var Version = build.Version

var errVaultMissing = errors.New("vault does not exist")

type Config struct {
	IdleTimeout time.Duration
	HardTimeout time.Duration
	FillTTL     time.Duration
}

func DefaultConfig() Config {
	return Config{
		IdleTimeout: session.DefaultIdleTimeout,
		HardTimeout: session.DefaultHardTimeout,
		FillTTL:     session.DefaultFillTTL,
	}
}

// ConfigFromEnv applies optional duration overrides to the defaults. Values
// are Go durations such as "12h" or "30m"; invalid values are ignored so a
// typo cannot accidentally lock the vault immediately.
func ConfigFromEnv() Config {
	cfg := DefaultConfig()
	apply := func(name string, target *time.Duration) {
		v := os.Getenv(name)
		if v == "" {
			return
		}
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			*target = d
		}
	}
	apply("AGENT_PWD_IDLE_TIMEOUT", &cfg.IdleTimeout)
	apply("AGENT_PWD_HARD_TIMEOUT", &cfg.HardTimeout)
	apply("AGENT_PWD_FILL_TTL", &cfg.FillTTL)
	if cfg.HardTimeout < cfg.IdleTimeout {
		cfg.HardTimeout = cfg.IdleTimeout
	}
	return cfg
}

// vaultState is everything that belongs to exactly one vault. Keeping these
// per vault is what makes one daemon multi-vault safe: a secret, a fill handle
// or a pending confirmation from one vault can never be seen through another.
type vaultState struct {
	name      string
	dir       string
	store     *store.Store
	sess      *session.Session
	redactor  *executor.Redactor
	exec      *executor.Executor
	auditPath string

	auditOnce   sync.Once
	auditMu     sync.RWMutex
	auditBroken error

	// verifyMu serializes `cred verify` so that the backoff check and the
	// failure count happen with no other such request in between.
	verifyMu sync.Mutex
}

// vaultCtx binds one request to one vault. Handlers take this receiver so a
// handler cannot reach vault state that the request did not address.
type vaultCtx struct {
	*Daemon
	*vaultState
}

type Daemon struct {
	cfg     Config
	dataDir string

	mu        sync.RWMutex
	migrateMu sync.RWMutex
	vaults    map[string]*vaultState
	migrated  bool
	layoutErr error
	ln        net.Listener
	ctx       context.Context
	cancel    context.CancelFunc
	stopOnce  sync.Once
	// stopRequested is set by `daemon.stop`. The daemon stops once the reply
	// to that request has gone out (see answer), not while it is written.
	stopRequested atomic.Bool
}

func New(cfg Config) (*Daemon, error) {
	dir, err := platform.DataDir()
	if err != nil {
		return nil, err
	}
	d := &Daemon{cfg: cfg, dataDir: dir, vaults: map[string]*vaultState{}}
	// A single-vault data directory written by an older version is moved into
	// vaults/default/ once, before anything opens a vault file.
	d.migrated, d.layoutErr = store.EnsureLayout(dir)
	d.ctx, d.cancel = context.WithCancel(context.Background())
	return d, nil
}

// vault resolves (and lazily builds) the state of one vault. Nothing is created
// on disk: a vault whose file does not exist behaves exactly like an
// uninitialized one.
func (d *Daemon) vault(name string) (*vaultState, error) {
	if name == "" {
		name = store.DefaultVault
	}
	dir, err := store.VaultDir(d.dataDir, name)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if v, ok := d.vaults[name]; ok {
		return v, nil
	}
	v := &vaultState{
		name:      name,
		dir:       dir,
		store:     store.New(filepath.Join(dir, "vault.dat")),
		redactor:  executor.NewRedactor(),
		auditPath: filepath.Join(dir, "audit.log"),
	}
	v.exec = executor.New(v.redactor, dir)
	v.sess = session.New(session.Config{
		IdleTimeout: d.cfg.IdleTimeout, HardTimeout: d.cfg.HardTimeout,
		FillTTL: d.cfg.FillTTL,
	})
	v.sess.OnLock(func() {
		v.store.Lock()
		v.redactor.Reset()
	})
	d.vaults[name] = v
	return v, nil
}

// unlockedVaults returns the vaults that currently hold session keys.
func (d *Daemon) unlockedVaults() []*vaultState {
	d.mu.RLock()
	defer d.mu.RUnlock()
	var out []*vaultState
	for _, v := range d.vaults {
		if v.sess.IsUnlocked() {
			out = append(out, v)
		}
	}
	return out
}

// checkAudit verifies a vault's hash chain the first time that vault is used,
// so a daemon serving many vaults does not pay for all of them at startup.
func (v *vaultState) checkAudit() error {
	v.auditOnce.Do(func() {
		var problem error
		if !store.Exists(v.store.Path()) {
			problem = errVaultMissing
		} else if report, err := audit.Verify(v.auditPath); err != nil {
			problem = err
		} else if !report.OK {
			problem = errors.New(report.Problem)
		}
		v.auditMu.Lock()
		v.auditBroken = problem
		v.auditMu.Unlock()
	})
	v.auditMu.RLock()
	defer v.auditMu.RUnlock()
	return v.auditBroken
}

// Run blocks serving IPC requests. The daemon is never started implicitly by
// a CLI action command.
func (d *Daemon) Run(ctx context.Context) error {
	if err := platform.Current().HardenProcess(); err != nil {
		return err
	}
	ln, err := platform.Current().Listen()
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.ln = ln
	d.mu.Unlock()
	// Audit chains are verified per vault on first use (vaultState.checkAudit),
	// so startup stays cheap no matter how many vaults exist.
	go func() {
		<-ctx.Done()
		d.Stop()
	}()
	err = d.serve(ln)
	d.Stop()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (d *Daemon) Stop() {
	d.stopOnce.Do(func() {
		d.cancel()
		d.mu.RLock()
		ln := d.ln
		vaults := make([]*vaultState, 0, len(d.vaults))
		for _, v := range d.vaults {
			vaults = append(vaults, v)
		}
		d.mu.RUnlock()
		if ln != nil {
			_ = ln.Close()
		}
		// Stopping the daemon locks every vault it has open.
		for _, v := range vaults {
			v.sess.Lock()
		}
	})
}

func (d *Daemon) serve(ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go d.handleConn(conn)
	}
}

func (d *Daemon) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(6 * time.Minute))
	if err := platform.Current().CheckPeer(conn); err != nil {
		d.write(conn, protocol.Fail(protocol.CodeDenied, err.Error()))
		return
	}
	payload, err := protocol.ReadFrame(conn)
	if err != nil {
		return
	}
	var req protocol.Request
	if err := json.Unmarshal(payload, &req); err != nil {
		d.write(conn, protocol.Fail(protocol.CodeBadArgs, "invalid request"))
		return
	}
	if req.Args == nil {
		req.Args = map[string]any{}
	}
	req.Client.Name = sanitize(req.Client.Name, 160)
	req.Client.CWD = sanitize(req.Client.CWD, 260)
	d.answer(conn, req)
}

// answer writes the daemon's reply to a request and, when the request asked
// the daemon to stop, stops it afterwards: stopping closes the listener and
// locks every vault, which would cut the reply off if it ran first.
func (d *Daemon) answer(conn net.Conn, req protocol.Request) {
	d.write(conn, d.dispatch(req))
	if d.stopRequested.Load() {
		d.Stop()
	}
}

func (d *Daemon) write(conn net.Conn, resp protocol.Response) {
	payload, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_ = protocol.WriteFrame(conn, payload)
}

func sanitize(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
	if len(s) > limit {
		s = s[:limit]
	}
	return s
}

func (d *Daemon) dispatch(req protocol.Request) protocol.Response {
	// `daemon.stop` is answered before any vault is resolved and whatever
	// their state, so that an upgrade can stop a daemon that holds only
	// locked vaults. Only a same-user process can reach the socket at all.
	if req.Op == "daemon.stop" {
		d.stopRequested.Store(true)
		return protocol.OK(map[string]any{"status": "stopping", "version": Version})
	}
	// vault.list spans every vault, so it is answered before one is resolved.
	if req.Op == "vault.list" {
		return d.listVaults()
	}
	// Migration and deletion span vaults too, and must work while every
	// vault is locked.
	if req.Op == "vault.export" || req.Op == "vault.import" || req.Op == "vault.delete" {
		return d.handleMigrate(req)
	}
	v, err := d.vault(req.Vault)
	if err != nil {
		return protocol.Fail(protocol.CodeBadArgs, err.Error())
	}
	vc := &vaultCtx{Daemon: d, vaultState: v}
	switch req.Op {
	case "status", "unlock", "doctor", "audit.verify", "cred.restore":
		return vc.handlePublic(req)
	case "lock":
		return vc.handleLock(req)
	}
	if _, _, err := v.sess.Keys(); err != nil {
		return protocol.Fail(protocol.CodeLocked,
			fmt.Sprintf("vault %q is locked; run agent-pwd unlock --vault %s", v.name, v.name))
	}
	switch req.Op {
	case "auth.rotate-password", "cred.add", "cred.list", "cred.show", "cred.rm", "cred.verify", "cred.rename",
		"policy.add", "policy.list", "policy.rm", "audit.tail":
		return vc.handleAdmin(req)
	case "action.ssh", "action.sql", "action.redis", "action.api", "action.env", "fill.issue", "fill.apply", "fill.revoke":
		return vc.handleAction(req)
	default:
		return protocol.Fail(protocol.CodeBadArgs, "unknown operation: "+req.Op)
	}
}

// listVaults reports every vault directory plus the live state of the ones this
// daemon has open. It needs no unlocked session: names are not secret.
func (d *Daemon) listVaults() protocol.Response {
	names, err := store.ListVaults(d.dataDir)
	if err != nil {
		return protocol.Fail(protocol.CodeInternal, err.Error())
	}
	seen := map[string]bool{}
	for _, n := range names {
		seen[n] = true
	}
	if !seen[store.DefaultVault] {
		names = append([]string{store.DefaultVault}, names...)
	}
	sort.Strings(names)
	vaults := make([]map[string]any, 0, len(names))
	for _, name := range names {
		path, err := store.VaultPath(d.dataDir, name)
		if err != nil {
			continue
		}
		entry := map[string]any{
			"name": name, "initialized": store.Exists(path), "unlocked": false, "path": path,
		}
		d.mu.RLock()
		v := d.vaults[name]
		d.mu.RUnlock()
		if v != nil {
			unlocked, expires, _ := v.sess.Status()
			entry["unlocked"] = unlocked
			if !expires.IsZero() {
				entry["expires_at"] = expires.UTC().Format(time.RFC3339)
			}
		}
		vaults = append(vaults, entry)
	}
	return protocol.OK(map[string]any{"vaults": vaults, "data_dir": d.dataDir})
}

func (d *vaultCtx) handlePublic(req protocol.Request) protocol.Response {
	switch req.Op {
	case "status":
		unlocked, expires, failures := d.sess.Status()
		result := map[string]any{
			"unlocked": unlocked, "version": Version, "data_dir": d.dataDir,
			"vault": d.name, "vault_path": d.store.Path(),
			"failures": failures, "session_id": d.sess.StableID(),
			"idle_timeout_seconds": int(d.cfg.IdleTimeout.Seconds()),
			"hard_timeout_seconds": int(d.cfg.HardTimeout.Seconds()),
			"fill_ttl_seconds":     int(d.cfg.FillTTL.Seconds()),
			"service":              platformServiceStatus(),
		}
		if !expires.IsZero() {
			result["expires_at"] = expires.UTC().Format(time.RFC3339)
		}
		if store.Exists(d.store.Path()) {
			if data, err := os.ReadFile(d.store.Path()); err == nil {
				if h, err := crypto.ParseHeader(data); err == nil {
					result["kdf"] = map[string]any{
						"time": h.KDF.Time, "memory_kib": h.KDF.MemoryKiB, "parallelism": h.KDF.Parallelism,
						"salt": base64.StdEncoding.EncodeToString(h.Salt[:]),
					}
				}
			}
		}
		broken := d.checkAudit()
		result["audit_ok"] = broken == nil
		if broken != nil {
			result["audit_problem"] = broken.Error()
		}
		if d.migrated {
			result["migrated_layout"] = true
		}
		if d.layoutErr != nil {
			result["layout_problem"] = d.layoutErr.Error()
		}
		return protocol.OK(result)
	case "unlock":
		hard := d.cfg.HardTimeout
		if hard <= 0 {
			hard = session.DefaultHardTimeout
		}
		dur, err := parseUnlockDuration(argString(req.Args, "duration"), hard)
		if err != nil {
			return protocol.Fail(protocol.CodeBadArgs, err.Error())
		}
		broken := d.checkAudit()
		// The vault may have been created after this daemon first looked.
		if errors.Is(broken, errVaultMissing) && store.Exists(d.store.Path()) {
			report, verr := audit.Verify(d.auditPath)
			if verr == nil && report.OK {
				d.auditMu.Lock()
				d.auditBroken = nil
				d.auditMu.Unlock()
				broken = nil
			}
		}
		if broken != nil {
			return protocol.Fail(protocol.CodeCorrupt, "audit chain invalid; refusing to unlock: "+broken.Error())
		}
		if remaining := d.sess.BackoffRemaining(); remaining > 0 {
			secs := int(remaining.Seconds()) + 1
			return protocol.FailRetry(protocol.CodeLocked,
				fmt.Sprintf("too many failed attempts; retry in %ds", secs), secs)
		}
		password := argString(req.Args, "password")
		body, err := d.store.Unlock(password)
		if err != nil {
			retry, stop := d.sess.Failure()
			msg := "unlock failed"
			if errors.Is(err, crypto.ErrBadPassword) {
				msg = "wrong master password"
			} else {
				msg = err.Error()
			}
			if stop {
				go d.Stop()
				return protocol.FailRetry(protocol.CodeInternal, msg+"; too many failed attempts, daemon stopping", int(retry.Seconds()))
			}
			return protocol.FailRetry(protocol.CodeLocked, msg, int(retry.Seconds()))
		}
		dek, kek := d.store.DEKKEK()
		if dur > 0 {
			d.sess.UnlockWithDuration(dek, kek, dur)
		} else {
			d.sess.Unlock(dek, kek)
		}
		crypto.Zero(dek)
		crypto.Zero(kek)
		d.redactor.Reset(secretsOf(body)...)
		return protocol.OK(map[string]any{"status": "unlocked", "credentials": len(body.Credentials)})
	case "audit.verify":
		report, err := audit.Verify(d.auditPath)
		if err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		return protocol.OK(map[string]any{"ok": report.OK, "records": report.Records,
			"problem": report.Problem, "first_seq": report.FirstSeq, "last_seq": report.LastSeq})
	case "cred.restore":
		p := argString(req.Args, "from")
		if p == "" {
			return protocol.Fail(protocol.CodeBadArgs, "missing --from")
		}
		if err := d.store.RestoreFrom(p); err != nil {
			return protocol.Fail(protocol.CodeInternal, err.Error())
		}
		return protocol.OK(map[string]any{"status": "restored", "from": p})
	case "doctor":
		return d.doctor(req)
	default:
		return protocol.Fail(protocol.CodeBadArgs, "unknown operation")
	}
}

func platformServiceStatus() string {
	s, err := platform.Current().ServiceStatus()
	if err != nil {
		return err.Error()
	}
	return strings.TrimSpace(s)
}
