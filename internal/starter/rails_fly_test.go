package starter

import "testing"

func TestRailsFlyStarterSelection(t *testing.T) {
	starters := shipped(t)
	for _, tc := range []struct{ name, omit, want string }{
		{"Rails with Fly config", "", "rails-fly"},
		{"Rails without Fly config", "fly.toml", "web"},
		{"Fly without Rails", "bin/rails", "web"},
		{"Incomplete Rails app", "config/application.rb", "web"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"Gemfile":               "gem 'rails'\n",
				"bin/rails":             "#!/usr/bin/env ruby\n",
				"config/application.rb": "require 'rails'\n",
				"fly.toml":              "app = 'example'\n",
				".env":                  "APP_BANNER=shop\n",
			}
			delete(files, tc.omit)
			plan, err := Make(Detect(starters, Inputs{Dir: write(t, files)}), nil)
			if err != nil || plan == nil || plan.Starter.Starter != tc.want {
				t.Fatalf("plan = %#v, error = %v; want %s", plan, err, tc.want)
			}
		})
	}
}
