package protocol

// Error codes with their CLI exit-code contract.
const (
	CodeOK       = "OK"
	CodeLocked   = "LOCKED"
	CodeNoDaemon = "NO_DAEMON"
	CodeDenied   = "DENIED"
	CodeNotFound = "NOT_FOUND"
	CodeBadArgs  = "BAD_ARGS"
	CodeExists   = "EXISTS"
	CodeCorrupt  = "CORRUPT"
	CodeTimeout  = "TIMEOUT"
	CodeInternal = "INTERNAL"
	// CodeMismatch answers `cred verify`: the supplied value differs from the
	// stored one, or a mismatch put further attempts into backoff. It is one
	// of the "other" errors as far as exit codes go.
	CodeMismatch = "MISMATCH"
)

// ExitCode maps an error code to the documented CLI exit code.
func ExitCode(code string) int {
	switch code {
	case CodeOK:
		return 0
	case CodeLocked, CodeNoDaemon:
		return 20
	case CodeDenied:
		return 30
	case CodeNotFound:
		return 40
	default:
		return 1
	}
}
