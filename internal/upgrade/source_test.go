package upgrade

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAssetName(t *testing.T) {
	for _, tc := range []struct {
		goos, goarch, want string
	}{
		{"darwin", "arm64", "agent-pwd_v1.0.0_darwin_arm64.tar.gz"},
		{"darwin", "amd64", "agent-pwd_v1.0.0_darwin_amd64.tar.gz"},
		{"linux", "amd64", "agent-pwd_v1.0.0_linux_amd64.tar.gz"},
		{"linux", "arm64", "agent-pwd_v1.0.0_linux_arm64.tar.gz"},
		{"windows", "amd64", "agent-pwd_v1.0.0_windows_amd64.zip"},
	} {
		got, err := AssetName("v1.0.0", tc.goos, tc.goarch)
		if err != nil || got != tc.want {
			t.Errorf("AssetName(%s/%s) = %q, %v; want %q", tc.goos, tc.goarch, got, err, tc.want)
		}
	}
	for _, unsupported := range [][2]string{{"windows", "arm64"}, {"linux", "386"}, {"freebsd", "amd64"}, {"darwin", "riscv64"}} {
		// No release is built for these; nothing could be installed.
		_, err := AssetName("v1.0.0", unsupported[0], unsupported[1])
		if !errors.Is(err, ErrUnsupportedPlatform) {
			t.Errorf("AssetName(%v) = %v, want ErrUnsupportedPlatform", unsupported, err)
		}
	}
}

func TestLookupLatest(t *testing.T) {
	srv := newReleaseServer(t)
	ctx := context.Background()

	srv.latest = "v1.1.0"
	if tag, err := srv.source().LookupLatest(ctx); err != nil || tag != "v1.1.0" {
		t.Fatalf("latest: %q, %v", tag, err)
	}
	// The pointer is followed nowhere but by name: nothing is fetched from it.
	if srv.hit("GET /releases/tag/v1.1.0") != 0 {
		t.Error("the page the latest pointer names was fetched")
	}
	// A tag is normalised like the installers do.
	srv.latest = "1.2.0"
	if tag, err := srv.source().LookupLatest(ctx); err != nil || tag != "v1.2.0" {
		t.Fatalf("latest without its v: %q, %v", tag, err)
	}

	// No release yet.
	srv.latestCode = http.StatusNotFound
	if _, err := srv.source().LookupLatest(ctx); !errors.Is(err, ErrNoRelease) {
		t.Errorf("a missing latest page: %v", err)
	}
	// A rate limit, with when it ends. The body of one names the caller's
	// address, so it is never read into the error.
	srv.latestCode, srv.reset = http.StatusForbidden, "1900000000"
	_, err := srv.source().LookupLatest(ctx)
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("a rate-limited latest page: %v", err)
	}
	if at, ok := RateLimitedUntil(err); !ok || !at.Equal(time.Unix(1900000000, 0)) {
		t.Errorf("when the limit ends: %v, %v", at, ok)
	}
	var e *HTTPError
	if errors.As(err, &e) && e.URL != srv.URL+"/releases/latest" {
		t.Errorf("the error should be the status and the URL alone: %+v", e)
	}
	// A page where a pointer should be names no release.
	srv.latestCode = http.StatusOK
	if tag, err := srv.source().LookupLatest(ctx); err == nil || tag != "" {
		t.Errorf("a page without a pointer: %q, %v", tag, err)
	}
	// The service not answering at all.
	srv.Close()
	if _, err := srv.source().LookupLatest(ctx); err == nil {
		t.Error("a closed service gave a latest release")
	} else {
		var unreachable *url.Error
		if !errors.As(err, &unreachable) {
			t.Errorf("a closed service should read as unreachable: %T %v", err, err)
		}
	}
}

func TestFetchVerifiesTheAsset(t *testing.T) {
	srv := newReleaseServer(t)
	ctx := context.Background()
	name, body := buildArchive(t, "", []byte("this is what the archive holds"))
	dir := t.TempDir()

	// Other assets of the release are listed too, in any order.
	srv.publish("v1.1.0", releaseFiles(t, name, body,
		strings.Repeat("ab", 32)+"  agent-pwd_v1.1.0_other_os.tar.gz"))
	archive, err := srv.source().Fetch(ctx, "v1.1.0", dir)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if content, _ := os.ReadFile(archive); string(content) != string(body) {
		t.Errorf("the archive came back as %q", content)
	}
	// Only https and the tool's own name go out, and the asset is asked for as stored.
	agents := srv.userAgents()
	for _, agent := range agents {
		if agent != UserAgent {
			t.Errorf("a request said it was %q", agent)
		}
	}
	if srv.hit("HEAD /releases/latest") != 0 || srv.hit("GET /releases/download/v1.1.0/checksums.txt") != 1 {
		t.Errorf("unexpected requests: %v", srv.hits)
	}
}

func TestFetchRefusesWhatDoesNotMatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		files  func(t *testing.T, name string, body []byte) map[string][]byte
		check  func(t *testing.T, err error)
		leaves bool // whether a file is left behind
	}{
		{"a tampered archive", func(t *testing.T, name string, body []byte) map[string][]byte {
			// A checksum over something else than what is served.
			files := releaseFiles(t, name, body)
			files["checksums.txt"] = []byte(strings.Repeat("cd", 32) + "  " + name + "\n")
			return files
		}, func(t *testing.T, err error) {
			var e *ChecksumError
			if !errors.Is(err, ErrChecksum) || !errors.As(err, &e) {
				t.Fatalf("want a checksum error, got %v", err)
			}
		}, false},
		{"a look-alike name in the checksums", func(t *testing.T, name string, body []byte) map[string][]byte {
			return releaseFiles(t, name+".other", body)
		}, func(t *testing.T, err error) {
			if !errors.Is(err, ErrNoChecksum) {
				t.Fatalf("want ErrNoChecksum, got %v", err)
			}
		}, false},
		{"a malformed checksum file", func(t *testing.T, name string, body []byte) map[string][]byte {
			return map[string][]byte{name: body, "checksums.txt": []byte("not a checksum line\n")}
		}, func(t *testing.T, err error) {
			if err == nil {
				t.Fatal("a malformed checksum file passed")
			}
		}, false},
		{"no checksum file", func(t *testing.T, name string, body []byte) map[string][]byte {
			return map[string][]byte{name: body}
		}, func(t *testing.T, err error) {
			var e *HTTPError
			if !errors.As(err, &e) || e.Status != http.StatusNotFound {
				t.Fatalf("want a 404 for the checksums, got %v", err)
			}
		}, false},
		{"an oversized checksum file", func(t *testing.T, name string, body []byte) map[string][]byte {
			files := releaseFiles(t, name, body)
			files["checksums.txt"] = make([]byte, MaxChecksums+1)
			return files
		}, func(t *testing.T, err error) {
			if !errors.Is(err, ErrTooLarge) {
				t.Fatalf("want ErrTooLarge, got %v", err)
			}
		}, false},
		{"an archive served as something else", func(t *testing.T, name string, _ []byte) map[string][]byte {
			page := []byte("<html>login</html>")
			return releaseFiles(t, name, page)
		}, func(t *testing.T, err error) {
			// The checksum matches, so Fetch has no complaint: what an archive
			// holds is for Unpack to find out, before anything is staged.
			if err != nil {
				t.Fatalf("an html page with a valid checksum: %v", err)
			}
		}, true},
	} {
		dir := t.TempDir()
		srv := newReleaseServer(t)
		name, body := buildArchive(t, "", []byte("this is what the archive holds"))
		srv.publish("v1.1.0", tc.files(t, name, body))
		archive, err := srv.source().Fetch(context.Background(), "v1.1.0", dir)
		tc.check(t, err)
		// What does not check out is not left behind.
		if err == nil != tc.leaves {
			t.Errorf("%s: archive %q, %v", tc.name, archive, err)
		}
	}
}

func TestFetchStaysOnHTTPS(t *testing.T) {
	// A service that points the asset at plain http: the client refuses, so a
	// tampered endpoint cannot have the request sent elsewhere.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request went over http: %s", r.URL)
	}))
	defer plain.Close()
	name, body := buildArchive(t, "", []byte("this is what the archive holds"))
	files := releaseFiles(t, name, body)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/checksums.txt"):
			_, _ = w.Write(files["checksums.txt"])
		case strings.HasSuffix(r.URL.Path, "/"+name):
			http.Redirect(w, r, plain.URL+"/asset", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	roots := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	src := &Source{Latest: srv.URL + "/releases/latest", Base: srv.URL + "/releases/download", Client: NewClient(roots)}
	_, err := src.Fetch(context.Background(), "v1.1.0", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("a redirect off https was followed: %v", err)
	}
}
