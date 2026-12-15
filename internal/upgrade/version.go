package upgrade

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// A release tag is v, three numbers without leading zeros, and optionally a
// pre-release and a build part. A local build reports "dev", or "1.0.0"
// without the v when it comes from a bare `go build`; neither matches.
var tagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z.-]+))?(?:\+([0-9A-Za-z.-]+))?$`)

// NormalizeTag adds the leading v when it is missing and rejects anything
// that is not a release tag, so no other text ever reaches a URL.
func NormalizeTag(tag string) (string, error) {
	tag = strings.TrimSpace(tag)
	if tag != "" && !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	if _, err := ParseTag(tag); err != nil {
		return "", err
	}
	return tag, nil
}

// IsRelease says whether a build version names a release.
func IsRelease(version string) bool {
	return tagPattern.MatchString(version)
}

// Version is a parsed release tag. The build part is parsed away and never
// compared, as it says nothing about which release is newer.
type Version struct {
	Major, Minor, Patch uint64
	Pre                 []string // pre-release identifiers; empty for a release
}

func ParseTag(tag string) (Version, error) {
	parts := tagPattern.FindStringSubmatch(tag)
	if parts == nil {
		return Version{}, fmt.Errorf("upgrade: %q is not a release tag such as v1.2.3", tag)
	}
	var v Version
	for i, number := range []*uint64{&v.Major, &v.Minor, &v.Patch} {
		n, err := strconv.ParseUint(parts[i+1], 10, 64)
		if err != nil {
			return Version{}, fmt.Errorf("upgrade: %q is not a release tag such as v1.2.3", tag)
		}
		*number = n
	}
	if parts[4] != "" {
		v.Pre = strings.Split(parts[4], ".")
	}
	return v, nil
}

// Compare says whether v is older than (-1), equal to (0) or newer than (1)
// o.
func (v Version) Compare(o Version) int {
	if c := cmp.Compare(v.Major, o.Major); c != 0 {
		return c
	}
	if c := cmp.Compare(v.Minor, o.Minor); c != 0 {
		return c
	}
	if c := cmp.Compare(v.Patch, o.Patch); c != 0 {
		return c
	}
	// A release outranks each of its own pre-releases.
	if len(v.Pre) == 0 || len(o.Pre) == 0 {
		return cmp.Compare(len(o.Pre), len(v.Pre))
	}
	for i := 0; i < len(v.Pre) && i < len(o.Pre); i++ {
		if c := compareIdentifier(v.Pre[i], o.Pre[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(v.Pre), len(o.Pre))
}

// compareIdentifier orders two pre-release identifiers: numeric ones
// numerically and below alphanumeric ones, those as text.
func compareIdentifier(a, b string) int {
	an, aerr := strconv.ParseUint(a, 10, 64)
	bn, berr := strconv.ParseUint(b, 10, 64)
	switch {
	case aerr == nil && berr == nil:
		return cmp.Compare(an, bn)
	case aerr == nil:
		return -1
	case berr == nil:
		return 1
	}
	return strings.Compare(a, b)
}

type Outcome int

const (
	OutcomeUpgrade  Outcome = iota // the target goes in
	OutcomeCurrent                 // the running release is the target or newer
	OutcomeDevBuild                // a development build is left alone
)

// Decision is what an upgrade from current to target would do.
type Decision struct {
	Outcome Outcome
	// DevBuild: a development build is being replaced by a release, which
	// may lack its changes and may be unable to read its vault.
	DevBuild bool
	// Downgrade: the target is older than the running release, which may be
	// unable to read the vault the newer one has written.
	Downgrade bool
}

// Decide says whether the target goes in. Without an explicit target a
// development build is never replaced, because a release may be older than it,
// and neither is an older release. An explicit target always goes in; the
// decision then says what should be warned about.
func Decide(current, target string, explicit bool) (Decision, error) {
	targetVersion, err := ParseTag(target)
	if err != nil {
		return Decision{}, err
	}
	d := Decision{Outcome: OutcomeUpgrade}
	if !IsRelease(current) {
		if !explicit {
			d.Outcome = OutcomeDevBuild
		}
		d.DevBuild = explicit
		return d, nil
	}
	currentVersion, err := ParseTag(current)
	if err != nil {
		return Decision{}, err
	}
	switch order := targetVersion.Compare(currentVersion); {
	case explicit && order < 0:
		d.Downgrade = true
	case !explicit && order <= 0:
		d.Outcome = OutcomeCurrent
	}
	return d, nil
}
