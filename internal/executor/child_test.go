package executor

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestMain lets this test binary stand in for the children the executors
// spawn. What a test needs to observe from a child — the variables injected
// into it, the handle values it was given, the directory it started in — is
// not written in any one shell's syntax, so no shell is involved: given
// --exec-helper, the binary speaks for the child and never gets as far as a
// test.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "--exec-helper" {
		child(os.Args[2], os.Args[3:]...)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// helper is the command line of the child a test runs: this test binary
// again, in one of the modes below.
func helper(mode string, args ...string) []string {
	return append([]string{os.Args[0], "--exec-helper", mode}, args...)
}

// child is what the test binary does as the child of an action. Every mode
// writes plain, one-fact-per-line output, so an assertion can tell exactly
// one thing from it.
func child(mode string, args ...string) {
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	stdin := bufio.NewReader(os.Stdin)
	switch mode {
	case "printenv":
		// One line per label/variable pair: label=<the injected value>.
		for i := 0; i+1 < len(args); i += 2 {
			fmt.Fprintf(out, "%s=%s\n", args[i], os.Getenv(args[i+1]))
		}
	case "lens":
		// The lengths of two injected values, and the values themselves: a
		// test can tell that both arrived whole without ever seeing them.
		if len(args) < 2 {
			return
		}
		fmt.Fprintf(out, "lengths=%d:%d values=%s,%s\n",
			len(os.Getenv(args[0])), len(os.Getenv(args[1])),
			os.Getenv(args[0]), os.Getenv(args[1]))
	case "fill":
		// The shape of what a fill handle injects: the per-field variables'
		// lengths, the single-value variable that must not be there, and the
		// one stdin line.
		bare := os.Getenv("AGENT_PWD_FILL")
		if bare == "" {
			bare = "unset"
		}
		fmt.Fprintf(out, "u=%d p=%d bare=%s\n",
			len(os.Getenv("AGENT_PWD_FILL_USERNAME")),
			len(os.Getenv("AGENT_PWD_FILL_PASSWORD")), bare)
		line, _ := stdin.ReadString('\n')
		fmt.Fprintf(out, "stdin=%s\n", strings.TrimRight(line, "\r\n"))
	case "fill-noenv":
		// --no-env: no AGENT_PWD_FILL* variable may remain, and the one
		// stdin line is the value on its own.
		left := 0
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "AGENT_PWD_FILL") {
				left++
			}
		}
		line, _ := stdin.ReadString('\n')
		fmt.Fprintf(out, "env=%d\nstdin_len=%d\n", left, len(strings.TrimRight(line, "\r\n")))
	case "pwd":
		// The directory the executor started the child in.
		dir, err := os.Getwd()
		if err != nil {
			return
		}
		fmt.Fprintln(out, dir)
	case "echo":
		// One variable, echoed as a child that received it would.
		fmt.Fprintf(out, "%s\n", os.Getenv(args[0]))
	case "exit0":
		// A child that does nothing and succeeds.
	}
}

func anyArgs(in []string) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}
