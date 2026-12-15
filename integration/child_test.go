package integration_test

import (
	"bufio"
	"fmt"
	"os"
	"testing"
)

// TestMain lets this test binary stand in for the children the CLI runs:
// what a shell would print is not written in any one shell's syntax, so no
// shell is involved. Given --exec-helper, the binary speaks for the child
// and never gets as far as a test.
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

// child is what the test binary does as the child of a CLI action.
func child(mode string, args ...string) {
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	switch mode {
	case "printenv":
		// One line per label/variable pair: label=<the injected value>.
		for i := 0; i+1 < len(args); i += 2 {
			fmt.Fprintf(out, "%s=%s\n", args[i], os.Getenv(args[i+1]))
		}
	case "length":
		// LEN=<the length of one injected value>, for asserting that a value
		// arrived without ever printing it.
		fmt.Fprintf(out, "LEN=%d\n", len(os.Getenv(args[0])))
	case "exit0":
		// A child that does nothing and succeeds.
	}
}
