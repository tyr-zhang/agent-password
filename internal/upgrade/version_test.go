package upgrade

import "testing"

func TestNormalizeTag(t *testing.T) {
	for in, want := range map[string]string{
		"1.2.3": "v1.2.3", "v1.2.3": "v1.2.3", " 1.2.3 ": "v1.2.3",
		"v1.2.3-rc.1": "v1.2.3-rc.1", "v1.2.3+build.5": "v1.2.3+build.5", "v10.20.30": "v10.20.30",
	} {
		got, err := NormalizeTag(in)
		if err != nil || got != want {
			t.Errorf("NormalizeTag(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{
		"", "v", "v1", "v1.2", "v1.2.3.4", "v1.2.3-", "v01.2.3", "v1.2.3-rc_1",
		"v1.2.3+build/x", "main", "../v1.2.3", "v99999999999999999999.0.0",
	} {
		// A tag ends up in a URL, so nothing but a version ever gets through.
		if got, err := NormalizeTag(bad); err == nil {
			t.Errorf("NormalizeTag(%q) accepted as %q", bad, got)
		}
	}
}

func TestIsRelease(t *testing.T) {
	for version, want := range map[string]bool{
		"v1.0.0": true, "v1.0.0-rc.1": true,
		// What local builds report: never replaced without an explicit target.
		"dev": false, "1.0.0": false, "unknown": false, "": false,
	} {
		if got := IsRelease(version); got != want {
			t.Errorf("IsRelease(%q) = %v, want %v", version, got, want)
		}
	}
}

func TestVersionCompare(t *testing.T) {
	for _, tc := range []struct {
		older, newer string
	}{
		{"v1.0.0", "v1.0.1"}, {"v1.0.0", "v1.1.0"}, {"v1.9.9", "v1.10.0"}, {"v1.99.99", "v2.0.0"},
		{"v1.0.0-rc.1", "v1.0.0"}, {"v1.0.0-alpha", "v1.0.0-beta"}, {"v1.0.0-rc.2", "v1.0.0-rc.10"},
		{"v1.0.0-1", "v1.0.0-alpha"}, {"v1.0.0-rc", "v1.0.0-rc.1"}, {"v1.0.0-alpha", "v1.0.0-beta.2"},
	} {
		older, err := ParseTag(tc.older)
		if err != nil {
			t.Fatal(err)
		}
		newer, err := ParseTag(tc.newer)
		if err != nil {
			t.Fatal(err)
		}
		if c := older.Compare(newer); c >= 0 {
			t.Errorf("%s should be older than %s: %d", tc.older, tc.newer, c)
		}
		if c := newer.Compare(older); c <= 0 {
			t.Errorf("%s should be newer than %s: %d", tc.newer, tc.older, c)
		}
	}
	// The build part says nothing about which release is newer.
	a, _ := ParseTag("v1.0.0+build.1")
	b, _ := ParseTag("v1.0.0+build.2")
	if c := a.Compare(b); c != 0 || b.Compare(a) != 0 {
		t.Errorf("build metadata should not count: %d %d", a.Compare(b), b.Compare(a))
	}
}

func TestDecide(t *testing.T) {
	for _, tc := range []struct {
		name      string
		current   string
		target    string
		explicit  bool
		outcome   Outcome
		devBuild  bool
		downgrade bool
	}{
		{"a development build is left alone", "dev", "v1.0.0", false, OutcomeDevBuild, false, false},
		{"a bare go build is a development build too", "1.0.0", "v1.0.0", false, OutcomeDevBuild, false, false},
		{"a named release replaces a development build", "dev", "v1.0.0", true, OutcomeUpgrade, true, false},
		{"a newer release goes in", "v1.0.0", "v1.1.0", false, OutcomeUpgrade, false, false},
		{"the running release is current", "v1.0.0", "v1.0.0", false, OutcomeCurrent, false, false},
		{"an older release is not an upgrade", "v1.0.0", "v0.9.0", false, OutcomeCurrent, false, false},
		{"a newer release named explicitly goes in", "v1.0.0", "v1.1.0", true, OutcomeUpgrade, false, false},
		{"an older release named explicitly is a downgrade", "v1.0.0", "v0.9.0", true, OutcomeUpgrade, false, true},
		{"the running release named explicitly is installed again", "v1.0.0", "v1.0.0", true, OutcomeUpgrade, false, false},
	} {
		d, err := Decide(tc.current, tc.target, tc.explicit)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if d.Outcome != tc.outcome || d.DevBuild != tc.devBuild || d.Downgrade != tc.downgrade {
			t.Errorf("%s: %+v, want outcome %d dev %v downgrade %v",
				tc.name, d, tc.outcome, tc.devBuild, tc.downgrade)
		}
	}
	if _, err := Decide("v1.0.0", "main", true); err == nil {
		t.Error("a target that is not a tag was decided on")
	}
}
