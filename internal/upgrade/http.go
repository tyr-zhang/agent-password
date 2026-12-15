package upgrade

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

const (
	dialTimeout         = 10 * time.Second
	tlsHandshakeTimeout = 10 * time.Second
	responseHeaderWait  = 20 * time.Second
	maxRedirects        = 5

	// MetadataTimeout bounds a request for a small document.
	MetadataTimeout = 30 * time.Second
	// AssetTimeout bounds the download of a release archive.
	AssetTimeout = 10 * time.Minute

	// UserAgent names the tool and nothing else: no version, no system and no
	// user, so a request says nothing about who sends it.
	UserAgent = "agent-pwd-upgrade"
)

// NewClient builds the client that talks to the release service. Proxies come
// from the environment. A redirect is followed only over https and only a few
// hops, so a tampered endpoint cannot walk the request elsewhere. extraRoots,
// when given, is trusted besides the system roots; tests use it.
func NewClient(extraRoots *x509.CertPool) *http.Client {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: extraRoots}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: dialTimeout}).DialContext,
			TLSHandshakeTimeout:   tlsHandshakeTimeout,
			ResponseHeaderTimeout: responseHeaderWait,
			ForceAttemptHTTP2:     true,
			TLSClientConfig:       tlsConfig,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("upgrade: stopped after %d redirects", len(via))
			}
			if req.URL.Scheme != "https" {
				return errors.New("upgrade: refusing a redirect off https")
			}
			return nil
		},
	}
}

// Errors an upgrade can end with. Each one names a state in which nothing on
// disk has been changed unless the message says otherwise.
var (
	ErrUnsupportedPlatform = errors.New("upgrade: there is no release build for this system")
	ErrNoRelease           = errors.New("upgrade: no such release")
	ErrRateLimited         = errors.New("upgrade: the release service is rate limiting")
	ErrTooLarge            = errors.New("upgrade: the download is larger than allowed")
	ErrNoChecksum          = errors.New("upgrade: the release has no checksum for the asset")
	ErrChecksum            = errors.New("upgrade: the asset does not match its checksum")
	ErrArchive             = errors.New("upgrade: the archive does not hold exactly one plain binary")
	ErrNotWritable         = errors.New("upgrade: the installed binary cannot be replaced by this user")
	ErrRoot                = errors.New("upgrade: run as the user who installed agent-pwd, not as root")
	ErrSmokeTest           = errors.New("upgrade: the new binary did not report the expected version")
)

// HTTPError is a response the release service should not have given. RetryAt
// is when a rate limit ends, when the service said so. The body is never
// carried along: a rate-limit body names the caller's address.
type HTTPError struct {
	Status  int
	URL     string
	RetryAt time.Time
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("upgrade: %s answered %d", e.URL, e.Status)
}

// Is lets a caller tell the two answers that have a meaning apart from their
// status: a missing release and a rate limit.
func (e *HTTPError) Is(target error) bool {
	switch target {
	case ErrNoRelease:
		return e.Status == http.StatusNotFound
	case ErrRateLimited:
		return e.Status == http.StatusForbidden || e.Status == http.StatusTooManyRequests
	}
	return false
}

// checked turns a response the service should not have given into an error.
func checked(resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	e := &HTTPError{Status: resp.StatusCode, URL: resp.Request.URL.String()}
	if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		e.RetryAt = time.Unix(reset, 0).UTC()
	}
	return e
}

// do sends one request with the client's own headers.
func (s *Source) do(ctx context.Context, method, url string, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	return s.Client.Do(req)
}

// get reads a small document, never more than max bytes.
func (s *Source) get(ctx context.Context, url string, max int64) ([]byte, error) {
	resp, err := s.do(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := checked(resp); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%w: %s", ErrTooLarge, url)
	}
	return data, nil
}
