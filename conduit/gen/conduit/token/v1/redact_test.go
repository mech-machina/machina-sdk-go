package tokenv1_test

import (
	"strings"
	"testing"

	tokenv1 "github.com/mech-machina/machina-sdk-go/conduit/gen/conduit/token/v1"
)

// TestRevokeTokenRequestStringHidesToken pins the redaction patch of proto/generate.sh.
func TestRevokeTokenRequestStringHidesToken(t *testing.T) {
	if got := (&tokenv1.RevokeTokenRequest{Token: "cdt1.secret.sig"}).String(); strings.Contains(got, "secret") {
		t.Fatalf("String = %q", got)
	}
}
