package upgrade

import (
	"errors"
	"strings"
	"testing"
)

func TestParseChecksums(t *testing.T) {
	ab, cd, ef := strings.Repeat("ab", 32), strings.Repeat("cd", 32), strings.Repeat("ef", 32)
	// sha256sum's text and binary forms, a blank line, and a hash in capitals.
	sums, err := ParseChecksums([]byte(strings.Join([]string{
		strings.ToUpper(ab) + "  a.tar.gz",
		cd + "  b.zip",
		ef + " *written-in-binary-mode",
		"",
	}, "\n")))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for name, want := range map[string]string{"a.tar.gz": ab, "b.zip": cd, "written-in-binary-mode": ef} {
		if sums[name] != want {
			t.Errorf("%s: %q, want %q", name, sums[name], want)
		}
	}
	if len(sums) != 3 {
		t.Errorf("parsed %d checksums, want 3", len(sums))
	}
}

func TestParseChecksumsRefusesWhatItCannotTrust(t *testing.T) {
	ab, cd := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	for name, text := range map[string]string{
		"empty":                   "",
		"blank":                   "\n\n",
		"no hash":                 "not a checksum line",
		"a short hash":            ab[:62] + "  a",
		"a non-hex hash":          strings.Repeat("gg", 32) + "  a",
		"no name":                 ab + "  ",
		"two hashes for one name": ab + "  a\n" + cd + "  a",
	} {
		if _, err := ParseChecksums([]byte(text)); err == nil {
			t.Errorf("%s: accepted %q", name, text)
		}
	}
	// The same line twice is still one line.
	if _, err := ParseChecksums([]byte(ab + "  a\n" + ab + "  a\n")); err != nil {
		t.Errorf("a duplicated identical line: %v", err)
	}
}

func TestChecksumIsMatchedByWholeName(t *testing.T) {
	ab := strings.Repeat("ab", 32)
	listed := "agent-pwd_v1.0.0_darwin_arm64.tar.gz"
	data := []byte(ab + "  " + listed + "\n")
	if want, err := expectedSum(data, listed); err != nil || want != ab {
		t.Fatalf("the listed name: %q, %v", want, err)
	}
	for _, other := range []string{listed + ".other", "x" + listed, "agent-pwd_v1.0.0_darwin_amd64.tar.gz"} {
		// The release writes the file with a glob, so a look-alike name is a
		// real thing to guard against.
		if _, err := expectedSum(data, other); !errors.Is(err, ErrNoChecksum) {
			t.Errorf("%q: %v, want ErrNoChecksum", other, err)
		}
	}
}
