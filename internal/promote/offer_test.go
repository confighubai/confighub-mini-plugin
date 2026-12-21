package promote

import (
	"regexp"
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// Each offering hub has a Space of offers of its own in the parent, named
// after its organization, the same whatever the hub is called on either side.
func TestOffersSpace(t *testing.T) {
	a := cubclient.Coordinate{ServerURL: "http://127.0.0.1:9090", OrganizationID: "1A2B3C4D-5E6F-7081-92A3-B4C5D6E7F809"}
	b := cubclient.Coordinate{ServerURL: "http://127.0.0.1:9091", OrganizationID: "99999999-5E6F-7081-92A3-B4C5D6E7F809"}
	local := cubclient.Coordinate{ServerURL: "http://127.0.0.1:9092", OrganizationID: "confighub:local"}
	for _, hub := range []cubclient.Coordinate{a, b, local} {
		if got := offersSpace(hub); !regexp.MustCompile(`^offers-[0-9a-f]{12}$`).MatchString(got) || got != offersSpace(hub) {
			t.Errorf("offersSpace(%v) = %q", hub, got)
		}
	}
	if offersSpace(a) == offersSpace(b) {
		t.Error("two hubs share a Space of offers")
	}
}

func TestPlainReason(t *testing.T) {
	if got := plainReason("Four for the sale| Functions: set-path-comment| Functions: set-int-path"); got != "Four for the sale" {
		t.Errorf("plainReason = %q", got)
	}
}
