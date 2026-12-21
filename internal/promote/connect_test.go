package promote

import (
	"testing"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// A Component came from a hub when its record names that hub's address and
// organization; the name it was known by does not decide it.
func TestCameFrom(t *testing.T) {
	laptop := cubclient.Coordinate{ServerURL: "http://127.0.0.1:9090", OrganizationID: "org-a"}
	company := cubclient.Coordinate{ServerURL: "https://hub.example.com", OrganizationID: "org-b"}
	copied := map[string]string{"CopySource": "warm-cub", "CopySourceServer": laptop.ServerURL, "CopySourceOrganization": laptop.OrganizationID}
	if !cameFrom(copied, laptop) {
		t.Error("a copy from the laptop is not taken as from it")
	}
	if cameFrom(copied, company) {
		t.Error("a copy from the laptop is taken as from the company")
	}
	if cameFrom(map[string]string{"CopySourceServer": laptop.ServerURL, "CopySourceOrganization": "org-c"}, laptop) {
		t.Error("another organization on the same server is taken as the same hub")
	}
	if cameFrom(map[string]string{}, cubclient.Coordinate{}) {
		t.Error("an unrecorded source matches an unknown hub")
	}
}
