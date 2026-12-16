package executor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tyr-zhang/agent-password/internal/store"
)

// apiSeen is what the test endpoint saw reach it.
type apiSeen struct {
	auth, key, contentType, method, path string
}

// apiTestServer answers every request and reports what reached it.
func apiTestServer(t *testing.T, seen *apiSeen) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.auth = r.Header.Get("Authorization")
		seen.key = r.Header.Get("X-Api-Key")
		seen.contentType = r.Header.Get("Content-Type")
		seen.method = r.Method
		seen.path = r.URL.Path
		_, _ = w.Write([]byte("pong " + r.Header.Get("Authorization")))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// apiOrigin pins a credential to the test server. httptest binds 127.0.0.1,
// the one plain-http origin the kind accepts: there is no network between
// the daemon and itself.
func apiOrigin(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	if !strings.HasPrefix(srv.URL, "http://127.0.0.1") {
		t.Fatal("test server is not on loopback")
	}
	return srv.URL
}

func apiCred(origin, token string) *store.Credential {
	return &store.Credential{Kind: store.KindAPI, Secret: store.Secret{
		Host: origin, Token: token}}
}

func TestAPICallPinsTheTokenToTheRequest(t *testing.T) {
	const token = "api-token-canary-8899"
	var seen apiSeen
	srv := apiTestServer(t, &seen)
	cred := apiCred(apiOrigin(t, srv), token)

	res, err := testExec(token).Run(context.Background(), cred, "api",
		map[string]any{"query": "POST /v1/chat", "data": `{"q":"hi"}`,
			"headers": []string{"Content-Type: application/json"}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if seen.auth != "Bearer "+token {
		t.Fatalf("Authorization on the wire: %q", seen.auth)
	}
	if seen.method != "POST" || seen.path != "/v1/chat" {
		t.Fatalf("request went %s %s", seen.method, seen.path)
	}
	if seen.contentType != "application/json" {
		t.Fatalf("extra header missing: %q", seen.contentType)
	}
	// The answer body reaches the caller, and the token inside it is redacted.
	body, _ := res["body"].(string)
	if !strings.Contains(body, "Bearer [REDACTED]") || strings.Contains(body, token) {
		t.Fatalf("answer body: %q", body)
	}
	if res["status"] != http.StatusOK {
		t.Fatalf("status: %v", res["status"])
	}

	// A bare path is a GET, and the token travels on the header the
	// credential names instead.
	cred.Secret.Auth, cred.Secret.Header, cred.Secret.Token =
		"header", "X-Api-Key", token
	res, err = testExec(token).Run(context.Background(), cred, "api",
		map[string]any{"query": "/v1/ping"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if seen.method != http.MethodGet {
		t.Fatalf("bare path was not a GET: %q", seen.method)
	}
	if seen.key != token {
		t.Fatalf("token on the named header: %q", seen.key)
	}
	if body, _ := res["body"].(string); strings.Contains(body, token) {
		t.Fatalf("the raw token is visible in the answer: %q", body)
	}
}

func TestAPICallStaysOnThePinnedOrigin(t *testing.T) {
	var seen apiSeen
	srv := apiTestServer(t, &seen)
	cred := apiCred(apiOrigin(t, srv), "tok")

	// A full URL names no path under the origin, and is refused before
	// anything is sent.
	if _, err := testExec().Run(context.Background(), cred, "api",
		map[string]any{"query": "GET https://elsewhere.example.com/v1"}, "", ""); err == nil {
		t.Fatal("a full URL was accepted as a path")
	}
	// A redirect is the answer, not followed: the token is not re-sent
	// anywhere, not even to another path on the same origin.
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		t.Errorf("the redirect was followed to %s", r.URL.Path)
	}))
	t.Cleanup(redirect.Close)
	cred2 := apiCred(redirect.URL, "tok")
	res, err := testExec().Run(context.Background(), cred2, "api",
		map[string]any{"query": "/moved"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if res["status"] != http.StatusFound {
		t.Fatalf("the 3xx should be the answer: %v", res["status"])
	}
}

func TestAPICallRefusesWhatItCannotTrust(t *testing.T) {
	// An https origin is verified against the system roots: a certificate no
	// root signed does not pass, and no call is made.
	unknownCA := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request was made to an unverified https origin")
	}))
	t.Cleanup(unknownCA.Close)
	cred := apiCred(unknownCA.URL, "tok")
	if _, err := testExec().Run(context.Background(), cred, "api",
		map[string]any{"query": "/v1/chat"}, "", ""); err == nil {
		t.Fatal("an unverified https origin was called")
	}

	// Plain http off loopback never leaves the daemon.
	off := apiCred("http://api.example.com", "tok")
	if _, err := testExec().Run(context.Background(), off, "api",
		map[string]any{"query": "/v1/chat"}, "", ""); err == nil ||
		!strings.Contains(err.Error(), "loopback") {
		t.Fatalf("plain http off loopback: %v", err)
	}
	// No token, no request; and the wrong kind never gets this far.
	noToken := &store.Credential{Kind: store.KindAPI,
		Secret: store.Secret{Host: "https://api.example.com"}}
	if _, err := testExec().Run(context.Background(), noToken, "api",
		map[string]any{"query": "/"}, "", ""); err == nil {
		t.Fatal("a credential without a token was called")
	}
	web := &store.Credential{Kind: store.KindWeb,
		Secret: store.Secret{Host: "https://api.example.com", Token: "tok"}}
	if _, err := testExec().Run(context.Background(), web, "api",
		map[string]any{"query": "/"}, "", ""); err == nil {
		t.Fatal("api accepted a web credential")
	}
	// An answer beyond the cap is capped, whatever the server says.
	huge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("y", MaxOutputBytes+4096)))
	}))
	t.Cleanup(huge.Close)
	big := apiCred(huge.URL, "tok")
	res, err := testExec().Run(context.Background(), big, "api",
		map[string]any{"query": "/"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if res["truncated"] != true {
		t.Fatal("an oversized answer was not reported as truncated")
	}
	if body, _ := res["body"].(string); len(body) > MaxOutputBytes {
		t.Fatalf("the capped answer is %d bytes", len(body))
	}
}
