package executor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/tyr-zhang/agent-password/internal/store"
)

// apiClient is the HTTP client the `api` action speaks through. Redirects
// are not followed: a 3xx with its Location is the answer, so the request
// (and the token on it) never leaves the origin the credential names.
var apiClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// runAPIAction is the `api` action entry point: it checks the credential kind
// and hands the request to the client below.
func (e *Executor) runAPIAction(ctx context.Context, cred *store.Credential, args map[string]any) (map[string]any, error) {
	if cred.Kind != store.KindAPI {
		return nil, errors.New("executor: api requires an api credential")
	}
	request := stringArg(args, "query")
	method, path, err := splitRequest(request)
	if err != nil {
		return nil, err
	}
	if method == "" {
		method = http.MethodGet
	}
	return e.runAPI(ctx, cred.Secret, method, path,
		stringArg(args, "data"), stringsArg(args, "headers"))
}

// splitRequest names the request one string: "METHOD /path", or just "/path"
// for a GET. The path names where to go under the pinned origin, so it may
// carry no scheme, host or authority of its own.
func splitRequest(request string) (method, path string, err error) {
	parts := strings.Fields(request)
	switch {
	case len(parts) == 1:
		path = parts[0]
	case len(parts) == 2:
		method, path = parts[0], parts[1]
	default:
		return "", "", fmt.Errorf("executor: api takes METHOD /path, not %q", request)
	}
	if path == "" || !strings.HasPrefix(path, "/") {
		return "", "", fmt.Errorf("executor: api path %q must name a path, not a full URL", path)
	}
	if method != "" {
		if m := strings.ToUpper(method); !validMethod(m) {
			return "", "", fmt.Errorf("executor: unknown HTTP method %q", method)
		} else {
			method = m
		}
	}
	return method, path, nil
}

var httpMethods = map[string]bool{
	"GET": true, "HEAD": true, "POST": true, "PUT": true,
	"PATCH": true, "DELETE": true, "OPTIONS": true,
}

func validMethod(m string) bool { return httpMethods[m] }

// runAPI speaks HTTPS on the daemon's own, so the token crosses only into
// the one request the credential names. The origin is pinned to the
// credential and verified against the system's roots — an origin over plain
// http is allowed only on a loopback address, where there is no network to
// listen in the first place.
func (e *Executor) runAPI(ctx context.Context, s store.Secret, method, path, data string, headers []string) (map[string]any, error) {
	origin, err := checkOrigin(s.Host)
	if err != nil {
		return nil, err
	}
	if s.Token == "" {
		return nil, errors.New("executor: api credential has no token")
	}
	target := origin.Scheme + "://" + origin.Host + path
	req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(data))
	if err != nil {
		return nil, err
	}
	switch auth := s.Auth; auth {
	case "", "bearer":
		req.Header.Set("Authorization", "Bearer "+s.Token)
	case "header":
		if s.Header == "" {
			return nil, errors.New("executor: api credential names no header for its token")
		}
		req.Header.Set(s.Header, s.Token)
	default:
		return nil, fmt.Errorf("executor: api auth %q is neither bearer nor header", auth)
	}
	for _, h := range headers {
		name, value, ok := strings.Cut(h, ":")
		if !ok {
			return nil, fmt.Errorf("executor: header %q is not name:value", h)
		}
		req.Header.Set(strings.TrimSpace(name), strings.TrimSpace(value))
	}
	resp, err := apiClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, truncated, err := readCapped(resp.Body, MaxOutputBytes)
	if err != nil {
		return nil, err
	}
	out, capped := capString(e.redactor.Redact(body))
	return map[string]any{
		"status": resp.StatusCode, "body": out,
		"truncated": truncated || capped,
	}, nil
}

// checkOrigin pins where an api credential may talk to: an https origin with
// a host, or plain http on a loopback address for the local development kind.
// This is a property of the credential, not a policy decision — the vault
// has no policy engine by design; the lock is the boundary.
func checkOrigin(origin string) (*url.URL, error) {
	u, err := url.Parse(origin)
	if err != nil {
		return nil, fmt.Errorf("executor: api origin %q does not parse", origin)
	}
	if u.Scheme == "https" && u.Host != "" && u.Path == "" {
		return u, nil
	}
	if u.Scheme == "http" && u.Path == "" {
		if loopbackHost(u.Hostname()) {
			return u, nil
		}
		return nil, fmt.Errorf("executor: api origin %q is plain http off loopback; use https", origin)
	}
	return nil, fmt.Errorf("executor: api origin %q must be an https:// origin (or http:// on localhost)", origin)
}

func loopbackHost(name string) bool {
	if name == "localhost" {
		return true
	}
	ip := net.ParseIP(name)
	return ip != nil && ip.IsLoopback()
}

// readCapped reads at most max+1 bytes so a body over the cap is reported,
// whatever the server says about its length.
func readCapped(r io.Reader, max int64) (string, bool, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return "", false, err
	}
	if int64(len(data)) > max {
		return string(data[:max]), true, nil
	}
	return string(data), false, nil
}