package promote

import "testing"

func TestAdoptAllowsASecretReferenceButNeverItsLiteralValue(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		secret     bool
	}{
		{"API_TOKEN", "secret://vault/project/token", false},
		{"DATABASE_PASSWORD", "secret://ssm/app/production/password", false},
		{"API_TOKEN", "private-inline-value", true},
		{"LABEL", "ghp_" + "abcdefghijklmnopqrstuvwx", true},
		{"LABEL", "host=db password=private-fixture", true},
		{"API_TOKEN", "secret://user:password@host/path", true},
		{"SETTING", "secret://vault/path?token=private", true},
	} {
		if got := secretSetting(tc.key, tc.value); got != tc.secret {
			t.Errorf("%s reference classification: got %t want %t", tc.key, got, tc.secret)
		}
	}
}
