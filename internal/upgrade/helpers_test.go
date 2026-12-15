package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain lets this test binary stand in for a release binary. The archives
// the tests publish hold a copy of it, so the probe that runs a staged binary
// runs a real one: given AGENT_PWD_UPGRADE_TEST_VERSION, it answers as that
// version. It never gets as far as a test, let alone a daemon.
func TestMain(m *testing.M) {
	if want := os.Getenv("AGENT_PWD_UPGRADE_TEST_VERSION"); want != "" {
		args := os.Args[1:]
		if len(args) != 3 || args[0] != "--lang" || args[2] != "version" {
			os.Exit(3)
		}
		fmt.Printf("{\"commit\":\"test\",\"date\":\"test\",\"version\":%q}\n", want)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// releaseServer stands in for the release service over TLS, and counts what
// it was asked for.
type releaseServer struct {
	*httptest.Server
	mu         sync.Mutex
	latest     string                       // what the latest page points at
	latestCode int                          // a status to answer it with instead
	reset      string                       // X-RateLimit-Reset sent with that status
	releases   map[string]map[string][]byte // tag -> file -> body
	hits       map[string]int
	agents     []string // User-Agent values seen
}

func newReleaseServer(t *testing.T) *releaseServer {
	t.Helper()
	s := &releaseServer{
		releases: map[string]map[string][]byte{},
		hits:     map[string]int{},
	}
	s.Server = httptest.NewTLSServer(s)
	t.Cleanup(s.Close)
	return s
}

func (s *releaseServer) source() *Source {
	roots := s.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	return &Source{Latest: s.URL + "/releases/latest", Base: s.URL + "/releases/download", Client: NewClient(roots)}
}

func (s *releaseServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.hits[r.Method+" "+r.URL.Path]++
	s.agents = append(s.agents, r.Header.Get("User-Agent"))
	s.mu.Unlock()
	switch {
	case r.URL.Path == "/releases/latest":
		if s.latestCode != 0 {
			if s.reset != "" {
				w.Header().Set("X-RateLimit-Reset", s.reset)
			}
			w.WriteHeader(s.latestCode)
			return
		}
		http.Redirect(w, r, "/releases/tag/"+s.latest, http.StatusFound)
	case strings.HasPrefix(r.URL.Path, "/releases/download/"):
		rest := strings.TrimPrefix(r.URL.Path, "/releases/download/")
		tag, name, _ := strings.Cut(rest, "/")
		s.mu.Lock()
		body := s.releases[tag][name]
		s.mu.Unlock()
		if body == nil {
			http.NotFound(w, r)
			return
		}
		// As on GitHub, a file of a release is served from behind a redirect.
		http.Redirect(w, r, "/objects/"+tag+"/"+name, http.StatusFound)
	case strings.HasPrefix(r.URL.Path, "/objects/"):
		tag, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/objects/"), "/")
		s.mu.Lock()
		body := s.releases[tag][name]
		s.mu.Unlock()
		if body == nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	default:
		http.NotFound(w, r)
	}
}

// publish stores the files of a release.
func (s *releaseServer) publish(tag string, files map[string][]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases[tag] = files
}

func (s *releaseServer) hit(what string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[what]
}

func (s *releaseServer) userAgents() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.agents...)
}

// binaryName is the one file a release archive holds.
func binaryName() string { return "agent-pwd" + exeSuffix }

// buildArchive is a release archive for this system holding name with content.
// With no name it uses the one a release holds.
func buildArchive(t *testing.T, name string, content []byte) (string, []byte) {
	t.Helper()
	asset, err := AssetName("v1.1.0", runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	if name == "" {
		name = binaryName()
	}
	var buf bytes.Buffer
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&buf)
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return asset, buf.Bytes()
	}
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return asset, buf.Bytes()
}

// releaseFiles is what a release holds: the archive and its checksums, with
// more lines if given.
func releaseFiles(t *testing.T, name string, body []byte, moreLines ...string) map[string][]byte {
	t.Helper()
	sum := sha256.Sum256(body)
	lines := append([]string{hex.EncodeToString(sum[:]) + "  " + name}, moreLines...)
	return map[string][]byte{name: body, "checksums.txt": []byte(strings.Join(lines, "\n") + "\n")}
}

func quickWaits() Waits {
	return Waits{Stop: 40 * time.Millisecond, Comeback: 240 * time.Millisecond, Poll: 5 * time.Millisecond}
}
