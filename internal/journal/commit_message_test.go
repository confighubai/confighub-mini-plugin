package journal

import "testing"

// A commit's reasons come from its message alone, not from the commands
// chained after it.
func TestCommitMessage(t *testing.T) {
	cases := []struct{ command, want string }{
		{`git add -A && git commit -m "Raise the api" && git status --short`, "Raise the api"},
		{"git commit -m \"Raise the api\n\nReasons:\n- replicas: raised from 2 to 3 for Friday's launch\" && git -C /work status --short",
			"Raise the api\n\nReasons:\n- replicas: raised from 2 to 3 for Friday's launch"},
		{`git -C /repo commit -m 'One' -m 'Two'; echo done`, "One\n\nTwo"},
		{`git commit --message="Set it" -q`, "Set it"},
		{"git commit -m \"$(cat <<'EOF'\nRaise the api\n\nReasons:\n- replicas: for the launch\nEOF\n)\" && git log -1",
			"Raise the api\n\nReasons:\n- replicas: for the launch"},
		{`git commit -m "a \"quoted\" word"`, `a "quoted" word`},
		{`git status`, ""},
	}
	for _, c := range cases {
		if got := commitMessage(c.command); got != c.want {
			t.Errorf("commitMessage(%q)\n got %q\nwant %q", c.command, got, c.want)
		}
	}
	if got := reasonsSection(commitMessage(cases[1].command)); got != "- replicas: raised from 2 to 3 for Friday's launch" {
		t.Errorf("the reasons ran on past the message: %q", got)
	}
}
