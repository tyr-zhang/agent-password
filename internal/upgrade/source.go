package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"time"
)

// How much a download may hold. The checksums are a few hundred bytes and a
// release binary is a few megabytes; the caps leave room for both to grow.
const (
	MaxChecksums = 64 << 10
	MaxAsset     = 64 << 20
	MaxBinary    = 128 << 20
)

// Source is where releases come from: the download area of this project's
// GitHub releases, and nowhere else.
type Source struct {
	// Latest is the page that redirects to the newest release. It is a web
	// page and not the API, so looking the newest release up spends none of
	// the API's small allowance for unauthenticated callers.
	Latest string
	// Base is where the assets of a release live, under "<tag>/".
	Base   string
	Client *http.Client
}

func DefaultSource() *Source {
	return &Source{
		Latest: "https://github.com/tyr-zhang/agent-password/releases/latest",
		Base:   "https://github.com/tyr-zhang/agent-password/releases/download",
		Client: NewClient(nil),
	}
}

// AssetName is the archive a release holds for a system. The release builds
// five of them; anything else has no release to install.
func AssetName(tag, goos, goarch string) (string, error) {
	supported := (goarch == "amd64" && (goos == "darwin" || goos == "linux" || goos == "windows")) ||
		(goarch == "arm64" && (goos == "darwin" || goos == "linux"))
	if !supported {
		return "", fmt.Errorf("%w (%s/%s)", ErrUnsupportedPlatform, goos, goarch)
	}
	archive := "tar.gz"
	if goos == "windows" {
		archive = "zip"
	}
	return fmt.Sprintf("agent-pwd_%s_%s_%s.%s", tag, goos, goarch, archive), nil
}

// LookupLatest names the newest release by following where the latest page
// points, no further than that first hop.
func (s *Source) LookupLatest(ctx context.Context) (string, error) {
	// A copy of the client that hands the first redirect back instead of
	// following it; the source's own client stays as it is.
	askOnly := *s.Client
	askOnly.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, s.Latest, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := askOnly.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusFound, http.StatusMovedPermanently, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		if err := checked(resp); err != nil {
			return "", err
		}
		// A page instead of a pointer names no release.
		return "", fmt.Errorf("upgrade: %s did not point at a release", s.Latest)
	}
	where, err := resp.Location()
	if err != nil {
		return "", err
	}
	return NormalizeTag(path.Base(where.Path))
}

// Fetch downloads the checksums and the archive of a release into dir and
// returns the archive's path once it has matched its checksum. Nothing it
// leaves behind is trusted before that.
func (s *Source) Fetch(ctx context.Context, tag, dir string) (string, error) {
	asset, err := AssetName(tag, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	base := s.Base + "/" + tag + "/"
	checksumsCtx, cancel := context.WithTimeout(ctx, MetadataTimeout)
	defer cancel()
	sums, err := s.get(checksumsCtx, base+"checksums.txt", MaxChecksums)
	if err != nil {
		return "", fmt.Errorf("checksums.txt: %w", err)
	}
	want, err := expectedSum(sums, asset)
	if err != nil {
		return "", err
	}
	assetCtx, cancelAsset := context.WithTimeout(ctx, AssetTimeout)
	defer cancelAsset()
	archive := filepath.Join(dir, asset)
	if err := s.download(assetCtx, base+asset, archive, want); err != nil {
		_ = os.Remove(archive)
		return "", err
	}
	return archive, nil
}

// ChecksumError names an archive that is not what its release says it is.
type ChecksumError struct {
	Asset, Want, Got string
}

func (e *ChecksumError) Error() string {
	return fmt.Sprintf("upgrade: checksum mismatch for %s (expected %s, got %s)", e.Asset, e.Want, e.Got)
}

func (e *ChecksumError) Is(target error) bool { return target == ErrChecksum }

// download streams an archive to dest while hashing it, and keeps the file
// only when the hash is the published one.
func (s *Source) download(ctx context.Context, url, dest, want string) error {
	resp, err := s.do(ctx, http.MethodGet, url, map[string]string{
		// The hash covers the file as it is stored, not a decompressed copy of it.
		"Accept-Encoding": "identity",
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := checked(resp); err != nil {
		return err
	}
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		return fmt.Errorf("upgrade: %s came back compressed as %q, so it cannot be hashed as stored", url, encoding)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, hash), io.LimitReader(resp.Body, MaxAsset+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if n > MaxAsset {
		return fmt.Errorf("%w: %s", ErrTooLarge, url)
	}
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	got := hex.EncodeToString(hash.Sum(nil))
	if got != want {
		return &ChecksumError{Asset: filepath.Base(dest), Want: want, Got: got}
	}
	return nil
}

// RateLimitedUntil says when the rate limit an error reports ends, when the
// service said so.
func RateLimitedUntil(err error) (time.Time, bool) {
	var e *HTTPError
	if errors.As(err, &e) && !e.RetryAt.IsZero() {
		return e.RetryAt, true
	}
	return time.Time{}, false
}
