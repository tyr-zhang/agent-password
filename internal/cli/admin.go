package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tyr-zhang/agent-password/internal/daemon"
	"github.com/tyr-zhang/agent-password/internal/platform"
	"github.com/tyr-zhang/agent-password/internal/store"
	"golang.org/x/term"
)

func init() {
	register(&Command{
		Name: "init", Group: "Management (human)", Syntax: "agent-pwd init",
		Summary: "initialize the vault and set the master password",
		Flags: []Flag{{Name: "password", Summary: "master password (prefer interactive prompt)"},
			{Name: "new-password", Summary: "same as --password"}},
		Doc: []string{"The master password is never stored. Losing it means losing the vault."},
		Run: cmdInit,
	})
	register(&Command{
		Name: "unlock", Group: "Management (human)", Syntax: "agent-pwd unlock",
		Summary: "unlock the session in the running daemon",
		Flags: []Flag{{Name: "password", Summary: "master password (prefer interactive prompt)"},
			{Name: "duration", Summary: "validity for this unlock (Go duration, e.g. 30m); capped by hard timeout"}},
		Run: func(c *Context) int {
			p, err := readMaster(c, "password")
			if err != nil {
				return c.Fail(1, err.Error())
			}
			result, e := Call("unlock", map[string]any{"password": p, "duration": c.String("duration", "")})
			return emit(c, result, e)
		},
	})
	register(&Command{
		Name: "lock", Group: "Management (human)", Syntax: "agent-pwd lock [--all]",
		Summary: "zeroize session keys and invalidate fill handles/pending actions",
		Flags:   []Flag{{Name: "all", Bool: true, Summary: "lock every unlocked vault, not just this one"}},
		Doc:     []string{"Without --all only the addressed vault is locked (see --vault)."},
		Run: func(c *Context) int {
			result, e := Call("lock", map[string]any{"all": c.Bool("all")})
			return emit(c, result, e)
		},
	})
	register(&Command{
		Name: "vault list", Group: "Management (human)", Syntax: "agent-pwd vault list",
		Summary: "list vaults with their initialized and unlocked state",
		Doc:     []string{"Every other command addresses one vault with --vault <name>; the default is `default`."},
		Run:     simpleCall("vault.list"),
	})
	register(&Command{
		Name: "vault export", Group: "Management (human)",
		Syntax:  "agent-pwd vault export --vault <name> --output <path> [--with-audit] [--with-known-hosts] [--force]",
		Summary: "export one named encrypted vault for migration to another machine",
		Flags: []Flag{
			{Name: "output", Summary: "destination archive path (required)"},
			{Name: "with-audit", Bool: true, Summary: "include audit.log (not included by default)"},
			{Name: "with-known-hosts", Bool: true, Summary: "include known_hosts (not included by default)"},
			{Name: "force", Bool: true, Summary: "replace an existing archive"},
		},
		Doc: []string{
			"--vault is required; there is no default and no bulk export.",
			"The target vault must be unlocked; export refuses a locked vault.",
			"The archive contains ciphertext only: no master password, no plaintext credential and no backups.",
			"Unlock the imported vault on the new machine with the source master password.",
		},
		Run: cmdVaultExport,
	})
	register(&Command{
		Name: "vault import", Group: "Management (human)",
		Syntax:  "agent-pwd vault import --from <archive> [--as <name>]",
		Summary: "import encrypted vault files from another machine",
		Flags: []Flag{
			{Name: "from", Summary: "archive path (required)"},
			{Name: "as", Summary: "import a single-vault archive under a different vault name"},
		},
		Doc: []string{
			"Existing vault names are refused; there is no merge. Lock the target vault first.",
			"Use the source master password to unlock; rotate-password can change it afterwards.",
		},
		Run: cmdVaultImport,
	})
	register(&Command{
		Name: "vault delete", Group: "Management (human)",
		Syntax:  "agent-pwd vault delete --vault <name> --yes [--hard]",
		Summary: "delete one named vault (quarantine by default)",
		Flags: []Flag{
			{Name: "yes", Bool: true, Summary: "confirm deletion (required)"},
			{Name: "hard", Bool: true, Summary: "permanently delete instead of quarantining"},
		},
		Doc: []string{
			"--vault is required; there is no default.",
			"The vault must be locked; deletion refuses an unlocked vault.",
		},
		Run: cmdVaultDelete,
	})
	register(&Command{
		Name: "status", Group: "Management (human)", Syntax: "agent-pwd status",
		Summary: "show daemon, session and KDF status (no secrets)",
		Run:     simpleCall("status"),
	})
	register(&Command{
		Name: "cred add", Group: "Management (human)", Syntax: "agent-pwd cred add <web|ssh|db|redis|envvar|api> <label>",
		Summary: "interactively add a credential; secret fields never enter shell history",
		Flags: []Flag{
			{Name: "secret", Summary: "optional JSON secret object (for automation only)"},
			{Name: "tags", Summary: "comma-separated tags"},
			{Name: "port", Summary: "server port (optional; overrides secret.port)"},
		},
		Doc: []string{
			"Without --secret, fields are read from the terminal/stdin; sensitive fields are hidden.",
			"Adding an existing label overwrites that credential; its ID and created_at are preserved.",
		},
		Run: cmdCredAdd,
	})
	register(&Command{
		Name: "cred list", Group: "Management (human)", Syntax: "agent-pwd cred list",
		Summary: "list credential metadata", Run: simpleCall("cred.list"),
	})
	register(&Command{
		Name: "cred show", Group: "Management (human)", Syntax: "agent-pwd cred show <label/id>",
		Summary: "show metadata only; there is no path that prints a secret",
		Run: func(c *Context) int {
			result, e := Call("cred.show", map[string]any{"id": c.Arg(0)})
			return emit(c, result, e)
		},
	})
	register(&Command{
		Name: "cred verify", Group: "Management (human)",
		Syntax:  "agent-pwd cred verify <label/id> [--field <name>[,<name>]]",
		Summary: "compare values you type in a terminal with the stored ones; reports only whether they match",
		Flags:   []Flag{{Name: "field", Summary: "compare these fields, comma-separated or repeated; without them the login fields are compared together"}},
		Doc: []string{
			"Run it in your own terminal: every value is typed at a prompt, has no flag, cannot be piped and never reaches an agent.",
			"Without --field, a web credential compares username and password together, and an ssh or db credential server_user and password.",
			"--field compares any stored fields instead: for ssh host, port, server_user, password, key_path and passphrase; for db protocol, host, port, server_user, password and database; for redis host, port and password; for envvar the variable names. A private key is not typable and a field nothing is stored for is refused.",
			"Values that are not secret — the user names, host, port, protocol, database and key path — are shown while typed; the rest are read with echo off.",
			`A match prints {"match": true}; a mismatch prints {"match": false} and exits 1, without saying which value differs.`,
			"Each mismatch backs the next attempt off (1s, 2s, 4s, 8s) and the fifth stops the daemon.",
			"A match shows only that the vault holds what you typed, not that the service still accepts it.",
		},
		Run: cmdCredVerify,
	})
	register(&Command{
		Name: "cred rm", Group: "Management (human)", Syntax: "agent-pwd cred rm <label/id>",
		Summary: "delete a credential",
		Run: func(c *Context) int {
			result, e := Call("cred.rm", map[string]any{"id": c.Arg(0)})
			return emit(c, result, e)
		},
	})
	register(&Command{
		Name: "cred rename", Group: "Management (human)",
		Syntax:  "agent-pwd cred rename <label/id> <new-label>",
		Summary: "change a credential's label; its ID, secret and history stay",
		Doc: []string{
			"A label another credential already answers to is refused; re-adding it with `cred add` is the way to replace one.",
			"References by the old label stop resolving; the ID keeps working.",
		},
		Run: func(c *Context) int {
			result, e := callDaemon("cred.rename", map[string]any{"id": c.Arg(0), "label": c.Arg(1)})
			return emit(c, result, e)
		},
	})
	register(&Command{
		Name: "cred restore", Group: "Management (human)", Syntax: "agent-pwd cred restore --from <backup>",
		Summary: "restore a vault backup after explicit human verification",
		Flags:   []Flag{{Name: "from", Summary: "path to vault.dat.bak.N"}},
		Run: func(c *Context) int {
			result, e := Call("cred.restore", map[string]any{"from": c.String("from", "")})
			return emit(c, result, e)
		},
	})
	register(&Command{Name: "audit tail", Group: "Management (human)", Syntax: "agent-pwd audit tail [--n 50]",
		Summary: "show the latest audit records (no secret material)",
		Flags:   []Flag{{Name: "n", Summary: "number of records", Default: "50"}},
		Run: func(c *Context) int {
			result, e := Call("audit.tail", map[string]any{"n": c.Int("n", 50)})
			return emit(c, result, e)
		}})
	register(&Command{Name: "audit verify", Group: "Management (human)", Syntax: "agent-pwd audit verify",
		Summary: "verify the full audit hash chain", Run: simpleCall("audit.verify")})
	register(&Command{Name: "doctor", Group: "Management (human)", Syntax: "agent-pwd doctor",
		Summary: "check permissions, backups, audit chain, daemon and platform hardening", Run: simpleCall("doctor")})
	register(&Command{Name: "rotate-password", Group: "Management (human)", Syntax: "agent-pwd rotate-password [--new-salt]",
		Summary: "change the master password (rewrap DEK only unless --new-salt)",
		Flags: []Flag{{Name: "new-salt", Bool: true, Summary: "derive a fresh DEK and re-encrypt all credentials"},
			{Name: "password", Summary: "current master password (prefer interactive prompt)"},
			{Name: "new-password", Summary: "new password (prefer interactive prompt)"}},
		Run: cmdRotatePassword})
	register(&Command{Name: "service install", Group: "Management (human)", Syntax: "agent-pwd service install",
		Summary: "install a per-user LaunchAgent / systemd unit / scheduled task",
		Run: func(c *Context) int {
			exe, err := os.Executable()
			if err != nil {
				return c.Fail(1, err.Error())
			}
			if err := platform.Current().InstallService(exe); err != nil {
				return c.Fail(1, err.Error())
			}
			return c.PrintJSON(map[string]any{"status": "installed"})
		}})
	register(&Command{Name: "service uninstall", Group: "Management (human)", Syntax: "agent-pwd service uninstall",
		Summary: "remove the per-user autostart entry", Run: func(c *Context) int {
			if err := platform.Current().UninstallService(); err != nil {
				return c.Fail(1, err.Error())
			}
			return c.PrintJSON(map[string]any{"status": "uninstalled"})
		}})
	register(&Command{Name: "service status", Group: "Management (human)", Syntax: "agent-pwd service status",
		Summary: "report autostart status", Run: func(c *Context) int {
			s, err := platform.Current().ServiceStatus()
			if err != nil {
				return c.Fail(1, err.Error())
			}
			return emit(c, map[string]any{"status": strings.TrimSpace(s)}, nil)
		}})
	register(&Command{
		Name: "upgrade", Group: "Management (human)",
		Syntax:  "agent-pwd upgrade [--check] [--version <tag>]",
		Summary: "replace the installed binary with a newer release and restart the daemon",
		Flags: []Flag{
			{Name: "check", Bool: true, Summary: "report the latest release without installing anything"},
			{Name: "version", Summary: "release tag to install; needed to replace a development build"},
		},
		Doc: []string{
			"Downloads come from this project's GitHub releases and are checked against the release's checksums.txt, which is unsigned.",
			`A development build (version "dev") is left alone unless --version names the release to install.`,
			"The previous binary is kept as agent-pwd.prev. A running daemon is restarted, which locks every vault: run agent-pwd unlock afterwards.",
		},
		Run: cmdUpgrade,
	})
	register(&Command{Name: "daemon", Group: "Internal", Syntax: "agent-pwd daemon [--foreground]",
		Hidden: true, Summary: "run the resident daemon (never started implicitly)",
		Flags: []Flag{{Name: "foreground", Bool: true, Summary: "stay attached to the terminal"}},
		Run: func(c *Context) int {
			d, err := daemon.New(daemon.ConfigFromEnv())
			if err != nil {
				return c.Fail(1, err.Error())
			}
			if c.Bool("foreground") {
				ctx, stop := context.WithCancel(context.Background())
				defer stop()
				installSignals(ctx, stop)
				if err := d.Run(ctx); err != nil {
					c.Warn(err.Error())
					return 1
				}
				return 0
			}
			exe, err := os.Executable()
			if err != nil {
				return c.Fail(1, err.Error())
			}
			if err := detachDaemon(exe); err != nil {
				return c.Fail(1, err.Error())
			}
			return 0
		}})
}

func simpleCall(op string) func(*Context) int {
	return func(c *Context) int {
		result, e := Call(op, map[string]any{})
		return emit(c, result, e)
	}
}

func cmdInit(c *Context) int {
	pass, err := readMaster(c, "new-password")
	if err != nil {
		return c.Fail(1, err.Error())
	}
	if c.String("password", "") == "" && c.String("new-password", "") == "" {
		again, err := readLine(c, c.T("confirm master password")+": ", true)
		if err != nil || again != pass {
			return c.Fail(1, c.T("passwords do not match"))
		}
	}
	dir, err := platform.DataDir()
	if err != nil {
		return c.Fail(1, err.Error())
	}
	// Move a legacy single-vault directory before resolving any vault path.
	if _, err := store.EnsureLayout(dir); err != nil {
		return c.Fail(1, err.Error())
	}
	vaultDir, err := store.VaultDir(dir, currentVault)
	if err != nil {
		return c.Fail(1, err.Error())
	}
	if err := os.MkdirAll(vaultDir, 0o700); err != nil {
		return c.Fail(1, err.Error())
	}
	s := store.New(filepath.Join(vaultDir, "vault.dat"))
	body := &store.Body{Schema: 1, UpdatedAt: time.Now().UTC(),
		Credentials: []store.Credential{}}
	if err := s.Create(pass, body); err != nil {
		return c.Fail(1, err.Error())
	}
	return c.PrintJSON(map[string]any{"status": "initialized", "vault": currentVault,
		"vault_path": s.Path(), "next": c.T("start the daemon, then agent-pwd unlock")})
}

func cmdRotatePassword(c *Context) int {
	old, err := readMaster(c, "password")
	if err != nil {
		return c.Fail(1, err.Error())
	}
	next := c.String("new-password", "")
	if next == "" {
		var err error
		next, err = readLine(c, c.T("new master password")+": ", true)
		if err != nil || next == "" {
			return c.Fail(1, c.T("new password is empty or unreadable"))
		}
		again, err := readLine(c, c.T("confirm new master password")+": ", true)
		if err != nil || again != next {
			return c.Fail(1, c.T("passwords do not match"))
		}
	}
	result, e := Call("auth.rotate-password", map[string]any{
		"old_password": old, "new_password": next, "new_salt": c.Bool("new-salt"),
	})
	return emit(c, result, e)
}

var stdinReader = bufio.NewReader(os.Stdin)

func readMaster(c *Context, flag string) (string, error) {
	if v := c.String(flag, ""); v != "" {
		return v, nil
	}
	if v := c.String("password", ""); v != "" {
		return v, nil
	}
	return readLine(c, c.T("master password")+": ", true)
}

func readLine(c *Context, prompt string, hidden bool) (string, error) {
	fmt.Fprint(c.Stderr, prompt)
	if hidden && term.IsTerminal(int(os.Stdin.Fd())) {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(c.Stderr)
		return string(b), err
	}
	line, err := stdinReader.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	if line == "" {
		return "", fmt.Errorf("%s", c.T("no input available; use a terminal or --password"))
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func cmdCredAdd(c *Context) int {
	kind, label := c.Arg(0), c.Arg(1)
	if !store.ValidKind(store.Kind(kind)) || label == "" {
		return c.Fail(1, c.T("usage: cred add <web|ssh|db|redis|envvar|api> <label>"))
	}
	var secret store.Secret
	if raw := c.String("secret", ""); raw != "" {
		if err := json.Unmarshal([]byte(raw), &secret); err != nil {
			return c.Fail(1, c.T("invalid --secret JSON: %s", err.Error()))
		}
	} else {
		var err error
		secret, err = promptSecret(c, store.Kind(kind))
		if err != nil {
			return c.Fail(1, err.Error())
		}
	}
	result, e := Call("cred.add", map[string]any{
		"kind": kind, "label": label, "secret": secret,
		"tags": c.Strings("tags"),
	})
	return emit(c, result, e)
}

func promptSecret(c *Context, kind store.Kind) (store.Secret, error) {
	var s store.Secret
	var portText, tlsText string
	fields := []struct {
		name   string
		target *string
		hidden bool
	}{}
	switch kind {
	case store.KindWeb:
		fields = []struct {
			name   string
			target *string
			hidden bool
		}{{"username", &s.Username, false}, {"password", &s.Password, true}}
	case store.KindSSH:
		fields = []struct {
			name   string
			target *string
			hidden bool
		}{{"host", &s.Host, false},
			{"port (optional)", &portText, false},
			{"server_user", &s.ServerUser, false},
			{"password (or leave empty for key)", &s.Password, true},
			{"private_key (optional)", &s.PrivateKey, true},
			{"key_path (optional)", &s.KeyPath, false},
			{"passphrase (optional)", &s.Passphrase, true}}
	case store.KindDB:
		fields = []struct {
			name   string
			target *string
			hidden bool
		}{{"protocol (mysql/postgres)", &s.Protocol, false}, {"host", &s.Host, false},
			{"port (optional)", &portText, false},
			{"server_user", &s.ServerUser, false},
			{"password", &s.Password, true},
			{"database (optional)", &s.Database, false}}
	case store.KindRedis:
		fields = []struct {
			name   string
			target *string
			hidden bool
		}{{"host", &s.Host, false},
			{"port (optional)", &portText, false},
			{"password (optional)", &s.Password, true},
			{"tls (y/N, optional)", &tlsText, false}}
	case store.KindAPI:
		fields = []struct {
			name   string
			target *string
			hidden bool
		}{{"origin (https://api.example.com, http:// on localhost)", &s.Host, false},
			{"token", &s.Token, true},
			{"auth (bearer/header, optional)", &s.Auth, false},
			{"header name (for auth=header, optional)", &s.Header, false}}
	case store.KindEnvVar:
		vars, err := promptEnvVars(c)
		if err != nil {
			return s, err
		}
		s.Vars = vars
	}
	for _, f := range fields {
		v, err := readLine(c, c.T(f.name)+": ", f.hidden)
		if err != nil {
			return s, err
		}
		*f.target = v
	}
	if n := parsePort(portText); n > 0 {
		s.Port = n
	}
	switch strings.ToLower(strings.TrimSpace(tlsText)) {
	case "y", "yes", "true", "1":
		s.TLS = true
	}
	// Backward-compatible alias: --port overrides secret.port.
	if v := c.Int("port", 0); v > 0 {
		s.Port = v
	}
	return s, nil
}

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// promptEnvVars reads any number of KEY/VALUE pairs. Values are hidden, so no
// secret reaches the shell history. An empty key ends the loop; the first pair
// is required.
func promptEnvVars(c *Context) (map[string]string, error) {
	vars := map[string]string{}
	for {
		name, err := readLine(c, c.T("key (empty to finish)")+": ", false)
		if err != nil {
			return nil, err
		}
		name = strings.TrimSpace(name)
		if name == "" {
			if len(vars) == 0 {
				return nil, fmt.Errorf("%s", c.T("envvar requires at least one key and value"))
			}
			return vars, nil
		}
		if !envNamePattern.MatchString(name) {
			c.Warn(c.T("invalid environment variable name: %s", name))
			continue
		}
		if _, exists := vars[name]; exists {
			c.Warn(c.T("duplicate environment variable: %s", name))
			continue
		}
		value, err := readLine(c, c.T("value")+": ", true)
		if err != nil {
			return nil, err
		}
		if value == "" {
			c.Warn(c.T("environment variable %s has no value", name))
			continue
		}
		vars[name] = value
	}
}

func parsePort(text string) int {
	n, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || n <= 0 || n > 65535 {
		return 0
	}
	return n
}

func cmdCredVerify(c *Context) int {
	ref := c.Arg(0)
	if ref == "" {
		return c.Fail(1, c.T("usage: cred verify <label/id> [--field <name>[,<name>]]"))
	}
	// Without a terminal nothing can be typed, so the daemon is not asked.
	if !stdinIsTerminal() {
		return c.Fail(1, c.T("cred verify needs a terminal: type the values yourself, never pipe them or hand them to an agent"))
	}
	field := c.String("field", "")
	// Ask first what this credential compares, so nothing is typed into a
	// command that would stop anyway: an unknown label, a locked vault, or
	// the wait left by an earlier mismatch.
	plan, e := callDaemon("cred.verify", verifyArgs(ref, field, nil))
	if e != nil {
		return emit(c, plan, e)
	}
	names, _ := plan["fields"].([]any)
	if len(names) == 0 {
		return c.Fail(1, c.T("daemon response names nothing to compare"))
	}
	values := make(map[string]any, len(names))
	for _, n := range names {
		name, _ := n.(string)
		if name == "" {
			return c.Fail(1, c.T("daemon response names nothing to compare"))
		}
		value, err := readVerifyValue(c, ref, name)
		if err != nil {
			return c.Fail(1, err.Error())
		}
		values[name] = value
	}
	return submitVerify(c, ref, field, values)
}

// Terminal access for `cred verify` goes through these variables so tests can
// cover both reads and the refusal without a pseudo-terminal.
var (
	stdinIsTerminal = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
	readHiddenLine  = func() ([]byte, error) { return term.ReadPassword(int(os.Stdin.Fd())) }
	readEchoedLine  = func() ([]byte, error) {
		line, err := stdinReader.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		return []byte(strings.TrimRight(line, "\r\n")), nil
	}
)

// echoedWhileTyped names the fields shown while typed: everything that is
// not secret. A user name is shown as when stored, and so are the fields
// that say where to connect and how — a value one can safely read back over
// a shoulder, or type again from a note.
var echoedWhileTyped = map[string]bool{
	"username": true, "server_user": true, "host": true, "port": true,
	"protocol": true, "database": true, "key_path": true,
}

// readVerifyValue reads the value of one field for `cred verify` from the
// terminal. Anything that is not secret is shown while it is typed; every
// secret value is read with echo off. Anything that is not a terminal is
// refused: the values must be typed by a person, never piped, scripted or
// relayed through an agent.
func readVerifyValue(c *Context, ref, field string) (string, error) {
	if !stdinIsTerminal() {
		return "", errors.New(c.T("cred verify needs a terminal: type the values yourself, never pipe them or hand them to an agent"))
	}
	fmt.Fprint(c.Stderr, c.T("%s (%s): ", field, ref))
	var b []byte
	var err error
	if echoedWhileTyped[field] {
		b, err = readEchoedLine()
	} else {
		b, err = readHiddenLine()
		fmt.Fprintln(c.Stderr)
	}
	if err != nil {
		return "", errors.New(c.T("could not read the value: %s", err.Error()))
	}
	if len(b) == 0 {
		return "", errors.New(c.T("no value entered"))
	}
	return string(b), nil
}

// callDaemon is the transport `cred verify` talks through; tests replace it
// so they need no daemon. Only the integration tests start one: the daemon's
// IPC endpoint is named per user on Windows and Linux, so two test binaries
// starting daemons side by side would replace each other's endpoint.
var callDaemon = Call

// verifyArgs is one `cred.verify` request: the credential, the field named
// on the command line if any, and the typed values once there are any.
func verifyArgs(ref, field string, values map[string]any) map[string]any {
	args := map[string]any{"id": ref}
	if field != "" {
		args["field"] = field
	}
	if len(values) > 0 {
		args["values"] = values
	}
	return args
}

// submitVerify asks the daemon to compare the typed values with the stored
// ones. A mismatch is a complete answer rather than a failure to run, so it
// prints the result object like a match does and still exits non-zero.
func submitVerify(c *Context, ref, field string, values map[string]any) int {
	result, e := callDaemon("cred.verify", verifyArgs(ref, field, values))
	if e != nil {
		return emit(c, result, e)
	}
	code := emit(c, result, nil)
	if match, _ := result["match"].(bool); !match {
		return 1
	}
	return code
}
