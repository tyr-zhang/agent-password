package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tyr-zhang/agent-password/internal/audit"
	"github.com/tyr-zhang/agent-password/internal/protocol"
	"github.com/tyr-zhang/agent-password/internal/session"
	"github.com/tyr-zhang/agent-password/internal/store"
)

const (
	siteUser      = "alice"
	sitePassword  = "verify-site-canary-2468"
	dbUser        = "verify-db-user-1122"
	dbPassword    = "verify-db-canary-3344"
	dbName        = "verify-db-name-9911"
	dbPort        = "63306"
	redisPassword = "verify-redis-canary-5566"
	deployToken   = "verify-token-canary-1357"
	deployUser    = "verify-user-canary-9090"
	singleVar     = "verify-single-canary-7788"
	sshPassphrase = "verify-passphrase-canary-4242"
	sshPort       = "2222"
	redisPort     = "6379"
	typed         = "verify-typed-value-5555"
)

func one(field, value string) map[string]string {
	return map[string]string{field: value}
}

// verify sends one `cred verify` request and returns the daemon's answer.
// values maps each compared field to what was typed for it; with none the
// request only asks what the credential compares.
func verify(d *Daemon, vault, ref, field string, values map[string]string) protocol.Response {
	args := map[string]any{"id": ref}
	if field != "" {
		args["field"] = field
	}
	// The wire carries values as a generic map, as json.Unmarshal produces.
	typed := map[string]any{}
	for name, value := range values {
		typed[name] = value
	}
	if len(typed) > 0 {
		args["values"] = typed
	}
	return d.dispatch(protocol.Request{Op: "cred.verify", Vault: vault, Args: args})
}

// addTyped adds a credential of any kind; addCredential is fixed to envvar.
func addTyped(t *testing.T, d *Daemon, vault, kind, label string, secret map[string]any) store.PublicCredential {
	t.Helper()
	resp := d.dispatch(protocol.Request{Op: "cred.add", Vault: vault,
		Args: map[string]any{"kind": kind, "label": label, "secret": secret}})
	if !resp.OK {
		t.Fatalf("cred.add %s: %+v", label, resp.Error)
	}
	pub, _ := resp.Result["credential"].(store.PublicCredential)
	return pub
}

// shortBackoff gives a vault's session a backoff step of tens of milliseconds
// so a test can walk through several failures without sleeping for seconds.
// Call it before initVault, so the vault unlocks into that session.
func shortBackoff(t *testing.T, d *Daemon, vault string) *vaultState {
	t.Helper()
	v, err := d.vault(vault)
	if err != nil {
		t.Fatalf("resolve vault %s: %v", vault, err)
	}
	v.sess = session.New(session.Config{
		IdleTimeout: time.Hour, HardTimeout: time.Hour, BackoffStep: 20 * time.Millisecond,
	})
	v.sess.OnLock(func() { v.store.Lock(); v.redactor.Reset() })
	return v
}

// settleVerify waits until the vault's verify backoff has run out.
func settleVerify(t *testing.T, v *vaultState) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for v.sess.VerifyBackoff() > 0 {
		if time.Now().After(deadline) {
			t.Fatal("verify backoff did not run out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// verifyTrail lists every audit record of a vault as action/outcome.
func verifyTrail(t *testing.T, v *vaultState) []string {
	t.Helper()
	recs, err := audit.Tail(v.auditPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.Action+"/"+r.Outcome)
	}
	return out
}

func assertNoSecret(t *testing.T, where string, text string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(text, s) {
			t.Fatalf("%s contains %q", where, s)
		}
	}
}

// everySecret is what no output may carry. The ports are left out: they are
// not secrets, and a bare number would keep colliding with the hex of the
// audit hashes around it.
var everySecret = []string{siteUser, sitePassword, dbUser, dbPassword, dbName,
	redisPassword, deployToken, deployUser, singleVar, sshPassphrase, typed}

func TestCredVerifyMatchReportsOnlyTheMatch(t *testing.T) {
	d := newTestDaemon(t)
	v := initVault(t, d, "", "pass-verify")
	site := addTyped(t, d, "", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})
	addTyped(t, d, "", "db", "database", map[string]any{
		"protocol": "mysql", "host": "127.0.0.1", "port": 63306, "server_user": dbUser,
		"password": dbPassword, "database": dbName})
	addTyped(t, d, "", "ssh", "bastion", map[string]any{
		"host": "127.0.0.1", "port": 2222, "server_user": "u",
		"key_path": "/keys/id_ed25519", "passphrase": sshPassphrase})
	addTyped(t, d, "", "redis", "cache", map[string]any{
		"host": "127.0.0.1", "port": 6379, "password": redisPassword})
	addTyped(t, d, "", "envvar", "deploy", map[string]any{
		"vars": map[string]any{"DEPLOY_TOKEN": deployToken, "REGISTRY_USER": deployUser}})
	addTyped(t, d, "", "envvar", "single", map[string]any{"vars": map[string]any{"ONLY_VAR": singleVar}})

	cases := []struct {
		ref, field string
		values     map[string]string
	}{
		{"site", "", map[string]string{"username": siteUser, "password": sitePassword}}, // the whole login
		{"site", "password", one("password", sitePassword)},                             // one field on its own
		{"site", "username", one("username", siteUser)},
		{site.ID, "", map[string]string{"username": siteUser, "password": sitePassword}}, // legacy id
		{"database", "", map[string]string{"server_user": dbUser, "password": dbPassword}},
		{"database", "password", one("password", dbPassword)},
		{"database", "server_user", one("server_user", dbUser)},
		// A named list of stored fields, comma-separated, in any order: the
		// credential compares them in the order its kind spells them.
		{"database", "protocol,database,port", map[string]string{
			"protocol": "mysql", "database": dbName, "port": dbPort}},
		{"bastion", "server_user", one("server_user", "u")}, // key-only ssh: the user is all it has
		{"bastion", "passphrase,host,passphrase", map[string]string{
			"passphrase": sshPassphrase, "host": "127.0.0.1"}}, // a name twice, the list unordered
		{"cache", "", one("password", redisPassword)}, // redis has no user
		{"cache", "port,host", map[string]string{"port": redisPort, "host": "127.0.0.1"}},
		{"deploy", "DEPLOY_TOKEN", one("DEPLOY_TOKEN", deployToken)},
		{"deploy", "REGISTRY_USER", one("REGISTRY_USER", deployUser)},
		{"deploy", "REGISTRY_USER,DEPLOY_TOKEN", map[string]string{
			"REGISTRY_USER": deployUser, "DEPLOY_TOKEN": deployToken}}, // the variables in one comparison
		{"single", "", one("ONLY_VAR", singleVar)},      // one variable, no --field
		{"single", "value", one("ONLY_VAR", singleVar)}, // the alias for a single variable
	}
	for _, tc := range cases {
		resp := verify(d, "", tc.ref, tc.field, tc.values)
		if !resp.OK || resp.Result["match"] != true {
			t.Fatalf("verify %s %q %v: %+v", tc.ref, tc.field, tc.values, resp)
		}
		if len(resp.Result) != 1 {
			t.Fatalf("verify returned more than the match bit: %+v", resp.Result)
		}
		assertNoSecret(t, "verify response", mustJSON(resp), everySecret...)
	}

	// Every attempt is on record as started then matched, without a value.
	var want []string
	for range cases {
		want = append(want, "verify/started", "verify/match")
	}
	if trail := verifyTrail(t, v); strings.Join(trail, ",") != strings.Join(want, ",") {
		t.Fatalf("audit trail %v, want %v", trail, want)
	}
	auditData, err := os.ReadFile(v.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	assertNoSecret(t, "audit log", string(auditData), everySecret...)
}

func TestCredVerifyRefusesWhatItCannotCompare(t *testing.T) {
	d := newTestDaemon(t)
	v := initVault(t, d, "", "pass-verify")
	addTyped(t, d, "", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})
	addTyped(t, d, "", "db", "database", map[string]any{
		"protocol": "mysql", "host": "127.0.0.1", "server_user": dbUser, "password": dbPassword})
	addTyped(t, d, "", "ssh", "bastion", map[string]any{
		"host": "127.0.0.1", "server_user": "u", "key_path": "/keys/id_ed25519"})
	addTyped(t, d, "", "redis", "cache", map[string]any{"host": "127.0.0.1"})
	addTyped(t, d, "", "envvar", "deploy", map[string]any{
		"vars": map[string]any{"DEPLOY_TOKEN": deployToken, "REGISTRY_USER": deployUser}})

	// A kind that older versions wrote stays findable but cannot be verified.
	body, err := v.store.Body()
	if err != nil {
		t.Fatal(err)
	}
	body.Credentials = append(body.Credentials, store.Credential{
		ID: "cred_old", Kind: store.KindLegacyServer, Label: "legacy-host"})
	if err := v.store.Save(body); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, ref, field string
		values           map[string]string
		code             string
	}{
		{"unknown credential", "missing", "", one("password", typed), protocol.CodeNotFound},
		{"no password typed", "site", "", map[string]string{"username": siteUser}, protocol.CodeBadArgs},
		{"empty password typed", "site", "", map[string]string{"username": siteUser, "password": ""}, protocol.CodeBadArgs},
		{"a value for a field that is not compared", "site", "", map[string]string{
			"username": siteUser, "password": sitePassword, "host": "example.com"}, protocol.CodeBadArgs},
		{"only the password named, a username typed", "site", "password", map[string]string{
			"username": siteUser}, protocol.CodeBadArgs},
		{"a web credential has no server_user", "site", "server_user", one("server_user", siteUser), protocol.CodeBadArgs},
		{"totp is not a login value", "site", "totp", one("totp", "123456"), protocol.CodeBadArgs},
		{"a db credential has no username", "database", "username", one("username", dbUser), protocol.CodeBadArgs},
		{"two variables, none named", "deploy", "", one("DEPLOY_TOKEN", deployToken), protocol.CodeBadArgs},
		{"no such variable", "deploy", "NO_SUCH_VAR", one("NO_SUCH_VAR", deployToken), protocol.CodeBadArgs},
		{"variables named password", "deploy", "password", one("password", typed), protocol.CodeBadArgs},
		{"key-only ssh: no password to compare", "bastion", "", map[string]string{
			"server_user": "u", "password": typed}, protocol.CodeBadArgs},
		{"a private key cannot be typed", "bastion", "private_key", one("private_key", typed), protocol.CodeBadArgs},
		{"a field nothing is stored for", "database", "database", one("database", dbName), protocol.CodeBadArgs},
		{"unauthenticated redis", "cache", "", one("password", typed), protocol.CodeBadArgs},
		{"redis has only a password", "cache", "server_user", one("server_user", "u"), protocol.CodeBadArgs},
		{"redis without a port", "cache", "port", one("port", "6379"), protocol.CodeBadArgs},
		{"retired kind", "legacy-host", "", one("password", typed), protocol.CodeBadArgs},
	} {
		resp := verify(d, "", tc.ref, tc.field, tc.values)
		if resp.OK || resp.Error == nil || resp.Error.Code != tc.code {
			t.Fatalf("%s: want %s: %+v", tc.name, tc.code, resp)
		}
		assertNoSecret(t, tc.name, mustJSON(resp), everySecret...)
	}
	// Nothing above compared a value, so nothing was spent or recorded.
	if remaining := v.sess.VerifyBackoff(); remaining != 0 {
		t.Fatalf("an unusable request consumed an attempt: %v", remaining)
	}
	if trail := verifyTrail(t, v); len(trail) != 0 {
		t.Fatalf("an unusable request reached the audit log: %v", trail)
	}
}

// A request without values names what the credential compares, so the CLI
// knows what to prompt for. It compares nothing: nothing is spent, recorded,
// or revealed.
func TestCredVerifyNamesWhatItCompares(t *testing.T) {
	d := newTestDaemon(t)
	v := initVault(t, d, "", "pass-verify")
	addTyped(t, d, "", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})
	addTyped(t, d, "", "db", "database", map[string]any{
		"protocol": "mysql", "host": "127.0.0.1", "port": 63306, "server_user": dbUser, "password": dbPassword})
	addTyped(t, d, "", "ssh", "bastion", map[string]any{
		"host": "127.0.0.1", "port": 2222, "server_user": "u",
		"key_path": "/keys/id_ed25519", "passphrase": sshPassphrase})
	addTyped(t, d, "", "redis", "cache", map[string]any{
		"host": "127.0.0.1", "port": 6379, "password": redisPassword})
	addTyped(t, d, "", "envvar", "deploy", map[string]any{
		"vars": map[string]any{"DEPLOY_TOKEN": deployToken, "REGISTRY_USER": deployUser}})
	addTyped(t, d, "", "envvar", "single", map[string]any{"vars": map[string]any{"ONLY_VAR": singleVar}})

	for _, tc := range []struct {
		ref, field string
		want       []string
	}{
		{"site", "", []string{"username", "password"}},
		{"site", "password", []string{"password"}},
		{"site", "username", []string{"username"}},
		{"database", "", []string{"server_user", "password"}},
		// Key-only ssh has no password, so only its user can be compared.
		{"bastion", "server_user", []string{"server_user"}},
		// A list of stored fields, in the order the kind spells them whatever
		// the list said, and once however often it was named.
		{"database", "port", []string{"port"}},
		{"bastion", "passphrase,host,passphrase", []string{"host", "passphrase"}},
		{"cache", "port,host", []string{"host", "port"}},
		{"deploy", "REGISTRY_USER,DEPLOY_TOKEN", []string{"DEPLOY_TOKEN", "REGISTRY_USER"}},
		{"cache", "", []string{"password"}},
		{"deploy", "DEPLOY_TOKEN", []string{"DEPLOY_TOKEN"}},
		{"single", "", []string{"ONLY_VAR"}},
		{"single", "value", []string{"ONLY_VAR"}},
	} {
		resp := verify(d, "", tc.ref, tc.field, nil)
		if !resp.OK || len(resp.Result) != 1 {
			t.Fatalf("what %s %q compares: %+v", tc.ref, tc.field, resp)
		}
		got, _ := resp.Result["fields"].([]string)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("%s %q compares %v, want %v", tc.ref, tc.field, got, tc.want)
		}
	}
	for _, tc := range []struct {
		ref, field, code string
	}{
		{"missing", "", protocol.CodeNotFound},
		{"deploy", "", protocol.CodeBadArgs}, // two variables, none named
		{"deploy", "NO_SUCH_VAR", protocol.CodeBadArgs},
		{"site", "totp", protocol.CodeBadArgs},
		{"site", "host", protocol.CodeBadArgs},     // a web credential holds no host
		{"bastion", "private_key", protocol.CodeBadArgs}, // a key cannot be typed
		{"bastion", "", protocol.CodeBadArgs}, // key-only ssh: no stored password
	} {
		if resp := verify(d, "", tc.ref, tc.field, nil); resp.OK || resp.Error.Code != tc.code {
			t.Fatalf("what %s %q compares: want %s: %+v", tc.ref, tc.field, tc.code, resp)
		}
	}
	// Nothing above compared a value, so nothing was spent or recorded.
	if remaining := v.sess.VerifyBackoff(); remaining != 0 {
		t.Fatalf("naming the fields consumed an attempt: %v", remaining)
	}
	if trail := verifyTrail(t, v); len(trail) != 0 {
		t.Fatalf("naming the fields reached the audit log: %v", trail)
	}

	// The wait left by a mismatch is reported here too, before anything is
	// typed, rather than after.
	if resp := verify(d, "", "site", "", map[string]string{"username": typed, "password": typed}); resp.Result["match"] != false {
		t.Fatalf("mismatch: %+v", resp)
	}
	resp := verify(d, "", "site", "", nil)
	if resp.OK || resp.Error == nil || resp.Error.Code != protocol.CodeMismatch || resp.Error.RetryAfter < 1 {
		t.Fatalf("fields were named during the backoff: %+v", resp)
	}
}

func TestCredVerifyMismatchBacksOffWithoutLocking(t *testing.T) {
	d := newTestDaemon(t)
	v := initVault(t, d, "", "pass-verify")
	addTyped(t, d, "", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})
	addTyped(t, d, "", "web", "other", map[string]any{"username": "bob", "password": dbPassword})

	wrong := map[string]string{"username": siteUser, "password": typed}
	right := map[string]string{"username": siteUser, "password": sitePassword}
	resp := verify(d, "", "site", "", wrong)
	if !resp.OK || resp.Result["match"] != false || resp.Result["retry_after"] != 1 {
		t.Fatalf("first mismatch: %+v", resp)
	}
	// While the backoff runs, the right values are refused too: the wait is
	// per session, and a refusal compares nothing.
	for _, attempt := range []struct {
		ref    string
		values map[string]string
	}{
		{"site", wrong},
		{"site", right},
		{"other", map[string]string{"username": "bob", "password": dbPassword}},
	} {
		resp = verify(d, "", attempt.ref, "", attempt.values)
		if resp.OK || resp.Error == nil || resp.Error.Code != protocol.CodeMismatch || resp.Error.RetryAfter < 1 {
			t.Fatalf("attempt during backoff was not refused: %+v", resp)
		}
	}

	// The vault stays unlocked throughout, unlike after a failed
	// master-password proof.
	time.Sleep(1100 * time.Millisecond)
	if !v.sess.IsUnlocked() {
		t.Fatal("a mismatch locked the vault")
	}
	if resp := d.dispatch(protocol.Request{Op: "cred.list"}); !resp.OK {
		t.Fatalf("vault stopped serving during verify backoff: %+v", resp)
	}
	if resp = verify(d, "", "site", "", right); !resp.OK || resp.Result["match"] != true {
		t.Fatalf("verify after the backoff: %+v", resp)
	}
	want := []string{"verify/started", "verify/mismatch", "verify/started", "verify/match"}
	if trail := verifyTrail(t, v); strings.Join(trail, ",") != strings.Join(want, ",") {
		t.Fatalf("audit trail %v, want %v", trail, want)
	}
	auditData, err := os.ReadFile(v.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	assertNoSecret(t, "audit log", string(auditData), everySecret...)
}

// Which value differs is the person's business: a wrong user name and a wrong
// password get the same answer.
func TestCredVerifyMismatchDoesNotSayWhichValueDiffers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values map[string]string
	}{
		{"wrong username", map[string]string{"username": typed, "password": sitePassword}},
		{"wrong password", map[string]string{"username": siteUser, "password": typed}},
		{"both wrong", map[string]string{"username": typed, "password": typed}},
	} {
		d := newTestDaemon(t)
		initVault(t, d, "", "pass-verify")
		addTyped(t, d, "", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})
		resp := verify(d, "", "site", "", tc.values)
		if resp.Result["match"] != false || len(resp.Result) != 2 {
			t.Fatalf("%s: %+v", tc.name, resp)
		}
		shown := mustJSON(resp.Result)
		if strings.Contains(shown, "username") || strings.Contains(shown, "password") {
			t.Fatalf("%s: the answer names a field: %s", tc.name, shown)
		}
	}
}

func TestCredVerifyMatchDoesNotResetFailures(t *testing.T) {
	d := newTestDaemon(t)
	v := shortBackoff(t, d, "")
	initVault(t, d, "", "pass-verify")
	addTyped(t, d, "", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})
	addTyped(t, d, "", "web", "known", map[string]any{"username": "carol", "password": dbPassword})

	wrong := map[string]string{"username": siteUser, "password": typed}
	if resp := verify(d, "", "site", "", wrong); resp.Result["match"] != false {
		t.Fatalf("mismatch: %+v", resp)
	}
	first := v.sess.VerifyBackoff()
	settleVerify(t, v)
	if resp := verify(d, "", "known", "", map[string]string{"username": "carol", "password": dbPassword}); resp.Result["match"] != true {
		t.Fatalf("match on another credential: %+v", resp)
	}
	if v.sess.VerifyBackoff() != 0 {
		t.Fatal("a match left the vault in backoff")
	}
	// Knowing one stored value does not buy a fresh set of guesses at another:
	// the next mismatch is the second one, with the longer wait.
	if resp := verify(d, "", "site", "", wrong); resp.Result["match"] != false {
		t.Fatalf("second mismatch: %+v", resp)
	}
	if second := v.sess.VerifyBackoff(); second <= first {
		t.Fatalf("second backoff %v did not grow past the first %v", second, first)
	}
}

func TestCredVerifyFifthMismatchStopsDaemon(t *testing.T) {
	d := newTestDaemon(t)
	v := shortBackoff(t, d, "")
	initVault(t, d, "", "pass-verify")
	addTyped(t, d, "", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})
	addTyped(t, d, "", "web", "known", map[string]any{"username": "carol", "password": dbPassword})

	wrong := map[string]string{"username": siteUser, "password": typed}
	for i := 1; i < 5; i++ {
		if resp := verify(d, "", "site", "", wrong); !resp.OK || resp.Result["match"] != false {
			t.Fatalf("mismatch %d: %+v", i, resp)
		}
		settleVerify(t, v)
		if i == 3 {
			// A match in between must not reopen the count.
			if resp := verify(d, "", "known", "", map[string]string{"username": "carol", "password": dbPassword}); resp.Result["match"] != true {
				t.Fatalf("match between mismatches: %+v", resp)
			}
		}
	}
	resp := verify(d, "", "site", "", wrong)
	if resp.OK || resp.Error == nil || resp.Error.Code != protocol.CodeMismatch ||
		!strings.Contains(resp.Error.Message, "daemon stopping") {
		t.Fatalf("fifth mismatch: %+v", resp)
	}
	select {
	case <-d.ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the daemon kept running after five mismatches")
	}
	// Stop locks every vault; it does so after cancelling, so wait for it.
	for deadline := time.Now().Add(3 * time.Second); v.sess.IsUnlocked(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a stopping daemon left the vault unlocked")
		}
	}
	right := map[string]string{"username": siteUser, "password": sitePassword}
	if resp := verify(d, "", "site", "", right); resp.OK || resp.Error.Code != protocol.CodeLocked {
		t.Fatalf("verify on a stopped daemon: %+v", resp)
	}
	// Five answers, no more: every mismatch is on record.
	count := 0
	for _, entry := range verifyTrail(t, v) {
		if entry == "verify/mismatch" {
			count++
		}
	}
	if count != 5 {
		t.Fatalf("audit log has %d mismatches, want 5", count)
	}
}

func TestCredVerifyAnswersOneRequestAtATime(t *testing.T) {
	d := newTestDaemon(t)
	v := initVault(t, d, "", "pass-verify")
	addTyped(t, d, "", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})

	// A burst of parallel guesses must not each slip past the backoff before
	// the first of them is recorded: one is answered, the rest wait.
	const parallel = 16
	results := make(chan protocol.Response, parallel)
	for i := 0; i < parallel; i++ {
		go func() {
			results <- verify(d, "", "site", "", map[string]string{"username": siteUser, "password": typed})
		}()
	}
	answered, refused := 0, 0
	for i := 0; i < parallel; i++ {
		if resp := <-results; resp.OK {
			answered++
		} else if resp.Error.Code == protocol.CodeMismatch {
			refused++
		}
	}
	if answered != 1 || refused != parallel-1 {
		t.Fatalf("%d parallel guesses got %d answers and %d refusals", parallel, answered, refused)
	}
	// The burst spent a single attempt: the next mismatch is the second one.
	if remaining := v.sess.VerifyBackoff(); remaining <= 0 || remaining > time.Second {
		t.Fatalf("the burst left a %v wait, want the first step of at most 1s", remaining)
	}
}

func TestCredVerifyUnlockClearsBackoff(t *testing.T) {
	d := newTestDaemon(t)
	v := initVault(t, d, "", "pass-verify")
	addTyped(t, d, "", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})

	wrong := map[string]string{"username": siteUser, "password": typed}
	right := map[string]string{"username": siteUser, "password": sitePassword}
	if resp := verify(d, "", "site", "", wrong); resp.Result["match"] != false {
		t.Fatalf("mismatch: %+v", resp)
	}
	if v.sess.VerifyBackoff() == 0 {
		t.Fatal("mismatch did not start a backoff")
	}
	// A lock reaches the store through a callback that runs on its own, so
	// wait for that callback before the vault is opened again; an unlock in
	// between would be undone by it.
	landed := make(chan struct{}, 1)
	v.sess.OnLock(func() { v.store.Lock(); v.redactor.Reset(); landed <- struct{}{} })
	d.dispatch(protocol.Request{Op: "lock"})
	<-landed
	if resp := verify(d, "", "site", "", right); resp.OK || resp.Error.Code != protocol.CodeLocked {
		t.Fatalf("verify on a locked vault: %+v", resp)
	}
	// A master password is what buys another set of attempts.
	if resp := d.dispatch(protocol.Request{Op: "unlock", Args: map[string]any{"password": "pass-verify"}}); !resp.OK {
		t.Fatalf("unlock: %+v", resp.Error)
	}
	if remaining := v.sess.VerifyBackoff(); remaining != 0 {
		t.Fatalf("unlock left the verify backoff running: %v", remaining)
	}
	resp := verify(d, "", "site", "", wrong)
	if !resp.OK || resp.Result["retry_after"] != 1 {
		t.Fatalf("count did not restart after unlock: %+v", resp)
	}
}

func TestCredVerifyAuditFailsClosed(t *testing.T) {
	d := newTestDaemon(t)
	v := initVault(t, d, "", "pass-verify")
	addTyped(t, d, "", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})

	good := v.auditPath
	v.auditPath = filepath.Join(v.dir, "missing-directory", "audit.log")
	for _, values := range []map[string]string{
		{"username": siteUser, "password": sitePassword},
		{"username": siteUser, "password": typed},
	} {
		resp := verify(d, "", "site", "", values)
		if resp.OK || resp.Error == nil || resp.Error.Code != protocol.CodeInternal ||
			!strings.Contains(resp.Error.Message, "audit write failed") {
			t.Fatalf("answer given while the audit log was unwritable: %+v", resp)
		}
	}
	if remaining := v.sess.VerifyBackoff(); remaining != 0 {
		t.Fatalf("an unrecorded comparison consumed an attempt: %v", remaining)
	}
	if !v.sess.IsUnlocked() {
		t.Fatal("a closed audit path locked the vault")
	}

	v.auditPath = good
	if resp := verify(d, "", "site", "", map[string]string{"username": siteUser, "password": sitePassword}); !resp.OK || resp.Result["match"] != true {
		t.Fatalf("verify after the audit log came back: %+v", resp)
	}
}

func TestCredVerifyIsPerVault(t *testing.T) {
	d := newTestDaemon(t)
	alpha := shortBackoff(t, d, "alpha")
	initVault(t, d, "alpha", "pass-alpha")
	beta := initVault(t, d, "beta", "pass-beta")
	addTyped(t, d, "alpha", "web", "site", map[string]any{"username": siteUser, "password": sitePassword})
	addTyped(t, d, "beta", "web", "site", map[string]any{"username": siteUser, "password": dbPassword})

	// The same label names a different value in each vault, so alpha's
	// password is a mismatch in beta.
	alphaLogin := map[string]string{"username": siteUser, "password": sitePassword}
	if resp := verify(d, "beta", "site", "", alphaLogin); !resp.OK || resp.Result["match"] != false {
		t.Fatalf("beta answered with alpha's value: %+v", resp)
	}
	if beta.sess.VerifyBackoff() == 0 {
		t.Fatal("beta did not back off")
	}
	// Beta's backoff leaves alpha alone, and the other way round.
	if resp := verify(d, "alpha", "site", "", alphaLogin); !resp.OK || resp.Result["match"] != true {
		t.Fatalf("alpha was held back by beta's failure: %+v", resp)
	}
	if resp := verify(d, "alpha", "site", "", map[string]string{"username": siteUser, "password": typed}); resp.Result["match"] != false {
		t.Fatalf("alpha mismatch: %+v", resp)
	}
	if alpha.sess.VerifyBackoff() == 0 || beta.sess.VerifyBackoff() == 0 {
		t.Fatal("each vault should carry its own backoff")
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
