package starter

import (
	"testing"
)

func TestAddonStartersDetectAndComposeWithWeb(t *testing.T) {
	ms := shipped(t)

	cases := []struct {
		name      string
		starter   string
		env       string
		wantOrder string
		userKey   string
		userVal   string
	}{
		{
			name:      "stripe",
			starter:   "stripe",
			env:       "PORT=3000\nSTRIPE_MODE=test\nSTRIPE_CURRENCY=eur\n",
			wantOrder: "web@1 then stripe@1",
			userKey:   "STRIPE_CURRENCY",
			userVal:   "eur",
		},
		{
			name:      "supabase",
			starter:   "supabase",
			env:       "PORT=3000\nSUPABASE_PROJECT_REF=proj-staging\nSUPABASE_POOL_MAX=20\n",
			wantOrder: "web@1 then supabase@1",
			userKey:   "SUPABASE_POOL_MAX",
			userVal:   "20",
		},
		{
			name:      "resend-mail",
			starter:   "resend-mail",
			env:       "PORT=3000\nMAIL_FROM=hello@example.com\nMAIL_RATE_LIMIT_PER_MIN=60\n",
			wantOrder: "web@1 then resend-mail@1",
			userKey:   "MAIL_RATE_LIMIT_PER_MIN",
			userVal:   "60",
		},
		{
			name:      "openai",
			starter:   "openai",
			env:       "PORT=3000\nOPENAI_MODEL=gpt-4o\nOPENAI_TIMEOUT_SECONDS=45\n",
			wantOrder: "web@1 then openai@1",
			userKey:   "OPENAI_TIMEOUT_SECONDS",
			userVal:   "45",
		},
		{
			name:      "nono",
			starter:   "nono",
			env:       "PORT=3000\nNONO_SANDBOX_MODE=test\nNONO_TIMEOUT_SECONDS=600\n",
			wantOrder: "web@1 then nono@1",
			userKey:   "NONO_TIMEOUT_SECONDS",
			userVal:   "600",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := write(t, map[string]string{
				"package.json": `{"name":"shop"}`,
				".env":         tc.env,
			})
			matches := Detect(ms, Inputs{Dir: dir})
			p, err := Make(matches, Already{
				tc.userKey: {{Key: tc.userKey, Value: tc.userVal, By: "you, in .env"}},
			})
			if err != nil || p == nil {
				t.Fatalf("Make failed: plan=%+v err=%v", p, err)
			}
			if got := p.OrderText(); got != tc.wantOrder {
				t.Fatalf("OrderText = %q, want %q", got, tc.wantOrder)
			}
			for _, d := range p.Set {
				if d.Key == tc.userKey {
					t.Fatalf("%s overwrote user-set key %s", tc.starter, tc.userKey)
				}
			}
		})
	}

	t.Run("unrelated-web-app-does-not-match-addons", func(t *testing.T) {
		dir := write(t, map[string]string{
			"package.json": `{"name":"plain"}`,
			".env":         "PORT=3000\n",
		})
		for _, m := range Detect(ms, Inputs{Dir: dir}) {
			if m.Matched && (m.Starter.Starter == "stripe" || m.Starter.Starter == "supabase" || m.Starter.Starter == "resend-mail" || m.Starter.Starter == "openai" || m.Starter.Starter == "nono") {
				t.Fatalf("unrelated app matched %s", m.Starter.Starter)
			}
		}
	})
}
