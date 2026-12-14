package store

import (
	"encoding/json"
	"strings"
	"testing"
)

// A vault written by an older build still carries the TOTP seed and the URL
// of a web credential. They are ignored on reading and gone on the next write.
func TestRetiredWebFieldsAreDropped(t *testing.T) {
	var s Secret
	old := `{"username":"alice","password":"retired-canary-4321",` +
		`"totp_seed":"JBSWY3DPEHPK3PXP","url":"https://example.com"}`
	if err := json.Unmarshal([]byte(old), &s); err != nil {
		t.Fatal(err)
	}
	if s.Username != "alice" || s.Password != "retired-canary-4321" {
		t.Fatalf("the login did not survive: %+v", s)
	}
	written, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"totp_seed", "JBSWY3DPEHPK3PXP", "url", "example.com"} {
		if strings.Contains(string(written), gone) {
			t.Fatalf("a retired field is still written: %s", written)
		}
	}
}
