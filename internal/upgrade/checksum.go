package upgrade

import (
	"fmt"
	"regexp"
	"strings"
)

// A line of checksums.txt, as sha256sum writes it: the hash, two spaces, and
// the file name. The name is matched as a whole; the glob the release uses to
// write the file makes look-alike names a real thing to guard against.
var checksumLine = regexp.MustCompile(`^([0-9a-fA-F]{64})[ \t]+\*?(\S+)$`)

// ParseChecksums reads checksums.txt into one hash per file name. A malformed
// line or a name listed twice with two hashes makes the whole file unusable:
// there is no telling which line would be the right one.
func ParseChecksums(data []byte) (map[string]string, error) {
	sums := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := checksumLine.FindStringSubmatch(line)
		if parts == nil {
			return nil, fmt.Errorf("upgrade: malformed checksum line %q", line)
		}
		if other, seen := sums[parts[2]]; seen {
			if !strings.EqualFold(other, parts[1]) {
				return nil, fmt.Errorf("upgrade: checksums.txt names %s twice with two hashes", parts[2])
			}
			continue
		}
		sums[parts[2]] = strings.ToLower(parts[1])
	}
	if len(sums) == 0 {
		return nil, fmt.Errorf("upgrade: checksums.txt holds no checksum")
	}
	return sums, nil
}

// expectedSum is the published hash of one asset, by its exact name.
func expectedSum(data []byte, asset string) (string, error) {
	sums, err := ParseChecksums(data)
	if err != nil {
		return "", err
	}
	want, ok := sums[asset]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrNoChecksum, asset)
	}
	return want, nil
}
