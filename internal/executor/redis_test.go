package executor

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tyr-zhang/agent-password/internal/store"
)

func selfSignedCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func TestRedisTLSAndAuth(t *testing.T) {
	cert, pool := selfSignedCert(t)
	old := redisTLSConfig
	redisTLSConfig = func(host string) *tls.Config {
		return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: pool}
	}
	t.Cleanup(func() { redisTLSConfig = old })

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		auth, err := readRESP(r, 0)
		if err != nil {
			return
		}
		args, ok := auth.([]any)
		if !ok || len(args) != 2 || args[0] != "AUTH" || args[1] != "secret" {
			return
		}
		fmt.Fprint(conn, "+OK\r\n")
		if _, err := readRESP(r, 0); err != nil {
			return
		}
		fmt.Fprint(conn, ":1\r\n")
	}()
	host, portText, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portText)
	res, err := testExec().runRedis(context.Background(),
		store.Secret{Host: host, Port: port, Password: "secret", TLS: true}, "DEL key", nil)
	if err != nil {
		t.Fatalf("redis TLS: %v", err)
	}
	if out, _ := res["output"].(string); out != "1" {
		t.Fatalf("unexpected output: %+v", res)
	}
}

func TestRedisRESP3Replies(t *testing.T) {
	for _, tc := range []struct {
		name    string
		wire    string
		want    string
		wantErr string
	}{
		{"map", "%1\r\n$3\r\nfoo\r\n:42\r\n", "foo: 42", ""},
		{"map with array key", "%1\r\n*1\r\n$1\r\na\r\n:7\r\n", "a: 7", ""},
		{"map with map key", "%1\r\n%1\r\n$1\r\nk\r\n$1\r\nv\r\n:9\r\n", "k: v: 9", ""},
		{"attribute", "|1\r\n+k\r\n+v\r\n+OK\r\n", "OK", ""},
		{"double", ",3.14\r\n", "3.14", ""},
		{"boolean", "#t\r\n", "true", ""},
		{"set", "~2\r\n$1\r\na\r\n$1\r\nb\r\n", "a\nb", ""},
		{"blob error", "!5\r\nERR x\r\n", "", "ERR x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func(wire string) {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				r := bufio.NewReader(conn)
				if _, err := readRESP(r, 0); err != nil {
					return
				}
				fmt.Fprint(conn, wire)
			}(tc.wire)
			host, portText, _ := net.SplitHostPort(ln.Addr().String())
			port, _ := strconv.Atoi(portText)
			res, err := testExec().runRedis(context.Background(),
				store.Secret{Host: host, Port: port}, "PING", nil)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("%s: expected error %q, got %v", tc.name, tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			out, _ := res["output"].(string)
			if !strings.Contains(out, tc.want) {
				t.Fatalf("%s: got %q, want %q", tc.name, out, tc.want)
			}
		})
	}
}

func TestExecutorRunRecoversPanic(t *testing.T) {
	old := redisTLSConfig
	redisTLSConfig = func(string) *tls.Config { panic("synthetic parser panic") }
	t.Cleanup(func() { redisTLSConfig = old })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	host, portText, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portText)
	cred := &store.Credential{Kind: store.KindRedis, Secret: store.Secret{Host: host, Port: port, TLS: true}}
	_, err = testExec().Run(context.Background(), cred, "redis", map[string]any{"query": "PING"}, "", "")
	if err == nil || !strings.Contains(err.Error(), "action panicked") {
		t.Fatalf("expected recovered panic as error, got %v", err)
	}
}

func TestRedisRejectsHTTPReply(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		if _, err := readRESP(r, 0); err != nil {
			return
		}
		fmt.Fprint(conn, "HTTP/1.1 400 Bad Request\r\n\r\n")
	}()
	host, portText, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portText)
	_, err = testExec().runRedis(context.Background(),
		store.Secret{Host: host, Port: port}, "DEL key", nil)
	if err == nil || !strings.Contains(err.Error(), "unknown RESP type 'H'") {
		t.Fatalf("expected HTTP banner to be rejected, got %v", err)
	}
}
