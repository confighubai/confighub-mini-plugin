package starter

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNextJSVercelStarterSelection(t *testing.T) {
	starters := shipped(t)
	next := byName(starters, "nextjs-vercel")
	if next == nil {
		t.Fatal("Next.js on Vercel starter is missing")
	}
	adapter := t.TempDir()
	if err := os.WriteFile(filepath.Join(adapter, "vercel-delivery"), []byte("fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nextjs-vercel", "vercel"} {
		byName(starters, name).provider.Dir = adapter
	}
	standin := write(t, map[string]string{".vercel-contract-stand-in": "fixture"})
	for _, tt := range []struct {
		name, packageJSON, link, root, want string
		live                                bool
	}{
		{"Next.js stand-in", `{"dependencies":{"next":"fixture"}}`, `{"projectId":"p","orgId":"o"}`, standin, "nextjs-vercel", false},
		{"Next.js live opt-in", `{"dependencies":{"next":"fixture"}}`, `{"projectId":"p","orgId":"o"}`, "", "nextjs-vercel", true},
		{"ordinary Vercel app", `{"dependencies":{"react":"fixture"}}`, `{"projectId":"p","orgId":"o"}`, standin, "vercel", false},
		{"unlinked Next.js app", `{"dependencies":{"next":"fixture"}}`, "", standin, "web", false},
		{"linked Next.js app without opt-in", `{"dependencies":{"next":"fixture"}}`, `{"projectId":"p","orgId":"o"}`, "", "web", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{"package.json": tt.packageJSON, ".env": "APP_NAME=fixture\n", ".env.production": "APP_NAME=fixture\n"}
			if tt.link != "" {
				files[".vercel/project.json"] = tt.link
			}
			plan, err := Make(Detect(starters, Inputs{Dir: write(t, files), ProviderRoot: tt.root, Live: tt.live}), nil)
			if err != nil {
				t.Fatal(err)
			}
			if plan == nil || plan.Starter.Starter != tt.want {
				t.Fatalf("plan = %#v; want starter %s", plan, tt.want)
			}
			if tt.want == "nextjs-vercel" {
				if plan.OrderText() != "vercel@1 then nextjs-vercel@1" || plan.Starter.Wires.Delivery.Addon != "vercel" {
					t.Fatalf("unexpected starter order or delivery: %s, %+v", plan.OrderText(), plan.Starter.Wires.Delivery)
				}
			}
		})
	}
}
