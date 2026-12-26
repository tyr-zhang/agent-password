package executor

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/tyr-zhang/agent-password/internal/store"
)

const (
	maxRESPBulk  = 16 << 20
	maxRESPElems = 100000
)

// redisTLSConfig is a hook so tests can trust their own CA without relaxing
// certificate verification in production.
var redisTLSConfig = func(host string) *tls.Config {
	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
}

// runRedisAction is the `redis` action entry point: it checks the credential
// kind and hands the command to the in-tree RESP client below.
func (e *Executor) runRedisAction(ctx context.Context, cred *store.Credential, args map[string]any) (map[string]any, error) {
	if cred.Kind != store.KindRedis {
		return nil, errors.New("executor: redis requires a redis credential")
	}
	command := stringArg(args, "query")
	if command == "" {
		return nil, errors.New("executor: empty redis command")
	}
	return e.runRedis(ctx, cred.Secret, command, stringsArg(args, "args"))
}

// runRedis talks RESP2/RESP3 with a small in-tree client. The command runs as
// typed, writes included: an unlocked vault runs what its operator asks for,
// like the SQL and SSH actions, and what runs is on the audit trail.
func (e *Executor) runRedis(ctx context.Context, s store.Secret, query string, binds []string) (map[string]any, error) {
	if s.Host == "" {
		return nil, errors.New("executor: redis credential has no host")
	}
	argv := append(strings.Fields(query), binds...)
	if len(argv) == 0 {
		return nil, errors.New("executor: empty redis command")
	}
	port := s.Port
	if port == 0 {
		port = 6379
	}
	addr := net.JoinHostPort(s.Host, strconv.Itoa(port))
	conn, err := dialRedis(ctx, s, addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	r := bufio.NewReader(conn)
	if s.Password != "" {
		if err := writeRESP(conn, []string{"AUTH", s.Password}); err != nil {
			return nil, err
		}
		v, err := readRESP(r, 0)
		if err != nil {
			return nil, err
		}
		if re, ok := v.(respError); ok {
			return nil, fmt.Errorf("executor: redis AUTH: %s", re.Message)
		}
	}
	if err := writeRESP(conn, argv); err != nil {
		return nil, err
	}
	v, err := readRESP(r, 0)
	if err != nil {
		return nil, err
	}
	if re, ok := v.(respError); ok {
		return nil, fmt.Errorf("executor: redis: %s", re.Message)
	}
	out, truncated := capString(e.redactor.Redact(formatRESP(v)))
	return map[string]any{"output": out, "truncated": truncated}, nil
}

func dialRedis(ctx context.Context, s store.Secret, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 5 * second}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if !s.TLS {
		return raw, nil
	}
	c := tls.Client(raw, redisTLSConfig(s.Host))
	if err := c.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	return c, nil
}

func writeRESP(w io.Writer, args []string) error {
	if _, err := fmt.Fprintf(w, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, a := range args {
		if _, err := fmt.Fprintf(w, "$%d\r\n%s\r\n", len(a), a); err != nil {
			return err
		}
	}
	return nil
}

type respError struct{ Message string }

// readRESP parses both RESP2 and RESP3 replies. A RESP3 attribute (`|`) is
// metadata for the reply that follows it, so it is consumed and that reply is
// returned.
func readRESP(r *bufio.Reader, depth int) (any, error) {
	if depth > 16 {
		return nil, errors.New("executor: RESP nesting too deep")
	}
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if len(line) < 3 || !strings.HasSuffix(line, "\r\n") {
		return nil, errors.New("executor: malformed RESP reply")
	}
	body := strings.TrimRight(line[1:len(line)-2], "\r")
	switch line[0] {
	case '+':
		return body, nil
	case '-':
		return respError{Message: body}, nil
	case ':':
		n, err := strconv.ParseInt(body, 10, 64)
		if err != nil {
			return nil, err
		}
		return n, nil
	case '$', '!', '=':
		n, err := strconv.Atoi(body)
		if err != nil || n < -1 || n > maxRESPBulk {
			return nil, errors.New("executor: bad RESP bulk length")
		}
		if n < 0 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		text := string(buf[:n])
		if line[0] == '!' {
			return respError{Message: text}, nil
		}
		if line[0] == '=' {
			text = strings.TrimPrefix(text, "txt:")
		}
		return text, nil
	case '*', '~', '>':
		n, err := strconv.Atoi(body)
		if err != nil || n < -1 || n > maxRESPElems {
			return nil, errors.New("executor: bad RESP array length")
		}
		if n < 0 {
			return nil, nil
		}
		out := make([]any, 0, min(n, 10000))
		for i := 0; i < n; i++ {
			v, err := readRESP(r, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case '%', '|':
		n, err := strconv.Atoi(body)
		if err != nil || n < 0 || n > maxRESPElems {
			return nil, errors.New("executor: bad RESP map length")
		}
		m := make(map[string]any, min(n, 10000))
		for i := 0; i < n; i++ {
			k, err := readRESP(r, depth+1)
			if err != nil {
				return nil, err
			}
			v, err := readRESP(r, depth+1)
			if err != nil {
				return nil, err
			}
			// RESP3 map keys may be arrays or maps. Formatting them into a
			// string keeps every key hashable and prevents a panic on m[k].
			m[formatRESP(k)] = v
		}
		if line[0] == '|' {
			return readRESP(r, depth+1)
		}
		return m, nil
	case '_':
		return nil, nil
	case '#':
		switch body {
		case "t":
			return true, nil
		case "f":
			return false, nil
		default:
			return nil, errors.New("executor: bad RESP boolean")
		}
	case ',':
		f, err := strconv.ParseFloat(body, 64)
		if err != nil {
			return nil, err
		}
		return f, nil
	case '(':
		return body, nil
	default:
		return nil, fmt.Errorf("executor: unknown RESP type %q", line[0])
	}
}

func formatRESP(v any) string {
	switch x := v.(type) {
	case nil:
		return "(nil)"
	case []any:
		var b strings.Builder
		for i, e := range x {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(formatRESP(e))
		}
		return b.String()
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		for i, k := range keys {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(k)
			b.WriteString(": ")
			b.WriteString(formatRESP(x[k]))
		}
		return b.String()
	case respError:
		return x.Message
	default:
		return fmt.Sprint(x)
	}
}
